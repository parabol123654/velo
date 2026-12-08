// @vitest-environment jsdom
// QA: refused writes are shown, never dropped, and a submit on its way is not
// sent twice. Races between issues, re-announced errors, the Ctrl+Enter
// paths, the locks being released after a failure, and the create dialogs.
import { act } from 'react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { App } from './App';
import type { Issue } from './api';

const me = { id: 'u1', email: 'me@velo.dev', name: 'Me', role: 'admin', created_at: '' };
const project = { id: 'p1', key: 'DEV', name: 'Dev', description: '', issue_seq: 3, issue_count: 3, open_issue_count: 3, created_at: '' };
const ops = { id: 'p2', key: 'OPS', name: 'Ops', description: '', issue_seq: 0, issue_count: 0, open_issue_count: 0, created_at: '' };
const todo = { id: 's1', project_id: 'p1', name: 'Todo', category: 'unstarted', color: '#888', position: 1 };
const done = { id: 's2', project_id: 'p1', name: 'Done', category: 'completed', color: '#0a0', position: 2 };
const bug = { id: 'l1', project_id: 'p1', name: 'bug', color: '#000' };

const issue = (n: number, title: string, position: number, extra: Partial<Issue> = {}): Issue =>
  ({
    id: `i${n}`, project_id: 'p1', project_key: 'DEV', number: n, identifier: `DEV-${n}`, title, description: '',
    state_id: 's1', state_name: 'Todo', state_category: 'unstarted', state_color: '#888', priority: 0,
    creator_id: 'u1', creator_name: 'Me', position, labels: [], sub_issue_count: 0, sub_issue_done_count: 0,
    comment_count: 0, blocked_by_count: 0, created_at: '', updated_at: '', ...extra,
  }) as Issue;

const comment = { id: 'c1', issue_id: 'i2', author_id: 'u1', author_name: 'Me', body: 'first words', created_at: '2026-01-01T00:00:00Z', updated_at: '2026-01-01T00:00:00Z' };

let issues: Issue[];
let calls: { method: string; url: string; body?: unknown }[];

const json = (status: number, body: unknown) =>
  new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });

async function fakeFetch(input: RequestInfo | URL, init?: RequestInit): Promise<Response> {
  const url = new URL(String(input), 'http://velo.test');
  const method = init?.method ?? 'GET';
  const body = init?.body ? JSON.parse(String(init.body)) : undefined;
  calls.push({ method, url: url.pathname + url.search, body });
  const path = url.pathname;
  if (path === '/api/auth/status') return json(200, { has_users: true, user: me });
  if (path === '/api/projects' && method === 'GET') return json(200, [project, ops]);
  if (path === '/api/users') return json(200, [me]);
  if (path === '/api/filters' && method === 'GET') return json(200, []);
  if (path === '/api/projects/DEV') return json(200, { project, states: [todo, done], labels: [bug], cycles: [] });
  if (path === '/api/projects/OPS') return json(200, { project: ops, states: [], labels: [], cycles: [] });
  if (path === '/api/search') return json(200, []);
  if (path === '/api/notifications') return json(200, { notifications: [], unread_count: 0 });
  if (path === '/api/issues' && method === 'GET') return json(200, url.searchParams.get('project') === 'OPS' ? [] : issues);
  if (path === '/api/issues' && method === 'POST') return json(201, issue(9, (body as { title: string }).title, 9000));
  const m = path.match(/^\/api\/issues\/(DEV-\d+)$/);
  if (m && method === 'PATCH') {
    const cur = issues.find((i) => i.identifier === m[1])!;
    return json(200, { ...cur, ...(body as object) });
  }
  if (m && method === 'DELETE') return json(200, { ok: true });
  if (m && url.searchParams.get('detail')) {
    const cur = issues.find((i) => i.identifier === m[1])!;
    return json(200, { issue: cur, comments: cur.identifier === 'DEV-2' ? [comment] : [], activities: [] });
  }
  if (/\/comments$/.test(path) && method === 'POST') return json(201, { ...comment, id: 'c2', body: (body as { body: string }).body });
  if (/^\/api\/comments\//.test(path) && method === 'PATCH') return json(200, { ...comment, body: (body as { body: string }).body });
  if (/^\/api\/comments\//.test(path) && method === 'DELETE') return json(200, { ok: true });
  return json(404, { error: `fake API: no ${method} ${path}` });
}

class FakeEventSource {
  onmessage: ((e: MessageEvent) => void) | null = null;
  onerror: (() => void) | null = null;
  addEventListener() {}
  close() {}
}

beforeEach(() => {
  issues = [issue(1, 'Alpha', 1000), issue(2, 'Bravo', 2000), issue(3, 'Charlie', 3000)];
  calls = [];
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

const card = (title: string) => screen.getAllByText(title).map((el) => el.closest('[draggable]')).find(Boolean) as HTMLElement;

type Fetch = typeof fakeFetch;
function override(fn: (orig: Fetch, url: string, init?: RequestInit) => Promise<Response> | null) {
  const orig = (globalThis.fetch as unknown as { getMockImplementation: () => Fetch }).getMockImplementation();
  (globalThis.fetch as unknown as { mockImplementation: (f: Fetch) => void }).mockImplementation(
    (i, init) => fn(orig, String(i), init) ?? orig(i, init)
  );
}
const refuse = (method: string, path: RegExp, error: string, status = 400) =>
  override((_o, u, init) => ((init?.method ?? 'GET') === method && path.test(u) ? Promise.resolve(json(status, { error })) : null));

// Holds matching requests; each can then be refused or let through.
function gate(method: string, path: RegExp) {
  const held: { refuse: (e: string) => void; pass: () => void }[] = [];
  let count = 0;
  override((orig, u, init) => {
    if ((init?.method ?? 'GET') !== method || !path.test(u)) return null;
    count++;
    return new Promise<Response>((r) =>
      held.push({ refuse: (e) => r(json(400, { error: e })), pass: () => void orig(u, init).then(r) })
    );
  });
  return {
    count: () => count,
    refuse: (e: string) => held.splice(0).forEach((h) => h.refuse(e)),
    pass: () => held.splice(0).forEach((h) => h.pass()),
  };
}

async function openDrawer(title: string, ident: string) {
  await userEvent.click(card(title));
  return screen.findByRole('dialog', { name: new RegExp(ident) });
}
async function closeDrawer(drawer: HTMLElement) {
  act(() => drawer.focus());
  await userEvent.keyboard('{Escape}');
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
}
const flush = () => act(() => new Promise((r) => setTimeout(r, 20)));
const ctrlEnter = (el: Element) => fireEvent.keyDown(el, { key: 'Enter', ctrlKey: true });
const count = (method: string, path: RegExp) => calls.filter((c) => c.method === method && path.test(c.url)).length;

// Records the text of every alert added to the page, even one that is gone
// by the time the test looks.
function watchAlerts() {
  const seen: string[] = [];
  const obs = new MutationObserver((records) =>
    records.forEach((r) =>
      r.addedNodes.forEach((n) => {
        if (!(n instanceof Element)) return;
        [n, ...n.querySelectorAll('[role="alert"]')]
          .filter((a) => a.getAttribute('role') === 'alert')
          .forEach((a) => seen.push(a.textContent ?? ''));
      })
    )
  );
  obs.observe(document.body, { childList: true, subtree: true });
  return { seen, stop: () => obs.disconnect() };
}

describe('races between issues', () => {
  it('a refused status for DEV-2 arriving after DEV-3 opened is not shown on DEV-3', async () => {
    await renderBoard();
    const g = gate('PATCH', /\/api\/issues\/DEV-2$/);
    let drawer = await openDrawer('Bravo', 'DEV-2');
    fireEvent.change(within(drawer).getByRole('combobox', { name: 'Status' }), { target: { value: 's2' } });
    await waitFor(() => expect(g.count()).toBe(1));
    await closeDrawer(drawer);
    drawer = await openDrawer('Charlie', 'DEV-3');
    await act(async () => g.refuse('forbidden: read-only token'));
    await flush();
    expect(within(drawer).queryByRole('alert')).toBeNull();
  });

  it('a refused title save for DEV-2 arriving after DEV-3 opened is not shown on DEV-3, and the lock is released', async () => {
    await renderBoard();
    const g = gate('PATCH', /\/api\/issues\/DEV-2$/);
    let drawer = await openDrawer('Bravo', 'DEV-2');
    await userEvent.click(within(drawer).getByRole('button', { name: 'Edit title: Bravo' }));
    await userEvent.type(within(drawer).getByDisplayValue('Bravo'), ' 2{Enter}');
    await waitFor(() => expect(g.count()).toBe(1));
    await closeDrawer(drawer);
    drawer = await openDrawer('Charlie', 'DEV-3');
    await act(async () => g.refuse('validation error: title is required'));
    await flush();
    expect(within(drawer).queryByRole('alert')).toBeNull();
    expect((within(drawer).getByRole('button', { name: 'Delete issue' }) as HTMLButtonElement).disabled).toBe(false);
  });

  it('a refused delete of DEV-2 arriving after DEV-3 opened leaves DEV-3 open with no alert', async () => {
    await renderBoard();
    vi.spyOn(window, 'confirm').mockReturnValue(true);
    const g = gate('DELETE', /\/api\/issues\/DEV-2$/);
    let drawer = await openDrawer('Bravo', 'DEV-2');
    await userEvent.click(within(drawer).getByRole('button', { name: 'Delete issue' }));
    await waitFor(() => expect(g.count()).toBe(1));
    await closeDrawer(drawer);
    drawer = await openDrawer('Charlie', 'DEV-3');
    await act(async () => g.refuse('forbidden: only admins delete'));
    await flush();
    expect(screen.getByRole('dialog', { name: /DEV-3/ })).toBeTruthy();
    expect(within(drawer).queryByRole('alert')).toBeNull();
  });

  it('a delete of DEV-2 that goes through after DEV-3 opened does not close DEV-3', async () => {
    await renderBoard();
    vi.spyOn(window, 'confirm').mockReturnValue(true);
    const g = gate('DELETE', /\/api\/issues\/DEV-2$/);
    const drawer = await openDrawer('Bravo', 'DEV-2');
    await userEvent.click(within(drawer).getByRole('button', { name: 'Delete issue' }));
    await waitFor(() => expect(g.count()).toBe(1));
    await closeDrawer(drawer);
    await openDrawer('Charlie', 'DEV-3');
    await act(async () => g.pass());
    await flush();
    expect(screen.queryByRole('dialog', { name: /DEV-3/ })).not.toBeNull();
  });
});

describe('the drawer', () => {
  it('the same status refusal twice is announced twice (the alert node is replaced)', async () => {
    await renderBoard();
    refuse('PATCH', /\/api\/issues\/DEV-2$/, 'forbidden: read-only token', 403);
    const drawer = await openDrawer('Bravo', 'DEV-2');
    const status = within(drawer).getByRole('combobox', { name: 'Status' });
    fireEvent.change(status, { target: { value: 's2' } });
    const first = await within(drawer).findByRole('alert');
    const w = watchAlerts();
    fireEvent.change(within(drawer).getByRole('combobox', { name: 'Priority' }), { target: { value: '2' } });
    await waitFor(() => expect(w.seen.length).toBeGreaterThan(0));
    w.stop();
    expect(within(drawer).getByRole('alert')).not.toBe(first);
    expect(within(drawer).getAllByRole('alert')).toHaveLength(1);
  });

  it('the same comment refusal twice is announced twice', async () => {
    await renderBoard();
    refuse('POST', /\/api\/issues\/DEV-2\/comments$/, 'validation error: comment too long');
    const drawer = await openDrawer('Bravo', 'DEV-2');
    await userEvent.type(within(drawer).getByPlaceholderText(/Leave a comment/), 'hello');
    await userEvent.click(within(drawer).getByRole('button', { name: 'Post comment' }));
    const first = await within(drawer).findByRole('alert');
    await userEvent.click(within(drawer).getByRole('button', { name: 'Post comment' }));
    await waitFor(() => expect(within(drawer).getByRole('alert')).not.toBe(first));
    expect(within(drawer).getByRole('alert').textContent).toMatch(/comment too long/);
  });

  it('Ctrl+Enter in the description is sent once, and a refusal keeps the editor and the draft', async () => {
    await renderBoard();
    const g = gate('PATCH', /\/api\/issues\/DEV-2$/);
    const drawer = await openDrawer('Bravo', 'DEV-2');
    await userEvent.click(within(drawer).getByRole('button', { name: 'Edit Markdown' }));
    const ta = drawer.querySelector('textarea')!;
    await userEvent.type(ta, 'draft');
    ctrlEnter(ta);
    ctrlEnter(ta);
    await userEvent.click(within(drawer).getByRole('button', { name: 'Save description' }));
    await waitFor(() => expect(g.count()).toBe(1));
    expect((within(drawer).getByRole('button', { name: 'Save description' }) as HTMLButtonElement).disabled).toBe(true);
    await act(async () => g.refuse('validation error: description too long'));
    expect((await within(drawer).findByRole('alert')).textContent).toMatch(/description too long/);
    expect(within(drawer).getByDisplayValue('draft')).toBeTruthy();
    expect(g.count()).toBe(1);
    // The lock is released: a second try goes out.
    const save = within(drawer).getByRole('button', { name: 'Save description' }) as HTMLButtonElement;
    expect(save.disabled).toBe(false);
    ctrlEnter(drawer.querySelector('textarea')!);
    await waitFor(() => expect(g.count()).toBe(2));
    await act(async () => g.pass());
    await waitFor(() => expect(within(drawer).queryByRole('button', { name: 'Save description' })).toBeNull());
    expect(within(drawer).queryByRole('alert')).toBeNull();
  });

  it('Ctrl+Enter in a new comment is sent once; a refusal keeps the text and Post comment is enabled again', async () => {
    await renderBoard();
    const g = gate('POST', /\/api\/issues\/DEV-2\/comments$/);
    const drawer = await openDrawer('Bravo', 'DEV-2');
    const box = within(drawer).getByPlaceholderText(/Leave a comment/);
    await userEvent.type(box, 'hello');
    ctrlEnter(box);
    ctrlEnter(box);
    await userEvent.click(within(drawer).getByRole('button', { name: 'Post comment' }));
    await waitFor(() => expect(g.count()).toBe(1));
    await act(async () => g.refuse('forbidden: read-only token'));
    expect((await within(drawer).findByRole('alert')).textContent).toMatch(/read-only token/);
    expect(within(drawer).getByDisplayValue('hello')).toBeTruthy();
    expect((within(drawer).getByRole('button', { name: 'Post comment' }) as HTMLButtonElement).disabled).toBe(false);
    expect(g.count()).toBe(1);
  });

  it('a refused comment edit (Ctrl+Enter) keeps the editor and the draft; Save is sent once', async () => {
    await renderBoard();
    const g = gate('PATCH', /\/api\/comments\/c1$/);
    const drawer = await openDrawer('Bravo', 'DEV-2');
    await userEvent.click(await within(drawer).findByRole('button', { name: 'Edit comment' }));
    const ta = within(drawer).getByDisplayValue('first words');
    await userEvent.type(ta, ' more');
    ctrlEnter(ta);
    ctrlEnter(ta);
    await userEvent.click(within(drawer).getByRole('button', { name: 'Save' }));
    await waitFor(() => expect(g.count()).toBe(1));
    expect((within(drawer).getByRole('button', { name: 'Save' }) as HTMLButtonElement).disabled).toBe(true);
    await act(async () => g.refuse('forbidden: not your comment'));
    expect((await within(drawer).findByRole('alert')).textContent).toMatch(/not your comment/);
    expect(within(drawer).getByDisplayValue('first words more')).toBeTruthy();
    expect((within(drawer).getByRole('button', { name: 'Save' }) as HTMLButtonElement).disabled).toBe(false);
    expect(g.count()).toBe(1);
  });

  it('a refused comment delete shows why and keeps the comment', async () => {
    await renderBoard();
    vi.spyOn(window, 'confirm').mockReturnValue(true);
    refuse('DELETE', /\/api\/comments\/c1$/, 'forbidden: read-only token', 403);
    const drawer = await openDrawer('Bravo', 'DEV-2');
    await userEvent.click(await within(drawer).findByRole('button', { name: 'Delete comment' }));
    expect((await within(drawer).findByRole('alert')).textContent).toMatch(/read-only token/);
    expect(within(drawer).getByText('first words')).toBeTruthy();
  });

  it('a refused label toggle shows why and the label stays off', async () => {
    await renderBoard();
    refuse('PATCH', /\/api\/issues\/DEV-2$/, 'forbidden: read-only token', 403);
    const drawer = await openDrawer('Bravo', 'DEV-2');
    const label = within(drawer).getByRole('button', { name: 'bug' });
    await userEvent.click(label);
    expect((await within(drawer).findByRole('alert')).textContent).toMatch(/read-only token/);
    expect(within(drawer).getByRole('button', { name: 'bug' }).getAttribute('aria-pressed')).toBe('false');
  });

  it('Enter twice on the title is sent once, and a refused title can be fixed and saved', async () => {
    await renderBoard();
    const g = gate('PATCH', /\/api\/issues\/DEV-2$/);
    const drawer = await openDrawer('Bravo', 'DEV-2');
    await userEvent.click(within(drawer).getByRole('button', { name: 'Edit title: Bravo' }));
    const input = within(drawer).getByDisplayValue('Bravo');
    await userEvent.clear(input);
    fireEvent.keyDown(input, { key: 'Enter' });
    fireEvent.keyDown(input, { key: 'Enter' });
    await waitFor(() => expect(g.count()).toBe(1));
    expect((within(drawer).getByRole('button', { name: 'Save title' }) as HTMLButtonElement).disabled).toBe(true);
    await act(async () => g.refuse('validation error: title is required'));
    expect((await within(drawer).findByRole('alert')).textContent).toMatch(/title is required/);
    await userEvent.type(within(drawer).getByRole('textbox', { name: /title/i }), 'Bravo 2');
    await userEvent.click(within(drawer).getByRole('button', { name: 'Save title' }));
    await waitFor(() => expect(g.count()).toBe(2));
    await act(async () => g.pass());
    await waitFor(() => expect(within(drawer).queryByRole('button', { name: 'Save title' })).toBeNull());
    expect(within(drawer).queryByRole('alert')).toBeNull();
  });

  it('a slow submit disables Delete issue too, and a second Delete is not sent', async () => {
    await renderBoard();
    const confirm = vi.spyOn(window, 'confirm').mockReturnValue(true);
    const g = gate('DELETE', /\/api\/issues\/DEV-2$/);
    const drawer = await openDrawer('Bravo', 'DEV-2');
    const del = within(drawer).getByRole('button', { name: 'Delete issue' });
    fireEvent.click(del);
    fireEvent.click(del);
    await waitFor(() => expect(g.count()).toBe(1));
    expect((del as HTMLButtonElement).disabled).toBe(true);
    await act(async () => g.pass());
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
    expect(g.count()).toBe(1);
    expect(confirm.mock.calls.length).toBeLessThanOrEqual(2);
  });

  it('a cancelled delete confirm sends nothing and shows nothing', async () => {
    await renderBoard();
    vi.spyOn(window, 'confirm').mockReturnValue(false);
    const drawer = await openDrawer('Bravo', 'DEV-2');
    await userEvent.click(within(drawer).getByRole('button', { name: 'Delete issue' }));
    await flush();
    expect(count('DELETE', /\/api\/issues\//)).toBe(0);
    expect(within(drawer).queryByRole('alert')).toBeNull();
    expect((within(drawer).getByRole('button', { name: 'Delete issue' }) as HTMLButtonElement).disabled).toBe(false);
    expect(screen.getByRole('dialog', { name: /DEV-2/ })).toBeTruthy();
  });

  it('a change that goes through clears an earlier refusal', async () => {
    await renderBoard();
    let deny = true;
    override((_o, u, init) =>
      deny && init?.method === 'PATCH' && /\/api\/issues\/DEV-2$/.test(u) ? Promise.resolve(json(403, { error: 'forbidden: nope' })) : null
    );
    const drawer = await openDrawer('Bravo', 'DEV-2');
    fireEvent.change(within(drawer).getByRole('combobox', { name: 'Status' }), { target: { value: 's2' } });
    await within(drawer).findByRole('alert');
    deny = false;
    fireEvent.change(within(drawer).getByRole('combobox', { name: 'Priority' }), { target: { value: '2' } });
    await waitFor(() => expect(within(drawer).queryByRole('alert')).toBeNull());
  });
});

describe('New issue and New project', () => {
  const openNewIssue = () => {
    fireEvent.keyDown(window, { key: 'c' });
    return screen.getByRole('dialog', { name: 'New issue' });
  };

  it('a refusal is gone after Cancel and reopen, and never shows again on reopen', async () => {
    await renderBoard();
    refuse('POST', /\/api\/issues$/, 'validation error: title too long');
    let dialog = openNewIssue();
    await userEvent.type(within(dialog).getByPlaceholderText('Issue title...'), 'Delta');
    await userEvent.click(within(dialog).getByRole('button', { name: 'Create issue' }));
    await within(dialog).findByRole('alert');
    await userEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }));
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
    const w = watchAlerts();
    dialog = openNewIssue();
    await flush();
    w.stop();
    expect(within(dialog).queryByRole('alert')).toBeNull();
    expect(w.seen).toEqual([]);
  });

  it('a refused issue, fixed, is then created once and the dialog closes', async () => {
    await renderBoard();
    let deny = true;
    let sent = 0;
    override((_o, u, init) => {
      if (init?.method !== 'POST' || !/\/api\/issues$/.test(u)) return null;
      sent++;
      return deny ? Promise.resolve(json(400, { error: 'validation error: due date' })) : null;
    });
    const dialog = openNewIssue();
    await userEvent.type(within(dialog).getByPlaceholderText('Issue title...'), 'Delta');
    await userEvent.click(within(dialog).getByRole('button', { name: 'Create issue' }));
    await within(dialog).findByRole('alert');
    expect((within(dialog).getByRole('button', { name: 'Create issue' }) as HTMLButtonElement).disabled).toBe(false);
    deny = false;
    await userEvent.click(within(dialog).getByRole('button', { name: 'Create issue' }));
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
    expect(sent).toBe(2);
  });

  it('Ctrl+Enter in the description twice sends Create issue once', async () => {
    await renderBoard();
    const g = gate('POST', /\/api\/issues$/);
    const dialog = openNewIssue();
    await userEvent.type(within(dialog).getByPlaceholderText('Issue title...'), 'Delta');
    const ta = dialog.querySelector('textarea')!;
    ctrlEnter(ta);
    ctrlEnter(ta);
    await waitFor(() => expect(g.count()).toBe(1));
    await flush();
    expect(g.count()).toBe(1);
    await act(async () => g.refuse('validation error: nope'));
    expect((await within(dialog).findByRole('alert')).textContent).toMatch(/nope/);
    expect(within(dialog).getByDisplayValue('Delta')).toBeTruthy();
  });

  it('a refusal arriving after Escape closed the dialog is not shown when it is opened again', async () => {
    await renderBoard();
    const g = gate('POST', /\/api\/issues$/);
    let dialog = openNewIssue();
    await userEvent.type(within(dialog).getByPlaceholderText('Issue title...'), 'Delta');
    await userEvent.click(within(dialog).getByRole('button', { name: 'Create issue' }));
    await waitFor(() => expect(g.count()).toBe(1));
    await userEvent.keyboard('{Escape}');
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
    await act(async () => g.refuse('validation error: title too long'));
    await flush();
    const w = watchAlerts();
    dialog = openNewIssue();
    await flush();
    w.stop();
    expect(within(dialog).queryByRole('alert')).toBeNull();
    expect(w.seen).toEqual([]);
  });

  it('a project refusal is not shown in the New issue dialog', async () => {
    await renderBoard();
    refuse('POST', /\/api\/projects$/, 'conflict: key QA is taken', 409);
    await userEvent.click(screen.getAllByRole('button', { name: 'New project' })[0]);
    const dialog = screen.getByRole('dialog', { name: 'New project' });
    await userEvent.type(within(dialog).getByLabelText(/Key prefix/), 'QA');
    await userEvent.type(within(dialog).getByLabelText(/Project name/), 'Quality');
    await userEvent.click(within(dialog).getByRole('button', { name: 'Create project' }));
    await within(dialog).findByRole('alert');
    expect(within(dialog).getByDisplayValue('QA')).toBeTruthy();
    expect((within(dialog).getByRole('button', { name: 'Create project' }) as HTMLButtonElement).disabled).toBe(false);
    await userEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }));
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
    const issueDialog = openNewIssue();
    expect(within(issueDialog).queryByRole('alert')).toBeNull();
  });
});
