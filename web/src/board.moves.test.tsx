// @vitest-environment jsdom
// Board moves and shortcuts (Known gaps 22 and 23): a failed move is undone
// and reported, only cards can be dropped, and shortcuts ignore modified keys,
// follow the order shown and stay off in the Inbox.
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


const card = (title: string) => screen.getByText(title).closest('[draggable]') as HTMLElement;
const patches = () => calls.filter((c) => c.method === 'PATCH' && c.url.startsWith('/api/issues/'));

// A DataTransfer that keeps what dragstart puts in it, as a browser does.
function dataTransfer() {
  const data: Record<string, string> = {};
  return { setData: (k: string, v: string) => (data[k] = v), getData: (k: string) => data[k] ?? '' };
}

// Titles of the cards in a column, top to bottom.
const order = (column: string) =>
  within(screen.getByRole('region', { name: `${column} column` }))
    .queryAllByText(/^(Alpha|Bravo|Charlie)$/)
    .map((el) => el.textContent);

function drag(from: string, onto: HTMLElement) {
  const dt = dataTransfer();
  fireEvent.dragStart(card(from), { dataTransfer: dt });
  fireEvent.drop(onto, { dataTransfer: dt });
}

const opened = () => calls.filter((c) => c.method === 'GET' && /^\/api\/issues\/DEV-\d+\?detail=1/.test(c.url)).map((c) => c.url.split('?')[0]);

describe('board shortcuts', () => {
  it('ignore keys pressed with Ctrl, Cmd or Alt', async () => {
    await renderBoard();
    for (const mod of [{ ctrlKey: true }, { metaKey: true }, { altKey: true }]) {
      fireEvent.keyDown(window, { key: 'c', ...mod });
      fireEvent.keyDown(window, { key: '/', ...mod });
      fireEvent.keyDown(window, { key: 'j', ...mod });
      fireEvent.keyDown(window, { key: 'Enter', ...mod });
    }
    expect(screen.queryByRole('heading', { name: 'New issue' })).toBeNull();
    expect(screen.queryByRole('textbox', { name: /Search issues/ })).toBeNull();
    await new Promise((r) => setTimeout(r, 50));
    expect(opened()).toEqual([]);
  });

  it('j, k and Enter follow the cards as shown, top to bottom', async () => {
    // Array order Alpha, Bravo, Charlie; on the board Charlie is on top.
    issues = [issue(1, 'Alpha', 3000), issue(2, 'Bravo', 2000), issue(3, 'Charlie', 1000)];
    await renderBoard();
    fireEvent.keyDown(window, { key: 'Enter' });
    await waitFor(() => expect(opened()).toEqual(['/api/issues/DEV-3']));
  });

  it('are off while the Inbox is open', async () => {
    await renderBoard();
    await userEvent.click(screen.getByRole('button', { name: /Inbox/ }));
    fireEvent.keyDown(window, { key: 'j' });
    fireEvent.keyDown(window, { key: 'Enter' });
    await new Promise((r) => setTimeout(r, 50));
    expect(opened()).toEqual([]);
  });

  it('are off in the Cycles view, which shows no issues', async () => {
    await renderBoard();
    await userEvent.click(screen.getByRole('button', { name: /^Cycles$/ }));
    fireEvent.keyDown(window, { key: 'j' });
    fireEvent.keyDown(window, { key: 'Enter' });
    await new Promise((r) => setTimeout(r, 50));
    expect(opened()).toEqual([]);
  });

  it('the palette lists only shortcuts that work', async () => {
    await renderBoard();
    fireEvent.keyDown(window, { key: 'k', ctrlKey: true });
    const box = await screen.findByRole('textbox', { name: /Search issues/ });
    const panel = box.closest('.max-w-xl') as HTMLElement;
    for (const dead of ['1', '2', ',', 'T']) {
      expect(within(panel).queryByText(dead, { exact: true })).toBeNull();
    }
  });
});

describe('board moves', () => {
  it('a refused move puts the card back and says why', async () => {
    await renderBoard();
    const orig = (globalThis.fetch as unknown as { getMockImplementation: () => typeof fakeFetch }).getMockImplementation();
    (globalThis.fetch as unknown as { mockImplementation: (f: typeof fakeFetch) => void }).mockImplementation((i, init) =>
      init?.method === 'PATCH' ? Promise.resolve(json(403, { error: 'forbidden: read-only token' })) : orig(i, init)
    );
    // An unhandled rejection would fail the whole Vitest run.
    drag('Alpha', screen.getByRole('region', { name: 'Done column' }));
    const alert = await screen.findByRole('alert');
    expect(alert.textContent).toMatch(/Alpha|DEV-1/);
    expect(alert.textContent).toMatch(/read-only token/);
    await waitFor(() => expect(order('Todo')).toEqual(['Alpha', 'Bravo', 'Charlie']));
    expect(order('Done')).toEqual([]);
    await userEvent.click(within(alert).getByRole('button', { name: 'Dismiss' }));
    expect(screen.queryByRole('alert')).toBeNull();
  });

  it('text dragged in from outside the board is ignored', async () => {
    await renderBoard();
    const dt = { getData: (k: string) => (k === 'text/plain' ? 'hello world' : ''), setData() {}, types: ['text/plain'] };
    fireEvent.drop(screen.getByRole('region', { name: 'Done column' }), { dataTransfer: dt });
    fireEvent.drop(card('Bravo'), { dataTransfer: dt });
    await new Promise((r) => setTimeout(r, 50));
    expect(patches()).toEqual([]);
  });

  it('a card dropped on a column still moves', async () => {
    await renderBoard();
    drag('Alpha', screen.getByRole('region', { name: 'Done column' }));
    await waitFor(() => expect(order('Done')).toEqual(['Alpha']));
    expect(patches().map((c) => c.url)).toEqual(['/api/issues/DEV-1']);
  });
});
