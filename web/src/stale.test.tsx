// @vitest-environment jsdom
// The palette and the drawer show current data (SPEC: "The palette shows the
// results of the query as typed now ..."): a late reply to an earlier search, a sub-issue that moves or is deleted, a
// linked issue that changes, and an issue from another project.
import { act } from 'react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { App } from './App';
import type { Issue } from './api';

const me = { id: 'u1', email: 'me@velo.dev', name: 'Me', role: 'admin', created_at: '' };
const project = { id: 'p1', key: 'DEV', name: 'Dev', description: '', issue_seq: 3, issue_count: 3, open_issue_count: 3, created_at: '' };
const ops = { id: 'p2', key: 'OPS', name: 'Ops', description: '', issue_seq: 1, issue_count: 1, open_issue_count: 1, created_at: '' };
const todo = { id: 's1', project_id: 'p1', name: 'Todo', category: 'unstarted', color: '#888', position: 1 };
const done = { id: 's2', project_id: 'p1', name: 'Done', category: 'completed', color: '#0a0', position: 2 };
const triage = { id: 'o1', project_id: 'p2', name: 'Triage', category: 'unstarted', color: '#888', position: 1 };
const shipped = { id: 'o2', project_id: 'p2', name: 'Shipped', category: 'completed', color: '#0a0', position: 2 };
let opsLabels: { id: string; project_id: string; name: string; color: string }[];
const opsLabel = { id: 'l9', project_id: 'p2', name: 'incident', color: '#888' };
const devLabel = { id: 'l1', project_id: 'p1', name: 'frontend', color: '#888' };

const issue = (n: number, title: string, extra: Partial<Issue> = {}): Issue => ({
  id: `i${n}`, project_id: 'p1', project_key: 'DEV', number: n, identifier: `DEV-${n}`, title, description: '',
  state_id: 's1', state_name: 'Todo', state_category: 'unstarted', state_color: '#888', priority: 0,
  creator_id: 'u1', creator_name: 'Me', position: n * 1000, labels: [], sub_issue_count: 0, sub_issue_done_count: 0,
  comment_count: 0, blocked_by_count: 0, created_at: '', updated_at: '', ...extra,
} as Issue);
const summary = (i: Issue) => ({
  id: i.id, identifier: i.identifier, title: i.title, state_id: i.state_id, state_name: i.state_name,
  state_category: i.state_category, state_color: i.state_color, priority: i.priority,
});
const opsIssue = issue(1, 'Pager', {
  id: 'o-i1', project_id: 'p2', project_key: 'OPS', identifier: 'OPS-1', state_id: 'o1', state_name: 'Triage',
});

let issues: Issue[];
let es: FakeEventSource | null;

const json = (status: number, body: unknown) =>
  new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });

async function fakeFetch(input: RequestInfo | URL, init?: RequestInit): Promise<Response> {
  const url = new URL(String(input), 'http://velo.test');
  const method = init?.method ?? 'GET';
  const path = url.pathname;
  if (path === '/api/auth/status') return json(200, { has_users: true, user: me });
  if (path === '/api/projects') return json(200, [project, ops]);
  if (path === '/api/users') return json(200, [me]);
  if (path === '/api/filters') return json(200, []);
  if (path === '/api/projects/DEV') return json(200, { project, states: [todo, done], labels: [devLabel], cycles: [] });
  if (path === '/api/projects/OPS') return json(200, { project: ops, states: [triage, shipped], labels: opsLabels, cycles: [] });
  if (path === '/api/search') return json(200, []);
  if (path === '/api/notifications') return json(200, { notifications: [], unread_count: 0 });
  if (path === '/api/issues' && method === 'GET') return json(200, issues);
  const m = path.match(/^\/api\/issues\/((DEV|OPS)-\d+)$/);
  if (m && url.searchParams.get('detail')) {
    const cur = m[1] === 'OPS-1' ? opsIssue : issues.find((i) => i.identifier === m[1]);
    if (!cur) return json(404, { error: 'not found' });
    return json(200, { issue: cur, comments: [], activities: [] });
  }
  if (m && method === 'GET') {
    const cur = issues.find((i) => i.identifier === m[1]);
    return cur ? json(200, cur) : json(404, { error: 'not found' });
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

beforeEach(() => {
  issues = [issue(1, 'Alpha'), issue(2, 'Bravo'), issue(3, 'Charlie')];
  opsLabels = [opsLabel];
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
const card = (title: string) => screen.getAllByText(title).map((el) => el.closest('[draggable]')).find(Boolean) as HTMLElement;
async function openDrawer(title: string, ident: string) {
  await userEvent.click(card(title));
  return screen.findByRole('dialog', { name: new RegExp(ident) });
}

type Fetch = typeof fakeFetch;
function override(fn: (url: string, init?: RequestInit) => Promise<Response> | null) {
  const orig = (globalThis.fetch as unknown as { getMockImplementation: () => Fetch }).getMockImplementation();
  (globalThis.fetch as unknown as { mockImplementation: (f: Fetch) => void }).mockImplementation(
    (i, init) => fn(String(i), init) ?? orig(i, init)
  );
}

describe('the palette', () => {
  it('a late reply to an earlier search does not replace the newer results', async () => {
    await renderBoard();
    let releaseFirst = () => {};
    override((u) => {
      if (!u.startsWith('/api/search')) return null;
      const q = new URL(u, 'http://velo.test').searchParams.get('q');
      if (q === 'b') return new Promise((r) => (releaseFirst = () => r(json(200, [issues[1]]))));
      return Promise.resolve(json(200, [issues[0]]));
    });
    fireEvent.keyDown(window, { key: 'k', ctrlKey: true });
    const palette = await screen.findByRole('dialog', { name: /palette|search|command/i });
    const input = within(palette).getByPlaceholderText(/Search issues/);
    fireEvent.change(input, { target: { value: 'b' } });
    await act(() => new Promise((r) => setTimeout(r, 120))); // the first search is sent
    fireEvent.change(input, { target: { value: 'ba' } });
    await within(palette).findByText('Alpha');
    await act(async () => releaseFirst());
    await act(() => new Promise((r) => setTimeout(r, 20)));
    expect(within(palette).queryByText('Bravo')).toBeNull();
    expect(within(palette).getByText('Alpha')).toBeTruthy();
  });

  it('an issue from another project shows that project\'s states and labels', async () => {
    await renderBoard();
    override((u) => (u.startsWith('/api/search') ? Promise.resolve(json(200, [opsIssue])) : null));
    fireEvent.keyDown(window, { key: 'k', ctrlKey: true });
    const palette = await screen.findByRole('dialog', { name: /palette|search|command/i });
    fireEvent.change(within(palette).getByPlaceholderText(/Search issues/), { target: { value: 'pager' } });
    await userEvent.click(await within(palette).findByText('Pager'));
    const drawer = await screen.findByRole('dialog', { name: /OPS-1/ });
    const status = within(drawer).getByRole('combobox', { name: 'Status' }) as HTMLSelectElement;
    await waitFor(() => expect([...status.options].map((o) => o.textContent)).toEqual(['Triage', 'Shipped']));
    expect(status.value).toBe('o1');
    expect(within(drawer).getByRole('button', { name: /incident/ })).toBeTruthy();
    expect(within(drawer).queryByRole('button', { name: /frontend/ })).toBeNull();
  });

  it('an issue from another project shows a label added to that project later', async () => {
    await renderBoard();
    override((u) => (u.startsWith('/api/search') ? Promise.resolve(json(200, [opsIssue])) : null));
    fireEvent.keyDown(window, { key: 'k', ctrlKey: true });
    const palette = await screen.findByRole('dialog', { name: /palette|search|command/i });
    fireEvent.change(within(palette).getByPlaceholderText(/Search issues/), { target: { value: 'pager' } });
    await userEvent.click(await within(palette).findByText('Pager'));
    const drawer = await screen.findByRole('dialog', { name: /OPS-1/ });
    await within(drawer).findByRole('button', { name: /incident/ });
    const added = { id: 'l10', project_id: 'p2', name: 'outage', color: '#888' };
    opsLabels = [opsLabel, added];
    await emit('label.created', added);
    expect(await within(drawer).findByRole('button', { name: /outage/ })).toBeTruthy();
  });
});

describe('the drawer', () => {
  it('refreshes when a sub-issue moves to another parent', async () => {
    issues[0] = { ...issues[0], sub_issues: [summary(issues[1])], sub_issue_count: 1 };
    issues[1] = { ...issues[1], parent_id: 'i1', parent_identifier: 'DEV-1' };
    await renderBoard();
    const drawer = await openDrawer('Alpha', 'DEV-1');
    await within(drawer).findByText('Bravo');
    issues[0] = { ...issues[0], sub_issues: [], sub_issue_count: 0 };
    issues[1] = { ...issues[1], parent_id: 'i3', parent_identifier: 'DEV-3' };
    await emit('issue.updated', issues[1]);
    await waitFor(() => expect(within(drawer).queryByText('Bravo')).toBeNull());
  });

  it('refreshes, and stays open, when a sub-issue is deleted', async () => {
    issues[0] = { ...issues[0], sub_issues: [summary(issues[1])], sub_issue_count: 1 };
    issues[1] = { ...issues[1], parent_id: 'i1', parent_identifier: 'DEV-1' };
    await renderBoard();
    const drawer = await openDrawer('Alpha', 'DEV-1');
    await within(drawer).findByText('Bravo');
    issues[0] = { ...issues[0], sub_issues: [], sub_issue_count: 0 };
    issues.splice(1, 1);
    await emit('issue.deleted', { id: 'i2', identifier: 'DEV-2' });
    await waitFor(() => expect(within(drawer).queryByText('Bravo')).toBeNull());
    expect(screen.getByRole('dialog', { name: /DEV-1/ })).toBeTruthy();
  });

  it('refreshes when a linked issue changes', async () => {
    issues[0] = { ...issues[0], links: [{ kind: 'blocks', issue: summary(issues[2]) }] } as Issue;
    await renderBoard();
    const drawer = await openDrawer('Alpha', 'DEV-1');
    await within(drawer).findByText('Charlie');
    issues[2] = { ...issues[2], title: 'Charlie renamed' };
    issues[0] = { ...issues[0], links: [{ kind: 'blocks', issue: summary(issues[2]) }] } as Issue;
    await emit('issue.updated', issues[2]);
    expect(await within(drawer).findByText('Charlie renamed')).toBeTruthy();
  });

  it('refreshes when its parent is renamed', async () => {
    issues[1] = { ...issues[1], parent_id: 'i1', parent_identifier: 'DEV-1' };
    await renderBoard();
    let loads = 0;
    override((u) => (/\/api\/issues\/DEV-2\?/.test(u) ? (loads++, null) : null));
    await openDrawer('Bravo', 'DEV-2');
    await waitFor(() => expect(loads).toBe(1));
    await emit('issue.updated', { ...issues[0], title: 'Alpha renamed' });
    await waitFor(() => expect(loads).toBe(2));
  });
});
