// @vitest-environment jsdom
// Writes that the server refuses are shown, and a write already on its way
// cannot be sent again (Known gap 26, first part): New issue, New project and
// the drawer's title, fields, comments, links, watch and delete.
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

const issue = (n: number, title: string, position: number, extra: Partial<Issue> = {}): Issue => ({
  id: `i${n}`, project_id: 'p1', project_key: 'DEV', number: n, identifier: `DEV-${n}`, title, description: '',
  state_id: 's1', state_name: 'Todo', state_category: 'unstarted', state_color: '#888', priority: 0,
  creator_id: 'u1', creator_name: 'Me', position, labels: [], sub_issue_count: 0, sub_issue_done_count: 0,
  comment_count: 0, blocked_by_count: 0, created_at: '', updated_at: '', ...extra,
} as Issue);

let issues: Issue[];
let calls: { method: string; url: string; body?: unknown }[];

const json = (status: number, body: unknown) =>
  new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });

// The fake server: just enough of the API for the app to boot and act.
async function fakeFetch(input: RequestInfo | URL, init?: RequestInit): Promise<Response> {
  const url = new URL(String(input), 'http://velo.test');
  const method = init?.method ?? 'GET';
  const body = init?.body ? JSON.parse(String(init.body)) : undefined;
  calls.push({ method, url: url.pathname + url.search, body });
  const path = url.pathname;
  if (path === '/api/auth/status') return json(200, { has_users: true, user: me });
  if (path === '/api/projects') return json(200, [project, ops]);
  if (path === '/api/users') return json(200, [me]);
  if (path === '/api/filters' && method === 'GET') return json(200, []);
  if (path === '/api/filters' && method === 'POST') return json(201, { id: 'f1', ...body, position: 1000, created_at: '' });
  if (path === '/api/projects/DEV') return json(200, { project, states: [todo, done], labels: [], cycles: [] });
  if (path === '/api/projects/OPS') return json(200, { project: ops, states: [], labels: [], cycles: [] });
  if (path === '/api/search') return json(200, []);
  if (['/api/tokens', '/api/invites', '/api/webhooks'].includes(path) && method === 'GET') return json(200, []); // Settings
  if (path === '/api/notifications') return json(200, { notifications: [], unread_count: 0 });
  if (path === '/api/issues' && method === 'GET') {
    const q = url.searchParams.get('q');
    if (url.searchParams.get('project') === 'OPS') return json(200, []);
    if (!q) return json(200, issues);
    if (q.startsWith('bad:')) return json(400, { error: 'validation error: unknown filter "bad:"' });
    if (q === 'assignee:me') return json(200, issues.filter((i) => i.assignee_id === 'u1'));
    return json(200, []);
  }
  const m = path.match(/^\/api\/issues\/(DEV-\d+)$/);
  if (m && method === 'PATCH') {
    const cur = issues.find((i) => i.identifier === m[1])!;
    return json(200, { ...cur, ...(body as object) });
  }
  const cm = path.match(/^\/api\/issues\/(DEV-\d+)\/checklist$/);
  if (cm && method === 'POST') {
    const cur = issues.find((i) => i.identifier === cm[1])!;
    if (!cur.description.includes((body as { expect?: string }).expect ?? ''))
      return json(400, { error: 'validation error: no checklist item matches' });
    return json(200, cur);
  }
  if (m && url.searchParams.get('detail')) {
    const cur = issues.find((i) => i.identifier === m[1])!;
    return json(200, { issue: cur, comments: [], activities: [] });
  }
  return json(404, { error: `fake API: no ${method} ${path}` });
}

class FakeEventSource {
  onmessage: ((e: MessageEvent) => void) | null = null;
  onerror: (() => void) | null = null;
  addEventListener() {}
  close() {}
}

beforeEach(() => {
  issues = [
    issue(1, 'Alpha', 1000, { assignee_id: 'u1', assignee_name: 'Me' }),
    issue(2, 'Bravo', 2000),
    issue(3, 'Charlie', 3000),
  ];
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
  // The card is on screen once React has rendered; flush the effects too, so
  // the shortcut listener sees this render's project and cards.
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
// Makes matching requests fail with `error`.
const refuse = (method: string, path: RegExp, error: string, status = 400) =>
  override((_o, u, init) => ((init?.method ?? 'GET') === method && path.test(u) ? Promise.resolve(json(status, { error })) : null));
// Holds matching requests until release(); counts them.
function hold(method: string, path: RegExp) {
  const held: (() => void)[] = [];
  let count = 0;
  override((_orig, u, init) => {
    if ((init?.method ?? 'GET') !== method || !path.test(u)) return null;
    count++;
    return new Promise<Response>((r) => held.push(() => r(json(201, { id: 'x', ...JSON.parse(String(init?.body ?? '{}')) }))));
  });
  return { count: () => count, release: () => held.splice(0).forEach((f) => f()) };
}

async function openDrawer(title: string, ident: string) {
  await userEvent.click(card(title));
  return screen.findByRole('dialog', { name: new RegExp(ident) });
}

describe('New issue and New project', () => {
  it('a refused issue is shown in the dialog, which stays open with what was typed', async () => {
    await renderBoard();
    refuse('POST', /\/api\/issues$/, 'validation error: title too long');
    fireEvent.keyDown(window, { key: 'c' });
    const dialog = screen.getByRole('dialog', { name: 'New issue' });
    await userEvent.type(within(dialog).getByPlaceholderText('Issue title...'), 'Delta');
    await userEvent.click(within(dialog).getByRole('button', { name: 'Create issue' }));
    const alert = await within(dialog).findByRole('alert');
    expect(alert.textContent).toMatch(/title too long/);
    expect(within(dialog).getByDisplayValue('Delta')).toBeTruthy();
  });

  it('Create issue cannot be sent twice while it is on its way', async () => {
    await renderBoard();
    const h = hold('POST', /\/api\/issues$/);
    fireEvent.keyDown(window, { key: 'c' });
    const dialog = screen.getByRole('dialog', { name: 'New issue' });
    await userEvent.type(within(dialog).getByPlaceholderText('Issue title...'), 'Delta');
    const create = within(dialog).getByRole('button', { name: /Create issue|Creating/ });
    fireEvent.click(create);
    fireEvent.click(create);
    fireEvent.submit(create.closest('form')!);
    await waitFor(() => expect(h.count()).toBe(1));
    expect((create as HTMLButtonElement).disabled).toBe(true);
    await act(async () => h.release());
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
    expect(h.count()).toBe(1);
  });

  it('Create project cannot be sent twice while it is on its way', async () => {
    await renderBoard();
    const h = hold('POST', /\/api\/projects$/);
    await userEvent.click(screen.getByRole('button', { name: 'New project' }));
    const dialog = screen.getByRole('dialog', { name: 'New project' });
    await userEvent.type(within(dialog).getByLabelText(/Key prefix/), 'QA');
    await userEvent.type(within(dialog).getByLabelText(/Project name/), 'Quality');
    const create = within(dialog).getByRole('button', { name: /Create project|Creating/ });
    fireEvent.click(create);
    fireEvent.click(create);
    fireEvent.submit(create.closest('form')!);
    await waitFor(() => expect(h.count()).toBe(1));
    expect((create as HTMLButtonElement).disabled).toBe(true);
    await new Promise((r) => setTimeout(r, 30));
    expect(h.count()).toBe(1);
    await act(async () => h.release());
  });

  it('a project that was created is not reported as refused when the reload after it fails', async () => {
    await renderBoard();
    let reloadFailed = false;
    override((_o, u, init) =>
      (init?.method ?? 'GET') === 'POST' && /\/api\/projects$/.test(u)
        ? Promise.resolve(json(201, { ...ops, id: 'p3', key: 'QA', name: 'Quality' }))
        : /\/api\/projects\/QA$/.test(u)
          ? new Promise<Response>((r) => setTimeout(() => ((reloadFailed = true), r(json(500, { error: 'reload failed' }))), 30))
          : null
    );
    // Any alert that appears, even for one render, is announced: look at the
    // nodes added and removed, since a quick one is gone by the time we look.
    const seen: string[] = [];
    const watch = new MutationObserver((records) =>
      records.forEach((r) =>
        [...r.addedNodes, ...r.removedNodes].forEach((n) => {
          if (!(n instanceof Element)) return;
          [n, ...n.querySelectorAll('[role="alert"]')]
            .filter((a) => a.getAttribute('role') === 'alert')
            .forEach((a) => seen.push(a.textContent ?? ''));
        })
      )
    );
    watch.observe(document.body, { childList: true, subtree: true });
    await userEvent.click(screen.getByRole('button', { name: 'New project' }));
    let dialog = screen.getByRole('dialog', { name: 'New project' });
    await userEvent.type(within(dialog).getByLabelText(/Key prefix/), 'QA');
    await userEvent.type(within(dialog).getByLabelText(/Project name/), 'Quality');
    await userEvent.click(within(dialog).getByRole('button', { name: 'Create project' }));
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
    await waitFor(() => expect(reloadFailed).toBe(true));
    await act(() => new Promise((r) => setTimeout(r, 20)));
    await userEvent.click(screen.getAllByRole('button', { name: 'New project' })[0]);
    dialog = screen.getByRole('dialog', { name: 'New project' });
    watch.disconnect();
    expect(within(dialog).queryByRole('alert')).toBeNull();
    expect(seen.filter((t) => /reload failed/.test(t))).toEqual([]);
  });

  it('a refused project shows why and keeps the dialog open', async () => {
    await renderBoard();
    refuse('POST', /\/api\/projects$/, 'conflict: key QA is taken', 409);
    await userEvent.click(screen.getByRole('button', { name: 'New project' }));
    const dialog = screen.getByRole('dialog', { name: 'New project' });
    await userEvent.type(within(dialog).getByLabelText(/Key prefix/), 'QA');
    await userEvent.type(within(dialog).getByLabelText(/Project name/), 'Quality');
    await userEvent.click(within(dialog).getByRole('button', { name: 'Create project' }));
    expect((await within(dialog).findByRole('alert')).textContent).toMatch(/key QA is taken/);
  });
});

describe('the drawer', () => {
  it('a refused title shows why and keeps the editor open', async () => {
    await renderBoard();
    refuse('PATCH', /\/api\/issues\/DEV-2$/, 'validation error: title is required');
    const drawer = await openDrawer('Bravo', 'DEV-2');
    await userEvent.click(within(drawer).getByRole('button', { name: 'Edit title: Bravo' }));
    const input = within(drawer).getByDisplayValue('Bravo');
    await userEvent.type(input, ' 2{Enter}');
    expect((await within(drawer).findByRole('alert')).textContent).toMatch(/title is required/);
    expect(within(drawer).getByDisplayValue('Bravo 2')).toBeTruthy();
  });

  it('a refused field change (status) shows why', async () => {
    await renderBoard();
    refuse('PATCH', /\/api\/issues\/DEV-2$/, 'forbidden: read-only token', 403);
    const drawer = await openDrawer('Bravo', 'DEV-2');
    const selects = within(drawer).getAllByRole('combobox');
    const status = selects.find((s) => within(s).queryByRole('option', { name: 'Done' }))!;
    await userEvent.selectOptions(status, 'Done');
    expect((await within(drawer).findByRole('alert')).textContent).toMatch(/read-only token/);
  });

  it('a refused comment shows why, keeps the text, and Post comment is sent once', async () => {
    await renderBoard();
    const h = hold('POST', /\/api\/issues\/DEV-2\/comments$/);
    const drawer = await openDrawer('Bravo', 'DEV-2');
    await userEvent.type(within(drawer).getByPlaceholderText(/Leave a comment/), 'hello');
    const post = within(drawer).getByRole('button', { name: /Post comment|Posting/ });
    fireEvent.click(post);
    fireEvent.click(post);
    await waitFor(() => expect(h.count()).toBe(1));
    expect((post as HTMLButtonElement).disabled).toBe(true);
    await act(async () => h.release());
    expect(h.count()).toBe(1);
    refuse('POST', /\/api\/issues\/DEV-2\/comments$/, 'validation error: comment too long');
    await userEvent.type(within(drawer).getByPlaceholderText(/Leave a comment/), 'again');
    await userEvent.click(within(drawer).getByRole('button', { name: 'Post comment' }));
    expect((await within(drawer).findByRole('alert')).textContent).toMatch(/comment too long/);
    expect(within(drawer).getByDisplayValue(/again/)).toBeTruthy();
  });

  it('a refused unlink shows why', async () => {
    issues[1] = { ...issues[1], links: [{ kind: 'blocks', issue: { ...issues[2] } }] } as Issue;
    await renderBoard();
    refuse('DELETE', /\/links\//, 'forbidden: read-only token', 403);
    const drawer = await openDrawer('Bravo', 'DEV-2');
    await userEvent.click(await within(drawer).findByRole('button', { name: 'Remove link' }));
    expect((await within(drawer).findByRole('alert')).textContent).toMatch(/read-only token/);
  });

  it('a refused delete shows why and the drawer stays open', async () => {
    await renderBoard();
    vi.spyOn(window, 'confirm').mockReturnValue(true);
    refuse('DELETE', /\/api\/issues\/DEV-2$/, 'forbidden: only admins delete', 403);
    const drawer = await openDrawer('Bravo', 'DEV-2');
    await userEvent.click(within(drawer).getByRole('button', { name: /Delete/ }));
    expect((await within(drawer).findByRole('alert')).textContent).toMatch(/only admins delete/);
    expect(screen.getByRole('dialog', { name: /DEV-2/ })).toBeTruthy();
  });

  it('a refused watch shows why in the drawer, not in a browser alert', async () => {
    await renderBoard();
    const browserAlert = vi.spyOn(window, 'alert').mockImplementation(() => {});
    refuse('PUT', /\/watch/, 'forbidden: read-only token', 403);
    refuse('DELETE', /\/watch/, 'forbidden: read-only token', 403);
    const drawer = await openDrawer('Bravo', 'DEV-2');
    await userEvent.click(within(drawer).getByRole('button', { name: /^(Watch|Unwatch)$/ }));
    expect((await within(drawer).findByRole('alert')).textContent).toMatch(/read-only token/);
    expect(browserAlert).not.toHaveBeenCalled();
  });

  it('a drawer error is not carried over to the next issue', async () => {
    await renderBoard();
    refuse('PATCH', /\/api\/issues\/DEV-2$/, 'forbidden: read-only token', 403);
    let drawer = await openDrawer('Bravo', 'DEV-2');
    const status = within(drawer).getAllByRole('combobox').find((s) => within(s).queryByRole('option', { name: 'Done' }))!;
    await userEvent.selectOptions(status, 'Done');
    await within(drawer).findByRole('alert');
    act(() => drawer.focus());
    await userEvent.keyboard('{Escape}');
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
    drawer = await openDrawer('Charlie', 'DEV-3');
    expect(within(drawer).queryByRole('alert')).toBeNull();
  });

  const statusSelect = (drawer: HTMLElement) => within(drawer).getByRole('combobox', { name: 'Status' });

  it('a refused description shows why and keeps the editor open with the draft', async () => {
    await renderBoard();
    refuse('PATCH', /\/api\/issues\/DEV-2$/, 'validation error: description too long');
    const drawer = await openDrawer('Bravo', 'DEV-2');
    await userEvent.click(within(drawer).getByRole('button', { name: 'Edit Markdown' }));
    await userEvent.type(drawer.querySelector('textarea')!, 'draft');
    await userEvent.click(within(drawer).getByRole('button', { name: 'Save description' }));
    expect((await within(drawer).findByRole('alert')).textContent).toMatch(/description too long/);
    expect(within(drawer).getByDisplayValue('draft')).toBeTruthy();
  });

  it('a refused due date shows why, and a later save that goes through clears it', async () => {
    await renderBoard();
    let refuseDue = true;
    override((_o, u, init) =>
      refuseDue && init?.method === 'PATCH' && /\/api\/issues\/DEV-2$/.test(u)
        ? Promise.resolve(json(400, { error: 'validation error: bad due date' }))
        : null
    );
    const drawer = await openDrawer('Bravo', 'DEV-2');
    const due = within(drawer).getByLabelText('Due date');
    fireEvent.change(due, { target: { value: '2027-01-02' } });
    fireEvent.keyDown(due, { key: 'Enter' });
    expect((await within(drawer).findByRole('alert')).textContent).toMatch(/bad due date/);
    refuseDue = false;
    fireEvent.change(due, { target: { value: '2027-01-03' } });
    fireEvent.keyDown(due, { key: 'Enter' });
    await waitFor(() => expect(within(drawer).queryByRole('alert')).toBeNull());
  });

  it('the same due date refused again is shown again (the alert is replaced)', async () => {
    await renderBoard();
    refuse('PATCH', /\/api\/issues\/DEV-2$/, 'validation error: bad due date');
    const drawer = await openDrawer('Bravo', 'DEV-2');
    const due = within(drawer).getByLabelText('Due date');
    fireEvent.change(due, { target: { value: '2027-01-02' } });
    fireEvent.keyDown(due, { key: 'Enter' });
    const first = await within(drawer).findByRole('alert');
    fireEvent.keyDown(due, { key: 'Enter' });
    await waitFor(() => expect(within(drawer).getByRole('alert')).not.toBe(first));
  });

  it('a refused sub-issue shows why, keeps the title, and Add is sent once', async () => {
    await renderBoard();
    const h = hold('POST', /\/api\/issues$/);
    const drawer = await openDrawer('Bravo', 'DEV-2');
    const input = within(drawer).getByPlaceholderText('Add a sub-issue...');
    await userEvent.type(input, 'child');
    const add = within(drawer).getByRole('button', { name: 'Add' });
    fireEvent.click(add);
    fireEvent.click(add);
    await waitFor(() => expect(h.count()).toBe(1));
    expect((add as HTMLButtonElement).disabled).toBe(true);
    await act(async () => h.release());
    expect(h.count()).toBe(1);
    refuse('POST', /\/api\/issues$/, 'validation error: title too long');
    await userEvent.type(input, 'again');
    await userEvent.click(add);
    expect((await within(drawer).findByRole('alert')).textContent).toMatch(/title too long/);
    expect(within(drawer).getByDisplayValue(/again/)).toBeTruthy();
  });

  it('quick field changes are each sent: the selects are not locked', async () => {
    await renderBoard();
    const held: (() => void)[] = [];
    override((_o, u, init) =>
      init?.method === 'PATCH' && /\/api\/issues\/DEV-2$/.test(u)
        ? new Promise<Response>((r) => held.push(() => r(json(200, { ...issues[1], ...JSON.parse(String(init.body)) }))))
        : null
    );
    const h = { count: () => held.length, release: () => held.splice(0).forEach((f) => f()) };
    const drawer = await openDrawer('Bravo', 'DEV-2');
    fireEvent.change(statusSelect(drawer), { target: { value: 's2' } });
    fireEvent.change(within(drawer).getByRole('combobox', { name: 'Priority' }), { target: { value: '1' } });
    await waitFor(() => expect(h.count()).toBe(2));
    await act(async () => h.release());
  });

  it('a comment that goes through after another issue was opened leaves the new draft alone', async () => {
    await renderBoard();
    const h = hold('POST', /\/api\/issues\/DEV-2\/comments$/);
    let drawer = await openDrawer('Bravo', 'DEV-2');
    await userEvent.type(within(drawer).getByPlaceholderText(/Leave a comment/), 'on two');
    fireEvent.click(within(drawer).getByRole('button', { name: 'Post comment' }));
    await waitFor(() => expect(h.count()).toBe(1));
    act(() => drawer.focus());
    await userEvent.keyboard('{Escape}');
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
    drawer = await openDrawer('Charlie', 'DEV-3');
    const box = within(drawer).getByPlaceholderText(/Leave a comment/);
    fireEvent.change(box, { target: { value: 'on three' } });
    await act(async () => h.release());
    expect((box as HTMLTextAreaElement).value).toBe('on three');
  });
});
