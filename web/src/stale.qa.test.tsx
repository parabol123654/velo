// @vitest-environment jsdom
// QA for SPEC: "The palette shows the results of the query as typed now, never
// a late reply to an earlier one. The drawer refreshes when the issue, its
// parent, one of its sub-issues ..., a linked issue or its comments change; an
// issue from another project is shown with that project's states, labels and
// cycles."
import { act } from 'react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { App } from './App';
import type { Issue } from './api';

const me = { id: 'u1', email: 'me@velo.dev', name: 'Me', role: 'admin', created_at: '' };
const dev = { id: 'p1', key: 'DEV', name: 'Dev', description: '', issue_seq: 3, issue_count: 3, open_issue_count: 3, created_at: '' };
const ops = { id: 'p2', key: 'OPS', name: 'Ops', description: '', issue_seq: 2, issue_count: 2, open_issue_count: 2, created_at: '' };
const qa = { id: 'p3', key: 'QAX', name: 'Qax', description: '', issue_seq: 1, issue_count: 1, open_issue_count: 1, created_at: '' };
const todo = { id: 's1', project_id: 'p1', name: 'Todo', category: 'unstarted', color: '#888', position: 1 };
const done = { id: 's2', project_id: 'p1', name: 'Done', category: 'completed', color: '#0a0', position: 2 };
const triage = { id: 'o1', project_id: 'p2', name: 'Triage', category: 'unstarted', color: '#888', position: 1 };
const shipped = { id: 'o2', project_id: 'p2', name: 'Shipped', category: 'completed', color: '#0a0', position: 2 };
const qOpen = { id: 'q1', project_id: 'p3', name: 'Open', category: 'unstarted', color: '#888', position: 1 };
const qClosed = { id: 'q2', project_id: 'p3', name: 'Closed', category: 'completed', color: '#0a0', position: 2 };
const devLabel = { id: 'l1', project_id: 'p1', name: 'frontend', color: '#888' };
const opsLabel = { id: 'l9', project_id: 'p2', name: 'incident', color: '#888' };
const qaLabel = { id: 'l20', project_id: 'p3', name: 'flaky', color: '#888' };
const devCycle = { id: 'c1', project_id: 'p1', name: 'Sprint DEV', status: 'active' };
const opsCycle = { id: 'c9', project_id: 'p2', name: 'Sprint OPS', status: 'active' };

const issue = (n: number, title: string, extra: Partial<Issue> = {}): Issue =>
  ({
    id: `i${n}`, project_id: 'p1', project_key: 'DEV', number: n, identifier: `DEV-${n}`, title, description: '',
    state_id: 's1', state_name: 'Todo', state_category: 'unstarted', state_color: '#888', priority: 0,
    creator_id: 'u1', creator_name: 'Me', position: n * 1000, labels: [], sub_issue_count: 0, sub_issue_done_count: 0,
    comment_count: 0, blocked_by_count: 0, created_at: '', updated_at: '', ...extra,
  }) as Issue;
const opsI = (n: number, title: string, extra: Partial<Issue> = {}) =>
  issue(n, title, {
    id: `o-i${n}`, project_id: 'p2', project_key: 'OPS', identifier: `OPS-${n}`, state_id: 'o1', state_name: 'Triage', ...extra,
  });
const summary = (i: Issue) => ({
  id: i.id, identifier: i.identifier, title: i.title, state_id: i.state_id, state_name: i.state_name,
  state_category: i.state_category, state_color: i.state_color, priority: i.priority,
});

let issues: Issue[]; // every project's issues
let es: FakeEventSource | null;
let calls: { method: string; path: string; search: string; body?: string }[];

const json = (status: number, body: unknown) =>
  new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });

const bundles: Record<string, () => unknown> = {
  DEV: () => ({ project: dev, states: [todo, done], labels: [devLabel], cycles: [devCycle] }),
  OPS: () => ({ project: ops, states: [triage, shipped], labels: [opsLabel], cycles: [opsCycle] }),
  QAX: () => ({ project: qa, states: [qOpen, qClosed], labels: [qaLabel], cycles: [] }),
};

async function fakeFetch(input: RequestInfo | URL, init?: RequestInit): Promise<Response> {
  const url = new URL(String(input), 'http://velo.test');
  const method = init?.method ?? 'GET';
  const path = url.pathname;
  calls.push({ method, path, search: url.search, body: init?.body as string | undefined });
  if (path === '/api/auth/status') return json(200, { has_users: true, user: me });
  if (path === '/api/projects') return json(200, [dev, ops, qa]);
  if (path === '/api/users') return json(200, [me]);
  if (path === '/api/filters') return json(200, []);
  const pm = path.match(/^\/api\/projects\/(DEV|OPS|QAX)$/);
  if (pm) return json(200, bundles[pm[1]]());
  if (path === '/api/search') return json(200, []);
  if (path === '/api/notifications') return json(200, { notifications: [], unread_count: 0 });
  if (path === '/api/issues' && method === 'GET') {
    const p = url.searchParams.get('project');
    return json(200, issues.filter((i) => !p || i.project_key === p));
  }
  const m = path.match(/^\/api\/issues\/((DEV|OPS|QAX)-\d+)$/);
  if (m) {
    const cur = issues.find((i) => i.identifier === m[1]);
    if (!cur) return json(404, { error: 'not found' });
    if (method === 'PATCH') {
      const patch = JSON.parse(String(init?.body ?? '{}'));
      const next = { ...cur, ...patch } as Issue;
      issues = issues.map((i) => (i.id === cur.id ? next : i));
      return json(200, next);
    }
    if (url.searchParams.get('detail')) return json(200, { issue: cur, comments: [], activities: [] });
    return json(200, cur);
  }
  return json(404, { error: `fake API: no ${method} ${path}` });
}

class FakeEventSource {
  onmessage: ((e: MessageEvent) => void) | null = null;
  onerror: (() => void) | null = null;
  constructor() {
    es = this; // eslint-disable-line @typescript-eslint/no-this-alias
  }
  addEventListener() {}
  close() {}
}
const emit = (type: string, payload: unknown) =>
  act(() => es!.onmessage!({ data: JSON.stringify({ type, payload }) } as MessageEvent));

type Fetch = typeof fakeFetch;
type Handler = (url: string, init?: RequestInit) => Promise<Response> | null;
let handlers: Handler[];
// override answers the requests fn handles (a non-null return), the rest as
// before; the latest override is asked first.
function override(fn: Handler) {
  handlers.unshift(fn);
  (globalThis.fetch as unknown as { mockImplementation: (f: Fetch) => void }).mockImplementation((i, init) => {
    for (const h of handlers) {
      const r = h(String(i), init);
      if (r) {
        const url = new URL(String(i), 'http://velo.test');
        calls.push({ method: init?.method ?? 'GET', path: url.pathname, search: url.search, body: init?.body as string });
        return r;
      }
    }
    return fakeFetch(i, init);
  });
}
const deferred = () => {
  let resolve: (r: Response) => void = () => {};
  const promise = new Promise<Response>((r) => (resolve = r));
  return { promise, resolve };
};
const count = (method: string, path: string, pred: (search: string) => boolean = () => true) =>
  calls.filter((c) => c.method === method && c.path === path && pred(c.search)).length;
const detailGets = (ident: string) => count('GET', `/api/issues/${ident}`, (s) => s.includes('detail'));

beforeEach(() => {
  issues = [issue(1, 'Alpha'), issue(2, 'Bravo'), issue(3, 'Charlie'), opsI(1, 'Pager'), opsI(2, 'Rotation')];
  es = null;
  calls = [];
  handlers = [];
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
async function openDrawer(title: string, ident: string) {
  await userEvent.click(card(title));
  return screen.findByRole('dialog', { name: new RegExp(ident) });
}
async function openPalette() {
  fireEvent.keyDown(window, { key: 'k', ctrlKey: true });
  const palette = await screen.findByRole('dialog', { name: /Command palette/ });
  return { palette, input: within(palette).getByPlaceholderText(/Search issues/) as HTMLInputElement };
}
async function openFromPalette(found: Issue) {
  override((u) => (u.startsWith('/api/search') ? Promise.resolve(json(200, [found])) : null));
  const { palette, input } = await openPalette();
  fireEvent.change(input, { target: { value: found.title } });
  await userEvent.click(await within(palette).findByText(found.title));
  return screen.findByRole('dialog', { name: new RegExp(found.identifier) });
}
const statusOptions = (drawer: HTMLElement) =>
  [...(within(drawer).getByRole('combobox', { name: 'Status' }) as HTMLSelectElement).options].map((o) => o.textContent);
const cycleOptions = (drawer: HTMLElement) =>
  [...(within(drawer).getByRole('combobox', { name: /Cycle/ }) as HTMLSelectElement).options].map((o) => o.textContent);
const searchSent = (q: string) => count('GET', '/api/search', (s) => new URLSearchParams(s).get('q') === q);

describe('QA: the palette', () => {
  it('a reply that arrives after the palette was closed and reopened is not shown', async () => {
    await renderBoard();
    const slow = deferred();
    override((u) => {
      if (!u.startsWith('/api/search')) return null;
      const q = new URL(u, 'http://velo.test').searchParams.get('q');
      return q === 'b' ? slow.promise : Promise.resolve(json(200, [issues[2]]));
    });
    let { palette, input } = await openPalette();
    fireEvent.change(input, { target: { value: 'b' } });
    await waitFor(() => expect(searchSent('b')).toBe(1));
    fireEvent.keyDown(input, { key: 'Escape' });
    await waitFor(() => expect(screen.queryByRole('dialog', { name: /Command palette/ })).toBeNull());
    ({ palette, input } = await openPalette());
    fireEvent.change(input, { target: { value: 'c' } });
    await within(palette).findByText('Charlie');
    await act(async () => slow.resolve(json(200, [issues[1]])));
    await act(async () => {});
    expect(within(palette).queryByText('Bravo')).toBeNull();
    expect(within(palette).getByText('Charlie')).toBeTruthy();
  });

  it('a reply that arrives while the palette is closed does not show up when a slow next search is pending', async () => {
    await renderBoard();
    const first = deferred();
    const second = deferred();
    override((u) => {
      if (!u.startsWith('/api/search')) return null;
      const q = new URL(u, 'http://velo.test').searchParams.get('q');
      return q === 'b' ? first.promise : second.promise;
    });
    let { palette, input } = await openPalette();
    fireEvent.change(input, { target: { value: 'b' } });
    await waitFor(() => expect(searchSent('b')).toBe(1));
    fireEvent.keyDown(input, { key: 'Escape' });
    await waitFor(() => expect(screen.queryByRole('dialog', { name: /Command palette/ })).toBeNull());
    await act(async () => first.resolve(json(200, [issues[1]])));
    ({ palette, input } = await openPalette());
    fireEvent.change(input, { target: { value: 'zz' } });
    await waitFor(() => expect(searchSent('zz')).toBe(1));
    expect(within(palette).queryByText('Bravo')).toBeNull();
    await act(async () => second.resolve(json(200, [])));
  });

  it('a search error that arrives late does not replace the newer results', async () => {
    await renderBoard();
    const slow = deferred();
    override((u) => {
      if (!u.startsWith('/api/search')) return null;
      const q = new URL(u, 'http://velo.test').searchParams.get('q');
      return q === 'b:' ? slow.promise : Promise.resolve(json(200, [issues[0]]));
    });
    const { palette, input } = await openPalette();
    fireEvent.change(input, { target: { value: 'b:' } });
    await waitFor(() => expect(searchSent('b:')).toBe(1));
    fireEvent.change(input, { target: { value: 'alpha' } });
    await within(palette).findByText('Alpha');
    await act(async () => slow.resolve(json(400, { error: 'validation error: unknown filter key "b"' })));
    await act(async () => {});
    expect(within(palette).queryByText(/unknown filter key/)).toBeNull();
    expect(within(palette).getByText('Alpha')).toBeTruthy();
  });

  it('a late reply to an earlier search does not replace a newer search error', async () => {
    await renderBoard();
    const slow = deferred();
    override((u) => {
      if (!u.startsWith('/api/search')) return null;
      const q = new URL(u, 'http://velo.test').searchParams.get('q');
      return q === 'b' ? slow.promise : Promise.resolve(json(400, { error: 'validation error: unknown filter key "x"' }));
    });
    const { palette, input } = await openPalette();
    fireEvent.change(input, { target: { value: 'b' } });
    await waitFor(() => expect(searchSent('b')).toBe(1));
    fireEvent.change(input, { target: { value: 'x:1' } });
    await waitFor(() => expect(within(palette).getAllByText(/unknown filter key "x"/).length).toBeGreaterThan(0));
    await act(async () => slow.resolve(json(200, [issues[1]])));
    await act(async () => {});
    expect(within(palette).queryByText('Bravo')).toBeNull();
    expect(within(palette).getAllByText(/unknown filter key "x"/).length).toBeGreaterThan(0);
  });
});

describe('QA: an issue from another project', () => {
  it('opening OPS-1, then DEV-2 through a link, shows DEV states, labels and cycles for DEV-2', async () => {
    issues[3] = { ...issues[3], links: [{ kind: 'relates', issue: summary(issues[1]) }] } as Issue;
    await renderBoard();
    const ops1 = await openFromPalette(issues[3]);
    await waitFor(() => expect(statusOptions(ops1)).toEqual(['Triage', 'Shipped']));
    await userEvent.click(within(ops1).getByText('Bravo'));
    const dev2 = await screen.findByRole('dialog', { name: /DEV-2/ });
    await act(async () => {});
    expect(statusOptions(dev2)).toEqual(['Todo', 'Done']);
    expect(cycleOptions(dev2)).toEqual(['No cycle', 'Sprint DEV']);
    expect(within(dev2).getByRole('button', { name: /frontend/ })).toBeTruthy();
    expect(within(dev2).queryByRole('button', { name: /incident/ })).toBeNull();
  });

  it('opening OPS-1, then OPS-2, never shows DEV options for OPS-2', async () => {
    issues[3] = { ...issues[3], parent_id: 'o-i2', parent_identifier: 'OPS-2' };
    await renderBoard();
    const ops1 = await openFromPalette(issues[3]);
    await waitFor(() => expect(statusOptions(ops1)).toEqual(['Triage', 'Shipped']));
    const bundle = deferred();
    override((u) => (u === '/api/projects/OPS' ? bundle.promise : null));
    const seen: (string | null)[][] = [];
    const watch = new MutationObserver(() => {
      const d = screen.queryByRole('dialog', { name: /OPS-2/ });
      const sel = d && (within(d).queryByRole('combobox', { name: 'Status' }) as HTMLSelectElement | null);
      if (sel) seen.push([...sel.options].map((o) => o.textContent));
    });
    watch.observe(document.body, { subtree: true, childList: true, characterData: true });
    await userEvent.click(within(ops1).getByText(/Parent: OPS-2/));
    const ops2 = await screen.findByRole('dialog', { name: /OPS-2/ });
    await act(async () => {});
    for (const opts of seen) expect(opts.some((o) => o === 'Todo' || o === 'Done')).toBe(false);
    await act(async () => bundle.resolve(json(200, bundles.OPS())));
    await waitFor(() => expect(statusOptions(ops2)).toEqual(['Triage', 'Shipped']));
    watch.disconnect();
    for (const opts of seen) expect(opts.some((o) => o === 'Todo' || o === 'Done')).toBe(false);
  });

  it('opening OPS-1, then an issue of a third project, does not show OPS options while that bundle loads', async () => {
    const qax = issue(1, 'Quokka', {
      id: 'q-i1', project_id: 'p3', project_key: 'QAX', identifier: 'QAX-1', state_id: 'q1', state_name: 'Open',
    });
    issues.push(qax);
    issues[3] = { ...issues[3], links: [{ kind: 'relates', issue: summary(qax) }] } as Issue;
    await renderBoard();
    const ops1 = await openFromPalette(issues[3]);
    await waitFor(() => expect(statusOptions(ops1)).toEqual(['Triage', 'Shipped']));
    const bundle = deferred();
    override((u) => (u === '/api/projects/QAX' ? bundle.promise : null));
    await userEvent.click(within(ops1).getByText('Quokka'));
    const q1 = await screen.findByRole('dialog', { name: /QAX-1/ });
    await act(async () => {});
    expect(statusOptions(q1)).toEqual(['Open']); // the fallback from the issue itself
    expect(within(q1).queryByRole('button', { name: /incident/ })).toBeNull();
    await act(async () => bundle.resolve(json(200, bundles.QAX())));
    await waitFor(() => expect(statusOptions(q1)).toEqual(['Open', 'Closed']));
    expect(within(q1).getByRole('button', { name: /flaky/ })).toBeTruthy();
  });

  it('changing the status of an OPS issue sends the OPS state id', async () => {
    await renderBoard();
    const ops1 = await openFromPalette(issues[3]);
    await waitFor(() => expect(statusOptions(ops1)).toEqual(['Triage', 'Shipped']));
    fireEvent.change(within(ops1).getByRole('combobox', { name: 'Status' }), { target: { value: 'o2' } });
    await waitFor(() => expect(count('PATCH', '/api/issues/OPS-1')).toBe(1));
    const patch = calls.find((c) => c.method === 'PATCH' && c.path === '/api/issues/OPS-1')!;
    expect(JSON.parse(patch.body!)).toEqual({ state_id: 'o2' });
  });

  it('choosing a cycle for an OPS issue sends the OPS cycle id', async () => {
    await renderBoard();
    const ops1 = await openFromPalette(issues[3]);
    await waitFor(() => expect(cycleOptions(ops1)).toEqual(['No cycle', 'Sprint OPS']));
    fireEvent.change(within(ops1).getByRole('combobox', { name: /Cycle/ }), { target: { value: 'c9' } });
    await waitFor(() => expect(count('PATCH', '/api/issues/OPS-1')).toBe(1));
    const patch = calls.find((c) => c.method === 'PATCH' && c.path === '/api/issues/OPS-1')!;
    expect(JSON.parse(patch.body!)).toMatchObject({ cycle_id: 'c9' });
  });

  it('a bundle that fails to load is an alert naming the project, and the issue\'s own state stays selectable', async () => {
    await renderBoard();
    override((u) => (u === '/api/projects/OPS' ? Promise.resolve(json(500, { error: 'internal server error' })) : null));
    const ops1 = await openFromPalette(issues[3]);
    const alert = await within(ops1).findByRole('alert');
    expect(alert.textContent).toMatch(/Could not load OPS's states and labels: .*internal server error/);
    expect(statusOptions(ops1)).toEqual(['Triage']);
    expect((within(ops1).getByRole('combobox', { name: 'Status' }) as HTMLSelectElement).value).toBe('o1');
    expect(statusOptions(ops1)).not.toContain('Todo');
  });

  it('a bundle failure that arrives after another issue was opened is not shown on it', async () => {
    issues[3] = { ...issues[3], links: [{ kind: 'relates', issue: summary(issues[1]) }] } as Issue;
    await renderBoard();
    const ops1 = await openFromPalette(issues[3]);
    await waitFor(() => expect(statusOptions(ops1)).toEqual(['Triage', 'Shipped']));
    const bundle = deferred();
    override((u) => (u === '/api/projects/OPS' ? bundle.promise : null));
    await emit('label.created', { ...opsLabel, id: 'l99', name: 'pager' }); // reloads the OPS bundle
    await waitFor(() => expect(count('GET', '/api/projects/OPS')).toBeGreaterThanOrEqual(2));
    await userEvent.click(within(ops1).getByText('Bravo'));
    const dev2 = await screen.findByRole('dialog', { name: /DEV-2/ });
    await act(async () => bundle.resolve(json(500, { error: 'boom' })));
    await act(async () => {});
    expect(within(dev2).queryByRole('alert')).toBeNull();
  });

  it('a reload that succeeds after a failed one clears the "Could not load" alert', async () => {
    await renderBoard();
    let fail = true;
    override((u) =>
      u === '/api/projects/OPS' && fail ? Promise.resolve(json(500, { error: 'internal server error' })) : null
    );
    const ops1 = await openFromPalette(issues[3]);
    await within(ops1).findByText(/Could not load OPS/);
    fail = false;
    await emit('state.updated', { ...triage });
    await waitFor(() => expect(statusOptions(ops1)).toEqual(['Triage', 'Shipped']));
    expect(within(ops1).queryByText(/Could not load OPS/)).toBeNull();
  });

  it('switching the board to OPS while OPS-1 is open keeps OPS options', async () => {
    await renderBoard();
    const ops1 = await openFromPalette(issues[3]);
    await waitFor(() => expect(statusOptions(ops1)).toEqual(['Triage', 'Shipped']));
    const opsButton = screen.getAllByText('OPS').map((e) => e.closest('button')).find(Boolean)!;
    fireEvent.click(opsButton);
    await waitFor(() => expect(opsButton.getAttribute('aria-current')).toBe('true'));
    await act(async () => {});
    expect(statusOptions(ops1)).toEqual(['Triage', 'Shipped']);
    expect(within(ops1).getByRole('button', { name: /incident/ })).toBeTruthy();
    expect(within(ops1).queryByRole('button', { name: /frontend/ })).toBeNull();
  });

  it('switching the board to OPS while DEV-1 is open shows DEV options for DEV-1', async () => {
    await renderBoard();
    const dev1 = await openDrawer('Alpha', 'DEV-1');
    expect(statusOptions(dev1)).toEqual(['Todo', 'Done']);
    const opsButton = screen.getAllByText('OPS').map((e) => e.closest('button')).find(Boolean)!;
    fireEvent.click(opsButton);
    await waitFor(() => expect(opsButton.getAttribute('aria-current')).toBe('true'));
    await waitFor(() => expect(count('GET', '/api/projects/DEV')).toBeGreaterThanOrEqual(2));
    await act(async () => {});
    expect(statusOptions(dev1)).toEqual(['Todo', 'Done']);
    expect(within(dev1).getByRole('button', { name: /frontend/ })).toBeTruthy();
    expect(within(dev1).queryByRole('button', { name: /incident/ })).toBeNull();
  });
});

describe('QA: the drawer refresh', () => {
  it('a deleted parent clears the parent shown', async () => {
    issues[1] = { ...issues[1], parent_id: 'i1', parent_identifier: 'DEV-1' };
    await renderBoard();
    const drawer = await openDrawer('Bravo', 'DEV-2');
    expect(within(drawer).getByText(/Parent: DEV-1/)).toBeTruthy();
    issues = issues.filter((i) => i.id !== 'i1');
    issues[0] = { ...issues[0], parent_id: undefined, parent_identifier: undefined };
    await emit('issue.deleted', { id: 'i1', identifier: 'DEV-1' });
    await waitFor(() => expect(within(drawer).queryByText(/Parent: DEV-1/)).toBeNull());
    expect(screen.getByRole('dialog', { name: /DEV-2/ })).toBeTruthy();
  });

  it('events about unrelated issues and comments do not refetch the detail', async () => {
    issues[0] = { ...issues[0], links: [{ kind: 'blocks', issue: summary(issues[2]) }] } as Issue;
    await renderBoard();
    await openDrawer('Alpha', 'DEV-1');
    await waitFor(() => expect(detailGets('DEV-1')).toBe(1));
    await emit('issue.updated', { ...issues[1], title: 'Bravo 2' });
    await emit('issue.created', issue(9, 'New', { id: 'i9' }));
    await emit('issue.deleted', { id: 'i8', identifier: 'DEV-8' });
    await emit('comment.created', { id: 'c1', issue_id: 'i2', body: 'x' });
    await emit('comment.created', { id: 'c2', issue_id: 'i3', body: 'on the linked issue' });
    await emit('label.created', { ...devLabel, id: 'l2', name: 'backend' });
    await emit('project.updated', dev);
    await act(async () => {});
    expect(detailGets('DEV-1')).toBe(1);
    expect(count('GET', '/api/projects/OPS')).toBe(0);
  });

  it('a comment on the open issue refetches the detail once', async () => {
    await renderBoard();
    await openDrawer('Alpha', 'DEV-1');
    await waitFor(() => expect(detailGets('DEV-1')).toBe(1));
    await emit('comment.created', { id: 'c1', issue_id: 'i1', body: 'x' });
    await waitFor(() => expect(detailGets('DEV-1')).toBe(2));
  });

  it('a new link made from the other side shows up', async () => {
    await renderBoard();
    const drawer = await openDrawer('Alpha', 'DEV-1');
    issues[2] = { ...issues[2], links: [{ kind: 'blocks', issue: summary(issues[0]) }] } as Issue;
    issues[0] = { ...issues[0], links: [{ kind: 'blocked_by', issue: summary(issues[2]) }] } as Issue;
    // The server publishes both ends; the other one first.
    await emit('issue.updated', issues[2]);
    await emit('issue.updated', issues[0]);
    expect(await within(drawer).findByText('DEV-3')).toBeTruthy();
  });

  it('a link removed from the other side is removed from the drawer', async () => {
    issues[0] = { ...issues[0], links: [{ kind: 'blocks', issue: summary(issues[2]) }] } as Issue;
    issues[2] = { ...issues[2], links: [{ kind: 'blocked_by', issue: summary(issues[0]) }] } as Issue;
    await renderBoard();
    const drawer = await openDrawer('Alpha', 'DEV-1');
    await within(drawer).findByText('DEV-3');
    issues[0] = { ...issues[0], links: [] } as Issue;
    issues[2] = { ...issues[2], links: [] } as Issue;
    await emit('issue.updated', issues[2]); // only the other end's event
    await waitFor(() => expect(within(drawer).queryByText('DEV-3')).toBeNull());
  });

  it('a late refresh reply does not replace a newer one', async () => {
    await renderBoard();
    const drawer = await openDrawer('Alpha', 'DEV-1');
    await waitFor(() => expect(detailGets('DEV-1')).toBe(1));
    const slow = deferred();
    let n = 0;
    override((u) => {
      if (!/^\/api\/issues\/DEV-1\?.*detail/.test(u)) return null;
      n++;
      if (n === 1) return slow.promise;
      return Promise.resolve(json(200, { issue: { ...issues[0], title: 'Alpha v2' }, comments: [], activities: [] }));
    });
    await emit('issue.updated', { ...issues[0], title: 'Alpha v1' });
    await emit('issue.updated', { ...issues[0], title: 'Alpha v2' });
    expect(await within(drawer).findByText('Alpha v2')).toBeTruthy();
    await act(async () => slow.resolve(json(200, { issue: { ...issues[0], title: 'Alpha v1' }, comments: [], activities: [] })));
    await act(async () => {});
    expect(within(drawer).queryByText('Alpha v1')).toBeNull();
    expect(within(drawer).getByText('Alpha v2')).toBeTruthy();
  });

  it('a failed refresh keeps the drawer open and what it shows', async () => {
    await renderBoard();
    const drawer = await openDrawer('Alpha', 'DEV-1');
    override((u) => (/^\/api\/issues\/DEV-1\?.*detail/.test(u) ? Promise.resolve(json(500, { error: 'boom' })) : null));
    await emit('issue.updated', { ...issues[0], title: 'Alpha new' });
    await waitFor(() => expect(detailGets('DEV-1')).toBe(2));
    await act(async () => {});
    expect(screen.getByRole('dialog', { name: /DEV-1/ })).toBe(drawer);
    expect(within(drawer).getByText('Alpha')).toBeTruthy();
    expect(within(drawer).queryByRole('alert')).toBeNull();
  });

  it('a project-scoped event reloads the other project\'s bundle, an issue event does not', async () => {
    await renderBoard();
    const ops1 = await openFromPalette(issues[3]);
    await waitFor(() => expect(statusOptions(ops1)).toEqual(['Triage', 'Shipped']));
    const before = count('GET', '/api/projects/OPS');
    await emit('issue.updated', { ...issues[3], title: 'Pager 2' });
    await waitFor(() => expect(detailGets('OPS-1')).toBe(2));
    await act(async () => {});
    expect(count('GET', '/api/projects/OPS')).toBe(before);
    await emit('cycle.created', { ...opsCycle, id: 'c10', name: 'Sprint OPS 2' });
    await waitFor(() => expect(count('GET', '/api/projects/OPS')).toBe(before + 1));
  });
});
