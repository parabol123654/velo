// @vitest-environment jsdom
// QA for memoized board cards (gap 31, web part). A card that a live event or
// a filter change did not re-render keeps its old props, so everything it does
// (click, focus, keys, drop) must still act on the app's current state; and
// every change a card shows must still reach it.
import { act } from 'react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import type { Issue } from './api';

// Every board card renders one DueBadge, so its renders count card renders.
const renders: Record<string, number> = {};
vi.mock('./components/DueBadge', () => ({
  DueBadge: ({ issue }: { issue: Issue }) => {
    renders[issue.id] = (renders[issue.id] ?? 0) + 1;
    return null;
  },
}));

const { App } = await import('./App');

const me = { id: 'u1', email: 'me@velo.dev', name: 'Me', role: 'admin', created_at: '' };
const project = { id: 'p1', key: 'DEV', name: 'Dev', description: '', issue_seq: 9, issue_count: 9, open_issue_count: 9, created_at: '' };
const ops = { id: 'p2', key: 'OPS', name: 'Ops', description: '', issue_seq: 2, issue_count: 2, open_issue_count: 2, created_at: '' };
const todo = { id: 's1', project_id: 'p1', name: 'Todo', category: 'unstarted', color: '#888', position: 1 };
const doing = { id: 's3', project_id: 'p1', name: 'Doing', category: 'started', color: '#888', position: 2 };
const done = { id: 's2', project_id: 'p1', name: 'Done', category: 'completed', color: '#0a0', position: 3 };
const opsTodo = { id: 'o1', project_id: 'p2', name: 'Inbox', category: 'unstarted', color: '#888', position: 1 };
const opsDone = { id: 'o2', project_id: 'p2', name: 'Closed', category: 'completed', color: '#888', position: 2 };
const stateOf: Record<string, typeof todo> = { s1: todo, s2: done, s3: doing, o1: opsTodo, o2: opsDone };

const issue = (n: number, title: string, position: number, extra: Partial<Issue> = {}): Issue => {
  const st = stateOf[extra.state_id ?? 's1'];
  return {
    id: `i${n}`, project_id: 'p1', project_key: 'DEV', number: n, identifier: `DEV-${n}`, title, description: '',
    state_id: st.id, state_name: st.name, state_category: st.category, state_color: st.color, priority: 0,
    creator_id: 'u1', creator_name: 'Me', position, labels: [], sub_issue_count: 0, sub_issue_done_count: 0,
    comment_count: 0, blocked_by_count: 0, created_at: '', updated_at: '', ...extra,
  } as Issue;
};
const opsIssue = (n: number, title: string, position: number, extra: Partial<Issue> = {}): Issue =>
  issue(n, title, position, {
    id: `o${n}`, project_id: 'p2', project_key: 'OPS', identifier: `OPS-${n}`, state_id: 'o1', ...extra,
  });

let issues: Issue[];
let opsIssues: Issue[];
let devStates: (typeof todo)[];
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
  if (path === '/api/projects') return json(200, [project, ops]);
  if (path === '/api/users') return json(200, [me]);
  if (path === '/api/filters') return json(200, []);
  if (path === '/api/projects/DEV') return json(200, { project, states: devStates, labels: [], cycles: [] });
  if (path === '/api/projects/OPS') return json(200, { project: ops, states: [opsTodo, opsDone], labels: [], cycles: [] });
  if (path === '/api/search') return json(200, []);
  if (path === '/api/notifications') return json(200, { notifications: [], unread_count: 0 });
  if (path === '/api/issues' && method === 'GET') {
    return json(200, url.searchParams.get('project') === 'OPS' ? opsIssues : issues);
  }
  const m = path.match(/^\/api\/issues\/((?:DEV|OPS)-\d+)$/);
  if (m && method === 'PATCH') {
    const all = [...issues, ...opsIssues];
    const cur = all.find((i) => i.identifier === m[1])!;
    const st = stateOf[(body.state_id ?? cur.state_id) as string];
    return json(200, { ...cur, ...body, state_name: st.name, state_category: st.category, state_color: st.color });
  }
  if (m && url.searchParams.get('detail')) {
    const cur = [...issues, ...opsIssues].find((i) => i.identifier === m[1])!;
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
async function emit(type: string, payload: unknown) {
  await act(async () => {
    es!.onmessage!({ data: JSON.stringify({ type, payload }) } as MessageEvent);
  });
}

beforeEach(() => {
  for (const k of Object.keys(renders)) delete renders[k];
  issues = [
    issue(1, 'Alpha', 1000, { assignee_id: 'u1', assignee_name: 'Me' }),
    issue(2, 'Bravo', 2000),
    issue(3, 'Charlie', 3000),
    issue(4, 'Delta', 1000, { state_id: 's2' }),
  ];
  opsIssues = [opsIssue(1, 'Ops one', 1000), opsIssue(2, 'Ops two', 2000)];
  devStates = [todo, doing, done];
  calls = [];
  es = null;
  vi.stubGlobal('fetch', vi.fn(fakeFetch));
  vi.stubGlobal('EventSource', FakeEventSource);
});
afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

async function renderBoard(first = 'Charlie') {
  render(<App />);
  await screen.findByText(first);
  await waitFor(() => expect(es).not.toBeNull());
  await act(async () => {});
}

const card = (title: string) => screen.getByText(title).closest('[draggable]') as HTMLElement;
const column = (name: string) => screen.getByRole('region', { name: `${name} column` });
const order = (col: string) =>
  Array.from(column(col).querySelectorAll('[draggable] .t-body')).map((el) => el.textContent);
const boardFocus = () =>
  Array.from(document.querySelectorAll('[draggable]'))
    .filter((c) => c.classList.contains('bg-raised'))
    .map((c) => c.querySelector('.t-body')!.textContent);
const patches = () => calls.filter((c) => c.method === 'PATCH' && c.url.startsWith('/api/issues/'));
const opened = () =>
  calls.filter((c) => c.method === 'GET' && /^\/api\/issues\/[A-Z]+-\d+\?detail=1/.test(c.url)).map((c) => c.url.split('?')[0]);
const press = (key: string, mods: Partial<KeyboardEventInit> = {}) => fireEvent.keyDown(window, { key, ...mods });
const settle = () => act(() => new Promise((r) => setTimeout(r, 30)));
function dataTransfer() {
  const data: Record<string, string> = {};
  return { data, setData: (k: string, v: string) => (data[k] = v), getData: (k: string) => data[k] ?? '' };
}
function drag(from: string, onto: HTMLElement) {
  const dt = dataTransfer();
  fireEvent.dragStart(card(from), { dataTransfer: dt });
  fireEvent.drop(onto, { dataTransfer: dt });
}

describe('handlers of cards that did not re-render use current state', () => {
  it('focusing an unchanged card after issues were added above it sets the j/k index to its new place', async () => {
    await renderBoard();
    const before = renders.i3;
    // Two new cards above Charlie in Todo.
    await emit('issue.created', issue(5, 'Echo', 500));
    await emit('issue.created', issue(6, 'Foxtrot', 2500));
    await screen.findByText('Foxtrot');
    expect(renders.i3).toBe(before); // Charlie did not re-render
    // Todo: Echo, Alpha, Bravo, Foxtrot, Charlie; Doing: -; Done: Delta.
    act(() => card('Charlie').focus());
    await waitFor(() => expect(boardFocus()).toEqual(['Charlie']));
    press('j');
    await waitFor(() => expect(boardFocus()).toEqual(['Delta']));
    press('k');
    press('k');
    await waitFor(() => expect(boardFocus()).toEqual(['Foxtrot']));
  });

  it('focusing an unchanged card after a filter change sets the index within the filtered board', async () => {
    issues = [...issues, issue(5, 'Echo', 4000, { assignee_id: 'u1', assignee_name: 'Me' })];
    await renderBoard('Echo');
    await userEvent.selectOptions(screen.getByRole('combobox', { name: 'Assignee filter' }), 'u1');
    await waitFor(() => expect(screen.queryByText('Charlie')).toBeNull());
    // Shown: Alpha, Echo.
    act(() => card('Echo').focus());
    await waitFor(() => expect(boardFocus()).toEqual(['Echo']));
    press('Enter');
    await waitFor(() => expect(opened()).toEqual(['/api/issues/DEV-5']));
  });

  it('a drop onto an unchanged card computes its position from the current column', async () => {
    await renderBoard();
    const before = renders.i2;
    await emit('issue.created', issue(5, 'Echo', 1500)); // between Alpha and Bravo
    await screen.findByText('Echo');
    expect(renders.i2).toBe(before);
    drag('Charlie', card('Bravo'));
    await waitFor(() => expect(patches()).toHaveLength(1));
    // Takes Bravo's place: between Echo (1500) and Bravo (2000).
    expect(patches()[0].body).toEqual({ state_id: 's1', position: 1750 });
    await waitFor(() => expect(order('Todo')).toEqual(['Alpha', 'Echo', 'Charlie', 'Bravo']));
  });

  it('a drop onto an unchanged card after a filter change uses the filtered column', async () => {
    issues = [
      issue(1, 'Alpha', 1000, { assignee_id: 'u1', assignee_name: 'Me' }),
      issue(2, 'Bravo', 2000),
      issue(3, 'Charlie', 3000, { assignee_id: 'u1', assignee_name: 'Me' }),
      issue(4, 'Delta', 1000, { state_id: 's2', assignee_id: 'u1', assignee_name: 'Me' }),
    ];
    await renderBoard();
    await userEvent.selectOptions(screen.getByRole('combobox', { name: 'Assignee filter' }), 'u1');
    await waitFor(() => expect(screen.queryByText('Bravo')).toBeNull());
    drag('Delta', card('Charlie'));
    await waitFor(() => expect(patches()).toHaveLength(1));
    // Same rule as on main: the shown column (Alpha 1000, Charlie 3000).
    expect(patches()[0].body).toEqual({ state_id: 's1', position: 2000 });
  });

  it('Shift+ArrowRight on an unchanged card uses the states as they are now', async () => {
    await renderBoard();
    // Doing is removed by a structural change; the workspace reloads.
    devStates = [todo, done];
    await emit('state.deleted', { id: 's3' });
    await waitFor(() => expect(screen.queryByRole('region', { name: 'Doing column' })).toBeNull());
    act(() => card('Bravo').focus());
    fireEvent.keyDown(card('Bravo'), { key: 'ArrowRight', shiftKey: true });
    await waitFor(() => expect(patches()).toHaveLength(1));
    expect(patches()[0]).toMatchObject({ url: '/api/issues/DEV-2', body: { state_id: 's2' } });
    await waitFor(() => expect(order('Done')).toContain('Bravo'));
  });

  it('Shift+ArrowLeft on a card moved by SSE goes from its new column', async () => {
    await renderBoard();
    await emit('issue.updated', { ...issues[1], state_id: 's2', state_name: 'Done', state_category: 'completed', position: 2000 });
    await waitFor(() => expect(order('Done')).toEqual(['Delta', 'Bravo']));
    fireEvent.keyDown(card('Bravo'), { key: 'ArrowLeft', shiftKey: true });
    await waitFor(() => expect(patches()).toHaveLength(1));
    expect(patches()[0].body).toMatchObject({ state_id: 's3' });
  });

  it('Enter on an unchanged card while the drawer is open does not switch the drawer', async () => {
    await renderBoard();
    await userEvent.click(card('Alpha'));
    await waitFor(() => expect(opened()).toEqual(['/api/issues/DEV-1']));
    // Bravo's card did not re-render when the drawer opened.
    fireEvent.keyDown(card('Bravo'), { key: 'Enter' });
    await settle();
    expect(opened()).toEqual(['/api/issues/DEV-1']);
  });

  it('after a project switch, click and Enter open the new project\'s issues', async () => {
    await renderBoard();
    await userEvent.click(screen.getByRole('button', { name: /^OPS/ }));
    await screen.findByText('Ops two');
    await act(async () => {});
    await userEvent.click(card('Ops one'));
    await waitFor(() => expect(opened()).toEqual(['/api/issues/OPS-1']));
    await userEvent.keyboard('{Escape}');
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
    act(() => card('Ops two').focus());
    fireEvent.keyDown(card('Ops two'), { key: 'Enter' });
    await waitFor(() => expect(opened()).toEqual(['/api/issues/OPS-1', '/api/issues/OPS-2']));
  });

  it('after a project switch, Shift+Arrow and a drop use the new project\'s states', async () => {
    await renderBoard();
    await userEvent.click(screen.getByRole('button', { name: /^OPS/ }));
    await screen.findByText('Ops two');
    await act(async () => {});
    fireEvent.keyDown(card('Ops one'), { key: 'ArrowRight', shiftKey: true });
    await waitFor(() => expect(patches()).toHaveLength(1));
    expect(patches()[0]).toMatchObject({ url: '/api/issues/OPS-1', body: { state_id: 'o2' } });
    await waitFor(() => expect(order('Closed')).toEqual(['Ops one']));
    drag('Ops two', card('Ops one'));
    await waitFor(() => expect(patches()).toHaveLength(2));
    expect(patches()[1]).toMatchObject({ url: '/api/issues/OPS-2', body: { state_id: 'o2' } });
  });
});

describe('focus highlight', () => {
  it('j and k move bg-raised and re-render only the two cards involved', async () => {
    await renderBoard();
    await waitFor(() => expect(boardFocus()).toEqual(['Alpha']));
    const before = { ...renders };
    press('j');
    await waitFor(() => expect(boardFocus()).toEqual(['Bravo']));
    expect(renders.i1).toBe(before.i1 + 1);
    expect(renders.i2).toBe(before.i2 + 1);
    expect(renders.i3).toBe(before.i3);
    expect(renders.i4).toBe(before.i4);
    press('j');
    press('j');
    await waitFor(() => expect(boardFocus()).toEqual(['Delta']));
    press('k');
    await waitFor(() => expect(boardFocus()).toEqual(['Charlie']));
  });

  it('the highlight follows j after a live event shifted the order, on cards that did not change', async () => {
    await renderBoard();
    press('j'); // Bravo
    await waitFor(() => expect(boardFocus()).toEqual(['Bravo']));
    await emit('issue.created', issue(5, 'Echo', 500)); // index shifts: Echo, Alpha, Bravo...
    await screen.findByText('Echo');
    // The index stayed 1, so the highlight is now on Alpha (as on main); j goes on from there.
    expect(boardFocus()).toHaveLength(1);
    const at = boardFocus()[0];
    press('j');
    const nav = ['Echo', 'Alpha', 'Bravo', 'Charlie', 'Delta'];
    await waitFor(() => expect(boardFocus()).toEqual([nav[nav.indexOf(at!) + 1]]));
  });
});

describe('live events reach the cards', () => {
  it('comment.created re-renders only that card and shows its count', async () => {
    await renderBoard();
    const before = { ...renders };
    await emit('comment.created', { issue_id: 'i2', id: 'c1' });
    await waitFor(() => expect(card('Bravo').textContent).toMatch(/1$/));
    expect(renders.i2).toBe(before.i2 + 1);
    expect(renders.i1).toBe(before.i1);
    expect(renders.i3).toBe(before.i3);
    expect(renders.i4).toBe(before.i4);
    await emit('comment.created', { issue_id: 'i2', id: 'c2' });
    await waitFor(() => expect(card('Bravo').textContent).toMatch(/2$/));
    await emit('comment.deleted', { issue_id: 'i2', id: 'c2' });
    await waitFor(() => expect(card('Bravo').textContent).toMatch(/1$/));
  });

  it('an issue moved to another state appears in the new column with the new state name', async () => {
    await renderBoard();
    await emit('issue.updated', { ...issues[0], state_id: 's3', state_name: 'Doing', state_category: 'started' });
    await waitFor(() => expect(order('Doing')).toEqual(['Alpha']));
    expect(order('Todo')).toEqual(['Bravo', 'Charlie']);
    expect(card('Alpha').textContent).toContain('Doing');
  });

  it('a deleted issue loses its card', async () => {
    await renderBoard();
    await emit('issue.deleted', { id: 'i2', identifier: 'DEV-2', project_id: 'p1' });
    await waitFor(() => expect(screen.queryByText('Bravo')).toBeNull());
    expect(order('Todo')).toEqual(['Alpha', 'Charlie']);
  });

  it('an issue that becomes blocked shows Blocked, and unblocked shows its state again', async () => {
    await renderBoard();
    expect(card('Bravo').textContent).not.toContain('Blocked');
    await emit('issue.updated', { ...issues[1], blocked_by_count: 1 });
    await waitFor(() => expect(card('Bravo').textContent).toContain('Blocked'));
    expect(card('Bravo').querySelector('.t-body')!.className).toContain('text-dim');
    await emit('issue.updated', { ...issues[1], blocked_by_count: 0 });
    await waitFor(() => expect(card('Bravo').textContent).not.toContain('Blocked'));
    expect(card('Bravo').textContent).toContain('Todo');
  });

  it('title, priority, labels, sub-issue counts and assignee changes all show', async () => {
    await renderBoard();
    await emit('issue.updated', {
      ...issues[2],
      title: 'Charlie 2',
      priority: 1,
      labels: [{ id: 'l1', name: 'bug', color: '#000' }],
      sub_issue_count: 3,
      sub_issue_done_count: 1,
      assignee_id: 'u1',
      assignee_name: 'Someone',
    });
    const c = await screen.findByText('Charlie 2');
    const text = (c.closest('[draggable]') as HTMLElement).textContent!;
    expect(text).toContain('bug');
    expect(text).toContain('1/3');
    expect(text).toContain('Someone');
    expect(card('Charlie 2').getAttribute('aria-label')).toBe('DEV-3 Charlie 2');
  });

  it('an issue moved to another project by SSE leaves the board', async () => {
    await renderBoard();
    await emit('issue.updated', { ...issues[0], project_id: 'p2', identifier: 'OPS-9' });
    await waitFor(() => expect(screen.queryByText('Alpha')).toBeNull());
  });
});

describe('project switch', () => {
  it('no card of the old project remains', async () => {
    await renderBoard();
    await userEvent.click(screen.getByRole('button', { name: /^OPS/ }));
    await screen.findByText('Ops two');
    for (const t of ['Alpha', 'Bravo', 'Charlie', 'Delta']) expect(screen.queryByText(t)).toBeNull();
    expect(document.querySelectorAll('[draggable]')).toHaveLength(2);
    await userEvent.click(screen.getByRole('button', { name: /^DEV/ }));
    await screen.findByText('Charlie');
    expect(screen.queryByText('Ops one')).toBeNull();
    expect(document.querySelectorAll('[draggable]')).toHaveLength(4);
  });
});
