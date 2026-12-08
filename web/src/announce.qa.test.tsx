// @vitest-environment jsdom
// QA for the last part of Known gap 25: errors in the drawer (link, checklist)
// are alerts and the palette's search error is read from a status region.
// Refused then accepted, network errors and non-JSON 5xx, replies that come
// back after another issue was opened, stale errors coming back, rapid
// refusals, and exactly one accessible copy of each message.
import { act } from 'react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { App } from './App';
import type { Issue } from './api';

const me = { id: 'u1', email: 'me@velo.dev', name: 'Me', role: 'admin', created_at: '' };
const project = { id: 'p1', key: 'DEV', name: 'Dev', description: '', issue_seq: 3, issue_count: 3, open_issue_count: 3, created_at: '' };
const todo = { id: 's1', project_id: 'p1', name: 'Todo', category: 'unstarted', color: '#888', position: 1 };
const done = { id: 's2', project_id: 'p1', name: 'Done', category: 'completed', color: '#0a0', position: 2 };

const issue = (n: number, title: string, position: number, extra: Partial<Issue> = {}): Issue =>
  ({
    id: `i${n}`, project_id: 'p1', project_key: 'DEV', number: n, identifier: `DEV-${n}`, title, description: '',
    state_id: 's1', state_name: 'Todo', state_category: 'unstarted', state_color: '#888', priority: 0,
    creator_id: 'u1', creator_name: 'Me', position, labels: [], sub_issue_count: 0, sub_issue_done_count: 0,
    comment_count: 0, blocked_by_count: 0, created_at: '', updated_at: '', ...extra,
  }) as Issue;

const summary = (i: Issue) => ({
  id: i.id, identifier: i.identifier, title: i.title, state_name: i.state_name, state_category: i.state_category,
});

let issues: Issue[];
// Overrides tried before the fake server: return a Response (or a promise of
// one, or a rejected promise) to answer, undefined to fall through.
let overrides: ((url: URL, method: string, body: unknown) => Promise<Response> | undefined)[];

const json = (status: number, body: unknown) =>
  new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });

async function fakeFetch(input: RequestInfo | URL, init?: RequestInit): Promise<Response> {
  const url = new URL(String(input), 'http://velo.test');
  const method = init?.method ?? 'GET';
  const body = init?.body && typeof init.body === 'string' ? JSON.parse(init.body) : undefined;
  for (const o of overrides) {
    const r = o(url, method, body);
    if (r) return r;
  }
  const path = url.pathname;
  if (path === '/api/auth/status') return json(200, { has_users: true, user: me });
  if (path === '/api/projects') return json(200, [project]);
  if (path === '/api/users') return json(200, [me]);
  if (path === '/api/filters') return json(200, []);
  if (path === '/api/projects/DEV') return json(200, { project, states: [todo, done], labels: [], cycles: [] });
  if (path === '/api/search') {
    const q = (url.searchParams.get('q') ?? '').toLowerCase();
    if (q.startsWith('bad:')) return json(400, { error: 'validation error: unknown filter "bad:"' });
    if (q.startsWith('worse:')) return json(400, { error: 'validation error: unknown filter "worse:"' });
    return json(200, issues.filter((i) => i.title.toLowerCase().includes(q)));
  }
  if (['/api/tokens', '/api/invites', '/api/webhooks'].includes(path)) return json(200, []);
  if (path === '/api/notifications') return json(200, { notifications: [], unread_count: 0 });
  if (path === '/api/issues' && method === 'GET') {
    const q = url.searchParams.get('q');
    if (q?.startsWith('bad:')) return json(400, { error: 'validation error: unknown filter "bad:"' });
    if (q) return json(200, []);
    return json(200, issues);
  }
  const lm = path.match(/^\/api\/issues\/(DEV-\d+)\/links$/);
  if (lm && method === 'POST') {
    const cur = issues.find((i) => i.identifier === lm[1])!;
    const target = issues.find((i) => i.identifier === (body as { target: string }).target);
    if (!target) return json(404, { error: 'not found: issue' });
    const saved = { ...cur, links: [...(cur.links ?? []), { kind: 'relates', issue: summary(target) }] } as Issue;
    issues = issues.map((i) => (i.id === saved.id ? saved : i));
    return json(200, saved);
  }
  const cm = path.match(/^\/api\/issues\/(DEV-\d+)\/checklist$/);
  if (cm && method === 'POST') {
    const cur = issues.find((i) => i.identifier === cm[1])!;
    return json(200, { ...cur, description: cur.description.replace('- [ ]', '- [x]') });
  }
  const m = path.match(/^\/api\/issues\/(DEV-\d+)$/);
  if (m && method === 'PATCH') {
    const cur = issues.find((i) => i.identifier === m[1])!;
    const saved = { ...cur, ...(body as object) } as Issue;
    issues = issues.map((i) => (i.id === saved.id ? saved : i));
    return json(200, saved);
  }
  if (m && url.searchParams.get('detail')) {
    const cur = issues.find((i) => i.identifier === m[1])!;
    return json(200, { issue: cur, comments: [], activities: [] });
  }
  return json(404, { error: `fake API: no ${method} ${path}` });
}

let es: FakeEventSource | null;
class FakeEventSource {
  onmessage: ((e: MessageEvent) => void) | null = null;
  onerror: (() => void) | null = null;
  constructor() {
    es = this; // eslint-disable-line @typescript-eslint/no-this-alias
  }
  addEventListener() {}
  close() {}
}

beforeEach(() => {
  issues = [issue(1, 'Alpha', 1000), issue(2, 'Bravo', 2000), issue(3, 'Charlie', 3000)];
  // Bravo relates to Charlie, so the drawer can go from one to the other.
  issues[1] = { ...issues[1], links: [{ kind: 'relates', issue: summary(issues[2]) }] } as Issue;
  overrides = [];
  es = null;
  vi.stubGlobal('fetch', vi.fn(fakeFetch));
  vi.stubGlobal('EventSource', FakeEventSource);
});
afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

async function renderBoard() {
  render(<App />);
  await screen.findByText('Charlie');
  await act(async () => {});
}

const card = (title: string) =>
  screen.getAllByText(title).map((el) => el.closest('[draggable]')).find(Boolean) as HTMLElement;

async function openDrawer(title: string, ref: string) {
  await userEvent.click(card(title));
  return screen.findByRole('dialog', { name: new RegExp(ref) });
}

const isLinkPost = (u: URL, m: string) => m === 'POST' && u.pathname.endsWith('/links');
const isCheckPost = (u: URL, m: string) => m === 'POST' && u.pathname.endsWith('/checklist');

// A reply the test lets go when it wants.
function deferred() {
  let resolve!: (r: Response) => void;
  let reject!: (e: unknown) => void;
  const promise = new Promise<Response>((res, rej) => {
    resolve = res;
    reject = rej;
  });
  return { promise, resolve, reject };
}

// Every element anywhere in the document whose text holds `text` and that a
// screen reader could reach (not inside aria-hidden).
function accessibleCopies(text: RegExp) {
  const out: Element[] = [];
  const walker = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT);
  for (let n = walker.nextNode(); n; n = walker.nextNode()) {
    if (!text.test(n.textContent ?? '')) continue;
    const el = n.parentElement!;
    if (el.closest('[aria-hidden="true"]')) continue;
    out.push(el);
  }
  return out;
}

describe('drawer link errors (QA)', () => {
  it('refused, then accepted: the alert goes away and the link shows', async () => {
    let refuse = true;
    overrides.push((u, m) => (isLinkPost(u, m) && refuse ? Promise.resolve(json(409, { error: 'conflict: already linked' })) : undefined));
    await renderBoard();
    const drawer = await openDrawer('Bravo', 'DEV-2');
    const field = within(drawer).getByPlaceholderText('DEV-…');
    await userEvent.type(field, 'DEV-1{Enter}');
    expect((await within(drawer).findByRole('alert')).textContent).toMatch(/already linked/);
    refuse = false;
    await userEvent.click(within(drawer).getByRole('button', { name: /^Link$/ }));
    await waitFor(() => expect(within(drawer).queryByRole('alert')).toBeNull());
    await within(drawer).findByText('Alpha');
    expect((field as HTMLInputElement).value).toBe('');
  });

  it('a network error (fetch rejects) is an alert inside the dialog', async () => {
    overrides.push((u, m) => (isLinkPost(u, m) ? Promise.reject(new TypeError('Failed to fetch')) : undefined));
    await renderBoard();
    const drawer = await openDrawer('Bravo', 'DEV-2');
    await userEvent.type(within(drawer).getByPlaceholderText('DEV-…'), 'DEV-1{Enter}');
    const alert = await within(drawer).findByRole('alert');
    expect(alert.textContent).toMatch(/Failed to fetch/);
    expect(screen.getAllByRole('alert')).toEqual([alert]);
  });

  it('a non-JSON 502 is an alert naming the status', async () => {
    overrides.push((u, m) =>
      isLinkPost(u, m) ? Promise.resolve(new Response('<html>Bad gateway</html>', { status: 502 })) : undefined
    );
    await renderBoard();
    const drawer = await openDrawer('Bravo', 'DEV-2');
    await userEvent.type(within(drawer).getByPlaceholderText('DEV-…'), 'DEV-1{Enter}');
    expect((await within(drawer).findByRole('alert')).textContent).toMatch(/HTTP 502/);
  });

  it('many rapid refusals leave exactly one alert, with one copy of the message', async () => {
    overrides.push((u, m) => (isLinkPost(u, m) ? Promise.resolve(json(400, { error: 'validation error: nope' })) : undefined));
    await renderBoard();
    const drawer = await openDrawer('Bravo', 'DEV-2');
    await userEvent.type(within(drawer).getByPlaceholderText('DEV-…'), 'DEV-1');
    const button = within(drawer).getByRole('button', { name: /^Link$/ });
    for (let i = 0; i < 8; i++) fireEvent.click(button);
    await within(drawer).findByRole('alert');
    await act(async () => {});
    expect(within(drawer).getAllByRole('alert')).toHaveLength(1);
    expect(accessibleCopies(/validation error: nope/)).toHaveLength(1);
  });

  it('an empty target sends nothing and shows no alert', async () => {
    const fetchSpy = globalThis.fetch as unknown as { mock: { calls: unknown[][] } };
    await renderBoard();
    const drawer = await openDrawer('Bravo', 'DEV-2');
    const before = fetchSpy.mock.calls.length;
    await userEvent.type(within(drawer).getByPlaceholderText('DEV-…'), '   {Enter}');
    await act(async () => {});
    expect(fetchSpy.mock.calls.length).toBe(before);
    expect(within(drawer).queryByRole('alert')).toBeNull();
  });

  it('a refusal that arrives after another issue was opened is not shown on that issue', async () => {
    const reply = deferred();
    overrides.push((u, m) => (isLinkPost(u, m) ? reply.promise : undefined));
    await renderBoard();
    const drawer = await openDrawer('Bravo', 'DEV-2');
    await userEvent.type(within(drawer).getByPlaceholderText('DEV-…'), 'DEV-1{Enter}');
    // Go to Charlie through Bravo's link while the link request is out.
    await userEvent.click(within(drawer).getByRole('button', { name: /DEV-3/ }));
    const next = await screen.findByRole('dialog', { name: /DEV-3/ });
    await within(next).findByText('Charlie');
    await act(async () => reply.resolve(json(400, { error: 'validation error: DEV-2 cannot link here' })));
    await act(async () => {});
    // On main this error shows as plain text; with role="alert" it is also read out.
    expect(within(next).queryByText(/cannot link here/)).toBeNull();
    expect(within(next).queryByRole('alert')).toBeNull();
  });

  it('an older refusal that arrives after a newer link succeeded leaves no alert', async () => {
    const first = deferred();
    let n = 0;
    overrides.push((u, m) => (isLinkPost(u, m) && n++ === 0 ? first.promise : undefined));
    await renderBoard();
    const drawer = await openDrawer('Bravo', 'DEV-2');
    const field = within(drawer).getByPlaceholderText('DEV-…');
    await userEvent.type(field, 'DEV-9{Enter}'); // out, slow
    await userEvent.clear(field);
    await userEvent.type(field, 'DEV-1{Enter}'); // accepted at once
    await within(drawer).findByText('Alpha');
    await act(async () => first.resolve(json(404, { error: 'not found: issue' })));
    await act(async () => {});
    expect(within(drawer).queryByText(/not found: issue/)).toBeNull();
    expect(within(drawer).queryByRole('alert')).toBeNull();
  });
});

describe('drawer checklist errors (QA)', () => {
  beforeEach(() => {
    issues[1] = { ...issues[1], description: '- [ ] write docs' };
    issues[2] = { ...issues[2], description: '- [ ] other item' };
  });

  it('refused while another issue is opened meanwhile: no alert on the new one', async () => {
    const reply = deferred();
    overrides.push((u, m) => (isCheckPost(u, m) ? reply.promise : undefined));
    await renderBoard();
    const drawer = await openDrawer('Bravo', 'DEV-2');
    await userEvent.click(await within(drawer).findByRole('checkbox'));
    await userEvent.click(within(drawer).getByRole('button', { name: /DEV-3/ }));
    const next = await screen.findByRole('dialog', { name: /DEV-3/ });
    await within(next).findByText('other item');
    await act(async () => reply.resolve(json(409, { error: 'conflict: the description changed' })));
    await act(async () => {});
    expect(within(next).queryByRole('alert')).toBeNull();
  });

  it('a refused tick then an SSE update of the issue keeps one alert, still inside the dialog', async () => {
    overrides.push((u, m) =>
      isCheckPost(u, m) ? Promise.resolve(json(409, { error: 'conflict: the description changed' })) : undefined
    );
    await renderBoard();
    const drawer = await openDrawer('Bravo', 'DEV-2');
    await userEvent.click(await within(drawer).findByRole('checkbox'));
    await within(drawer).findByRole('alert');
    issues[1] = { ...issues[1], description: '- [ ] write docs\n- [ ] and tests' };
    act(() => es!.onmessage?.({ data: JSON.stringify({ type: 'issue.updated', payload: issues[1] }) } as MessageEvent));
    await within(drawer).findByText('and tests');
    expect(within(drawer).getAllByRole('alert')).toHaveLength(1);
    expect(accessibleCopies(/description changed/)).toHaveLength(1);
  });

  it('a refused tick then a successful one clears the alert', async () => {
    let refuse = true;
    overrides.push((u, m) =>
      isCheckPost(u, m) && refuse ? Promise.resolve(json(409, { error: 'conflict: the description changed' })) : undefined
    );
    await renderBoard();
    const drawer = await openDrawer('Bravo', 'DEV-2');
    await userEvent.click(await within(drawer).findByRole('checkbox'));
    await within(drawer).findByRole('alert');
    refuse = false;
    await userEvent.click(within(drawer).getByRole('checkbox'));
    await waitFor(() => expect(within(drawer).queryByRole('alert')).toBeNull());
  });

  it('a network error on a tick is an alert', async () => {
    overrides.push((u, m) => (isCheckPost(u, m) ? Promise.reject(new TypeError('Failed to fetch')) : undefined));
    await renderBoard();
    const drawer = await openDrawer('Bravo', 'DEV-2');
    await userEvent.click(await within(drawer).findByRole('checkbox'));
    expect((await within(drawer).findByRole('alert')).textContent).toMatch(/Failed to fetch/);
  });

  it('a stale checklist error does not come back as a new alert after the description is edited and saved', async () => {
    overrides.push((u, m) =>
      isCheckPost(u, m) ? Promise.resolve(json(409, { error: 'conflict: the description changed' })) : undefined
    );
    await renderBoard();
    const drawer = await openDrawer('Bravo', 'DEV-2');
    await userEvent.click(await within(drawer).findByRole('checkbox'));
    await within(drawer).findByRole('alert');
    await userEvent.click(within(drawer).getByRole('button', { name: 'Edit Markdown' }));
    expect(within(drawer).queryByRole('alert')).toBeNull();
    await userEvent.click(within(drawer).getByRole('button', { name: 'Save description' }));
    await within(drawer).findByRole('button', { name: 'Edit Markdown' });
    await act(async () => {});
    // The save succeeded: an alert now would announce an error that is over.
    expect(within(drawer).queryByText(/description changed/)).toBeNull();
    expect(within(drawer).queryByRole('alert')).toBeNull();
  });
});

describe('palette search errors (QA)', () => {
  function openPalette() {
    fireEvent.keyDown(window, { key: 'k', ctrlKey: true });
    return screen.getByRole('dialog', { name: 'Command palette' });
  }

  it('error, then a valid query: the status empties and results show', async () => {
    await renderBoard();
    const palette = openPalette();
    const status = within(palette).getByRole('status');
    const box = within(palette).getByRole('textbox');
    await userEvent.type(box, 'bad:x');
    await waitFor(() => expect(status.textContent).toMatch(/unknown filter "bad:"/));
    await userEvent.clear(box);
    await userEvent.type(box, 'alp');
    await within(palette).findByText('Alpha');
    expect(status.textContent).toBe('');
    expect(within(palette).getAllByRole('status')).toEqual([status]);
  });

  it('error, then close and reopen: the status is there and empty', async () => {
    await renderBoard();
    let palette = openPalette();
    await userEvent.type(within(palette).getByRole('textbox'), 'bad:x');
    await waitFor(() => expect(within(palette).getByRole('status').textContent).toMatch(/unknown filter/));
    await userEvent.keyboard('{Escape}');
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
    palette = openPalette();
    expect(within(palette).getByRole('status').textContent).toBe('');
    expect(accessibleCopies(/unknown filter "bad:"/)).toHaveLength(0);
    // A valid query after reopening never shows the old error, even before its reply.
    await userEvent.type(within(palette).getByRole('textbox'), 'a');
    expect(within(palette).getByRole('status').textContent).toBe('');
  });

  it('error, then the query is emptied: quick actions show and the status is empty', async () => {
    await renderBoard();
    const palette = openPalette();
    const box = within(palette).getByRole('textbox');
    await userEvent.type(box, 'bad:x');
    await waitFor(() => expect(within(palette).getByRole('status').textContent).toMatch(/unknown filter/));
    await userEvent.clear(box);
    expect(within(palette).getByRole('status').textContent).toBe('');
    expect(within(palette).getByText('Create new issue')).toBeTruthy();
  });

  it('exactly one accessible copy of the error; the visible copy is aria-hidden', async () => {
    await renderBoard();
    const palette = openPalette();
    await userEvent.type(within(palette).getByRole('textbox'), 'bad:x');
    await waitFor(() => expect(within(palette).getByRole('status').textContent).toMatch(/unknown filter/));
    const copies = accessibleCopies(/unknown filter "bad:"/);
    expect(copies).toHaveLength(1);
    expect(copies[0].closest('[role="status"]')).not.toBeNull();
    // The visible copy is still on screen for sighted users.
    expect(within(palette).getAllByText(/unknown filter "bad:"/, { ignore: false }).length).toBeGreaterThanOrEqual(1);
  });

  it('a network error on search is read from the status region', async () => {
    overrides.push((u) => (u.pathname === '/api/search' ? Promise.reject(new TypeError('Failed to fetch')) : undefined));
    await renderBoard();
    const palette = openPalette();
    await userEvent.type(within(palette).getByRole('textbox'), 'zz');
    await waitFor(() => expect(within(palette).getByRole('status').textContent).toMatch(/Failed to fetch/));
  });

  it('a different error replaces the first in the same region', async () => {
    await renderBoard();
    const palette = openPalette();
    const status = within(palette).getByRole('status');
    const box = within(palette).getByRole('textbox');
    await userEvent.type(box, 'bad:x');
    await waitFor(() => expect(status.textContent).toMatch(/"bad:"/));
    await userEvent.clear(box);
    await userEvent.type(box, 'worse:x');
    await waitFor(() => expect(status.textContent).toMatch(/"worse:"/));
    expect(within(palette).getAllByRole('status')).toEqual([status]);
  });

  it("the filter box's status and the palette's are separate, and the palette's is inside the dialog", async () => {
    await renderBoard();
    const filter = screen.getByPlaceholderText(/filter/i);
    await userEvent.type(filter, 'bad:x{Enter}');
    await screen.findByText(/unknown filter "bad:"/);
    const palette = openPalette();
    const inPalette = within(palette).getByRole('status');
    expect(inPalette.textContent).toBe(''); // the filter's error is not repeated in the palette
    await userEvent.type(within(palette).getByRole('textbox'), 'bad:y');
    await waitFor(() => expect(inPalette.textContent).toMatch(/unknown filter/));
    // Two regions in the page, one per place, each holding its own error.
    const all = screen.getAllByRole('status');
    expect(all.filter((s) => palette.contains(s))).toEqual([inPalette]);
  });
});

describe('drawer alert and the board (QA)', () => {
  it('a drawer alert is inside the modal dialog, not loose in the page', async () => {
    overrides.push((u, m) => (isLinkPost(u, m) ? Promise.resolve(json(400, { error: 'validation error: nope' })) : undefined));
    await renderBoard();
    const drawer = await openDrawer('Bravo', 'DEV-2');
    await userEvent.type(within(drawer).getByPlaceholderText('DEV-…'), 'DEV-1{Enter}');
    const alert = await within(drawer).findByRole('alert');
    expect(drawer.getAttribute('aria-modal')).toBe('true');
    expect(screen.getAllByRole('alert')).toEqual([alert]);
  });

  it('closing the drawer with an alert removes the alert from the page', async () => {
    overrides.push((u, m) => (isLinkPost(u, m) ? Promise.resolve(json(400, { error: 'validation error: nope' })) : undefined));
    await renderBoard();
    const drawer = await openDrawer('Bravo', 'DEV-2');
    await userEvent.type(within(drawer).getByPlaceholderText('DEV-…'), 'DEV-1{Enter}');
    await within(drawer).findByRole('alert');
    act(() => drawer.focus());
    await userEvent.keyboard('{Escape}');
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
    expect(screen.queryByRole('alert')).toBeNull();
    // Reopening the same issue starts clean.
    const again = await openDrawer('Bravo', 'DEV-2');
    expect(within(again).queryByRole('alert')).toBeNull();
  });
});
