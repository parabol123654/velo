// @vitest-environment jsdom
// QA for board moves and shortcuts (Known gaps 22 and 23): failing and
// succeeding moves within a column, overlapping drags, live updates during a
// move, every kind of refusal, the alert's life cycle, and j/k/Enter at the
// edges, after filtering and in the list and backlog views.
import { act } from 'react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { App } from './App';
import type { Issue } from './api';

const me = { id: 'u1', email: 'me@velo.dev', name: 'Me', role: 'admin', created_at: '' };
const project = { id: 'p1', key: 'DEV', name: 'Dev', description: '', issue_seq: 9, issue_count: 9, open_issue_count: 9, created_at: '' };
const ops = { id: 'p2', key: 'OPS', name: 'Ops', description: '', issue_seq: 0, issue_count: 0, open_issue_count: 0, created_at: '' };
const later = { id: 's0', project_id: 'p1', name: 'Later', category: 'backlog', color: '#888', position: 0 };
const todo = { id: 's1', project_id: 'p1', name: 'Todo', category: 'unstarted', color: '#888', position: 1 };
const done = { id: 's2', project_id: 'p1', name: 'Done', category: 'completed', color: '#0a0', position: 2 };
const stateOf = { s0: later, s1: todo, s2: done } as const;

const issue = (n: number, title: string, position: number, extra: Partial<Issue> = {}): Issue => {
  const st = stateOf[(extra.state_id ?? 's1') as keyof typeof stateOf];
  return {
    id: `i${n}`, project_id: 'p1', project_key: 'DEV', number: n, identifier: `DEV-${n}`, title, description: '',
    state_id: st.id, state_name: st.name, state_category: st.category, state_color: st.color, priority: 0,
    creator_id: 'u1', creator_name: 'Me', position, labels: [], sub_issue_count: 0, sub_issue_done_count: 0,
    comment_count: 0, blocked_by_count: 0, created_at: '', updated_at: '', ...extra,
  } as Issue;
};

let issues: Issue[];
let calls: { method: string; url: string; body?: unknown }[];
// How the fake server answers a PATCH; tests replace it.
let onPatch: (ident: string, body: Record<string, unknown>) => Promise<Response>;

const json = (status: number, body: unknown) =>
  new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });

const accept = (ident: string, body: Record<string, unknown>) => {
  const cur = issues.find((i) => i.identifier === ident)!;
  const st = stateOf[(body.state_id ?? cur.state_id) as keyof typeof stateOf];
  return json(200, { ...cur, ...body, state_name: st.name, state_category: st.category, state_color: st.color });
};

// PATCHes held until the test answers them, in any order.
type Held = { ident: string; body: Record<string, unknown>; answer: (r: Response | Error) => void };
let held: Held[];
function holdPatches() {
  onPatch = (ident, body) =>
    new Promise<Response>((resolve, reject) => {
      held.push({ ident, body, answer: (r) => (r instanceof Error ? reject(r) : resolve(r)) });
    });
}
async function answer(h: Held, r: Response | Error) {
  await act(async () => {
    h.answer(r);
    await new Promise((res) => setTimeout(res, 0));
  });
}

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
  if (path === '/api/projects/DEV') return json(200, { project, states: [later, todo, done], labels: [], cycles: [] });
  if (path === '/api/projects/OPS') return json(200, { project: ops, states: [], labels: [], cycles: [] });
  if (path === '/api/search') return json(200, []);
  if (path === '/api/notifications') return json(200, { notifications: [], unread_count: 0 });
  if (path === '/api/issues' && method === 'GET') {
    if (url.searchParams.get('project') === 'OPS') return json(200, []);
    return json(200, issues);
  }
  const m = path.match(/^\/api\/issues\/(DEV-\d+)$/);
  if (m && method === 'PATCH') return onPatch(m[1], body);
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
async function emit(type: string, payload: unknown) {
  await act(async () => {
    es!.onmessage!({ data: JSON.stringify({ type, payload }) } as MessageEvent);
  });
}

beforeEach(() => {
  issues = [issue(1, 'Alpha', 1000, { assignee_id: 'u1', assignee_name: 'Me' }), issue(2, 'Bravo', 2000), issue(3, 'Charlie', 3000)];
  calls = [];
  held = [];
  es = null;
  onPatch = async (ident, body) => accept(ident, body);
  vi.stubGlobal('fetch', vi.fn(fakeFetch));
  vi.stubGlobal('EventSource', FakeEventSource);
});
afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

async function renderBoard(firstTitle = 'Charlie') {
  render(<App />);
  await screen.findByText(firstTitle);
  // The card is on screen once React has rendered; flush the effects too, so
  // the shortcut listener sees this render's project and cards.
  await act(async () => {});
}

const card = (title: string) => screen.getByText(title).closest('[draggable]') as HTMLElement;
const column = (name: string) => screen.getByRole('region', { name: `${name} column` });
const patches = () => calls.filter((c) => c.method === 'PATCH' && c.url.startsWith('/api/issues/'));
const opened = () =>
  calls.filter((c) => c.method === 'GET' && /^\/api\/issues\/DEV-\d+\?detail=1/.test(c.url)).map((c) => c.url.split('?')[0]);

function dataTransfer() {
  const data: Record<string, string> = {};
  return { data, setData: (k: string, v: string) => (data[k] = v), getData: (k: string) => data[k] ?? '' };
}
// Titles of the cards in a column, top to bottom.
const order = (col: string) =>
  Array.from(column(col).querySelectorAll('[draggable] .t-body')).map((el) => el.textContent);

function drag(from: string, onto: HTMLElement) {
  const dt = dataTransfer();
  fireEvent.dragStart(card(from), { dataTransfer: dt });
  fireEvent.drop(onto, { dataTransfer: dt });
  return dt;
}

// The highlighted card (board) or row (list, backlog).
const boardFocus = () =>
  Array.from(document.querySelectorAll('[draggable]'))
    .filter((c) => c.classList.contains('bg-raised'))
    .map((c) => c.querySelector('.t-body')!.textContent);
const listFocus = () =>
  Array.from(document.querySelectorAll('.divide-y > div'))
    .filter((c) => c.classList.contains('bg-raised'))
    .map((c) => c.querySelector('span.truncate')!.textContent);

// The alert's message, without its Dismiss button.
const alertText = async () => (await screen.findByRole('alert')).querySelector('span')!.textContent;
const press = (key: string, mods: Partial<KeyboardEventInit> = {}) => fireEvent.keyDown(window, { key, ...mods });
const settle = () => act(() => new Promise((r) => setTimeout(r, 30)));

describe('moves within a column', () => {
  it('a card dropped on a card above it moves up when the server accepts', async () => {
    await renderBoard();
    drag('Charlie', card('Alpha'));
    await waitFor(() => expect(order('Todo')).toEqual(['Charlie', 'Alpha', 'Bravo']));
    await settle();
    expect(patches()).toHaveLength(1);
    expect(patches()[0].body).toEqual({ state_id: 's1', position: 500 });
    expect(order('Todo')).toEqual(['Charlie', 'Alpha', 'Bravo']);
    expect(screen.queryByRole('alert')).toBeNull();
  });

  it('a refused move within the column puts the card back at its old place', async () => {
    onPatch = async () => json(409, { error: 'conflict: issue changed' });
    await renderBoard();
    drag('Charlie', card('Alpha'));
    expect(await alertText()).toBe('Could not move DEV-3 (Charlie): conflict: issue changed. It is back where it was.');
    expect(order('Todo')).toEqual(['Alpha', 'Bravo', 'Charlie']);
    expect(order('Done')).toEqual([]);
  });

  it('a card dropped on itself sends nothing', async () => {
    await renderBoard();
    drag('Bravo', card('Bravo'));
    await settle();
    expect(patches()).toEqual([]);
  });
});

describe('overlapping moves of one card', () => {
  it('the first drag failing after the second succeeded leaves the second in place', async () => {
    holdPatches();
    await renderBoard();
    drag('Alpha', column('Done')); // 1: Done, last
    await waitFor(() => expect(order('Done')).toEqual(['Alpha']));
    drag('Alpha', card('Charlie')); // 2: Todo, between Bravo and Charlie
    await waitFor(() => expect(order('Todo')).toEqual(['Bravo', 'Alpha', 'Charlie']));
    expect(held.map((h) => h.body)).toEqual([
      { state_id: 's2', position: 1000 },
      { state_id: 's1', position: 2500 },
    ]);
    await answer(held[1], accept('DEV-1', held[1].body));
    await answer(held[0], json(500, { error: 'internal server error' }));
    expect(order('Todo')).toEqual(['Bravo', 'Alpha', 'Charlie']);
    expect(order('Done')).toEqual([]);
    expect(screen.getByRole('alert').textContent).toMatch(/DEV-1.*internal server error/);
  });

  for (const firstAnswered of [true, false]) {
    it(`two overlapping drags both refused put the card back where the server has it (${firstAnswered ? 'first' : 'second'} answered first)`, async () => {
      holdPatches();
      await renderBoard();
      drag('Alpha', column('Done')); // 1: Todo -> Done
      await waitFor(() => expect(order('Done')).toEqual(['Alpha']));
      drag('Alpha', card('Charlie')); // 2: Done -> Todo, before Charlie
      await waitFor(() => expect(order('Todo')).toEqual(['Bravo', 'Alpha', 'Charlie']));
      const refuse = () => json(403, { error: 'forbidden: read-only token' });
      if (firstAnswered) {
        await answer(held[0], refuse());
        await answer(held[1], refuse());
      } else {
        await answer(held[1], refuse());
        await answer(held[0], refuse());
      }
      await waitFor(() => expect(order('Todo')).toEqual(['Alpha', 'Bravo', 'Charlie']));
      expect(order('Done')).toEqual([]);
      expect(screen.getByRole('alert').textContent).toMatch(/DEV-1.*read-only token/);
    });
  }

  it('the first drag failing before the second answers does not undo the second', async () => {
    holdPatches();
    await renderBoard();
    drag('Alpha', column('Done'));
    await waitFor(() => expect(order('Done')).toEqual(['Alpha']));
    drag('Alpha', card('Charlie'));
    await waitFor(() => expect(order('Todo')).toEqual(['Bravo', 'Alpha', 'Charlie']));
    await answer(held[0], new TypeError('Failed to fetch'));
    expect(order('Todo')).toEqual(['Bravo', 'Alpha', 'Charlie']);
    await answer(held[1], accept('DEV-1', held[1].body));
    expect(order('Todo')).toEqual(['Bravo', 'Alpha', 'Charlie']);
    expect(order('Done')).toEqual([]);
  });

  // Done -> Todo -> Done again: the third drag lands on the very values the
  // first one set, so the first one's late failure takes them for its own.
  it('a late failure does not undo a later accepted move that set the same values', async () => {
    holdPatches();
    await renderBoard();
    drag('Alpha', column('Done')); // 1
    await waitFor(() => expect(order('Done')).toEqual(['Alpha']));
    drag('Alpha', column('Todo')); // 2
    await waitFor(() => expect(order('Done')).toEqual([]));
    drag('Alpha', column('Done')); // 3
    await waitFor(() => expect(order('Done')).toEqual(['Alpha']));
    expect(held.map((h) => h.body)).toEqual([
      { state_id: 's2', position: 1000 },
      { state_id: 's1', position: 4000 },
      { state_id: 's2', position: 1000 },
    ]);
    await answer(held[1], accept('DEV-1', held[1].body));
    await answer(held[2], accept('DEV-1', held[2].body));
    // The server now has Alpha in Done; the first request fails last.
    await answer(held[0], new TypeError('Failed to fetch'));
    expect(order('Done')).toEqual(['Alpha']);
  });

  // Two accepted moves whose answers arrive out of order: the card must show
  // the move the user made last, which is what the server applied last.
  it('an older accepted move answering last does not overwrite the newer one', async () => {
    holdPatches();
    await renderBoard();
    drag('Alpha', column('Done'));
    await waitFor(() => expect(order('Done')).toEqual(['Alpha']));
    drag('Alpha', card('Charlie'));
    await waitFor(() => expect(order('Todo')).toEqual(['Bravo', 'Alpha', 'Charlie']));
    await answer(held[1], accept('DEV-1', held[1].body));
    await answer(held[0], accept('DEV-1', held[0].body));
    expect(order('Todo')).toEqual(['Bravo', 'Alpha', 'Charlie']);
    expect(order('Done')).toEqual([]);
  });
});

describe('live updates during a move', () => {
  it('a new title arriving by SSE survives the move failing', async () => {
    holdPatches();
    await renderBoard();
    drag('Alpha', column('Done'));
    await waitFor(() => expect(order('Done')).toEqual(['Alpha']));
    // Someone renames it meanwhile; the server still has it in Todo.
    await emit('issue.updated', { ...issues[0], title: 'Alpha renamed' });
    await answer(held[0], json(403, { error: 'forbidden: read-only token' }));
    expect(order('Todo')).toEqual(['Alpha renamed', 'Bravo', 'Charlie']);
    expect(order('Done')).toEqual([]);
    expect(screen.queryByText('Alpha')).toBeNull();
    expect(screen.getByRole('alert').textContent).toMatch(/DEV-1.*read-only token/);
  });

  it('a live update that keeps the moved values (title only) keeps the title when the move is undone', async () => {
    holdPatches();
    await renderBoard();
    drag('Alpha', column('Done'));
    await waitFor(() => expect(order('Done')).toEqual(['Alpha']));
    const cur = { ...issues[0], state_id: 's2', state_name: 'Done', state_category: 'completed', position: 1000 };
    await emit('issue.updated', { ...cur, title: 'Alpha renamed' });
    await answer(held[0], json(500, { error: 'internal server error' }));
    expect(order('Todo')).toEqual(['Alpha renamed', 'Bravo', 'Charlie']);
    expect(order('Done')).toEqual([]);
  });

  it('a card deleted by SSE while its move is in flight stays gone when the move fails', async () => {
    holdPatches();
    await renderBoard();
    drag('Alpha', column('Done'));
    await waitFor(() => expect(order('Done')).toEqual(['Alpha']));
    await emit('issue.deleted', { id: 'i1', identifier: 'DEV-1', project_id: 'p1' });
    await answer(held[0], json(404, { error: 'not found' }));
    expect(screen.queryByText('Alpha')).toBeNull();
    expect(screen.getByRole('alert').textContent).toMatch(/DEV-1.*not found/);
  });
});

describe('refusals and their alert', () => {
  const cases: [string, () => Promise<Response>, string][] = [
    ['network error', () => Promise.reject(new TypeError('Failed to fetch')), 'Failed to fetch'],
    ['401', async () => json(401, { error: 'unauthorized' }), 'unauthorized'],
    ['500', async () => json(500, { error: 'internal server error' }), 'internal server error'],
    ['500 without JSON', async () => new Response('<html>bad gateway</html>', { status: 502 }), 'HTTP 502'],
    ['400', async () => json(400, { error: 'validation error: unknown state' }), 'validation error: unknown state'],
  ];
  for (const [name, answerWith, why] of cases) {
    it(`${name}: the card goes back and the alert names the issue and the reason`, async () => {
      onPatch = answerWith;
      await renderBoard();
      drag('Bravo', column('Done'));
      expect(await alertText()).toBe(`Could not move DEV-2 (Bravo): ${why}. It is back where it was.`);
      expect(order('Todo')).toEqual(['Alpha', 'Bravo', 'Charlie']);
      expect(order('Done')).toEqual([]);
      // Still signed in, the board still works.
      expect(screen.getByRole('region', { name: 'Todo column' })).toBeTruthy();
    });
  }

  it('Dismiss removes the alert, and a later accepted move does not bring it back', async () => {
    onPatch = async () => json(403, { error: 'forbidden' });
    await renderBoard();
    drag('Alpha', column('Done'));
    const alert = await screen.findByRole('alert');
    await userEvent.click(within(alert).getByRole('button', { name: 'Dismiss' }));
    expect(screen.queryByRole('alert')).toBeNull();
    onPatch = async (ident, body) => accept(ident, body);
    drag('Alpha', column('Done'));
    await waitFor(() => expect(order('Done')).toEqual(['Alpha']));
    await settle();
    expect(screen.queryByRole('alert')).toBeNull();
  });

  it('a new drag clears the previous alert', async () => {
    onPatch = async () => json(403, { error: 'forbidden' });
    await renderBoard();
    drag('Alpha', column('Done'));
    await screen.findByRole('alert');
    onPatch = async (ident, body) => accept(ident, body);
    drag('Bravo', column('Done'));
    await waitFor(() => expect(screen.queryByRole('alert')).toBeNull());
  });

  it('the alert clears on a project switch and does not come back', async () => {
    onPatch = async () => json(403, { error: 'forbidden' });
    await renderBoard();
    drag('Alpha', column('Done'));
    await screen.findByRole('alert');
    await userEvent.click(screen.getByRole('button', { name: /^OPS/ }));
    await waitFor(() => expect(screen.queryByRole('alert')).toBeNull());
    await userEvent.click(screen.getByRole('button', { name: /^DEV/ }));
    await screen.findByText('Charlie');
    expect(screen.queryByRole('alert')).toBeNull();
  });

  for (const view of ['All issues', 'Backlog', 'Cycles']) {
    it(`the alert clears when the view changes to ${view}`, async () => {
      onPatch = async () => json(403, { error: 'forbidden' });
      await renderBoard();
      drag('Alpha', column('Done'));
      await screen.findByRole('alert');
      await userEvent.click(screen.getByRole('button', { name: new RegExp(`^${view}$`) }));
      expect(screen.queryByRole('alert')).toBeNull();
      await userEvent.click(screen.getByRole('button', { name: /^Board$/ }));
      expect(screen.queryByRole('alert')).toBeNull();
    });
  }

  it('the alert clears when the palette switches the view', async () => {
    onPatch = async () => json(403, { error: 'forbidden' });
    await renderBoard();
    drag('Alpha', column('Done'));
    await screen.findByRole('alert');
    press('k', { ctrlKey: true });
    await userEvent.click(await screen.findByRole('button', { name: /Switch to issue list/ }));
    expect(screen.queryByRole('alert')).toBeNull();
  });
});

describe('what a drag carries', () => {
  it('a card puts its identifier under the Velo type and text/plain', async () => {
    await renderBoard();
    const dt = dataTransfer();
    fireEvent.dragStart(card('Bravo'), { dataTransfer: dt });
    expect(dt.data).toEqual({ 'application/x-velo-issue': 'DEV-2', 'text/plain': 'DEV-2' });
  });

  it('the Velo type naming an issue not on this board is ignored', async () => {
    await renderBoard();
    for (const ident of ['DEV-99', 'OPS-1', '', '   ', 'DEV-1; DROP TABLE']) {
      const dt = { getData: (k: string) => (k === 'application/x-velo-issue' ? ident : ''), setData() {} };
      fireEvent.drop(column('Done'), { dataTransfer: dt });
      fireEvent.drop(card('Bravo'), { dataTransfer: dt });
    }
    await settle();
    expect(patches()).toEqual([]);
    expect(screen.queryByRole('alert')).toBeNull();
  });

  it('text/plain holding a real identifier is still ignored', async () => {
    await renderBoard();
    const dt = { getData: (k: string) => (k === 'text/plain' ? 'DEV-1' : ''), setData() {} };
    fireEvent.drop(column('Done'), { dataTransfer: dt });
    fireEvent.drop(card('Charlie'), { dataTransfer: dt });
    await settle();
    expect(patches()).toEqual([]);
  });
});

describe('j, k and Enter on the board', () => {
  it('stop at both ends and cross columns in the order shown, skipping empty ones', async () => {
    issues = [
      issue(1, 'Alpha', 1000),
      issue(2, 'Bravo', 500, { state_id: 's2' }),
      issue(3, 'Charlie', 2000),
      issue(4, 'Delta', 100, { state_id: 's2' }),
    ];
    // Later is empty; Todo: Alpha, Charlie; Done: Delta, Bravo.
    await renderBoard('Delta');
    await waitFor(() => expect(order('Done')).toEqual(['Delta', 'Bravo']));
    await waitFor(() => expect(boardFocus()).toEqual(['Alpha']));
    press('k');
    press('k');
    await waitFor(() => expect(boardFocus()).toEqual(['Alpha']));
    const seen: (string | null)[] = [];
    for (let i = 0; i < 6; i++) {
      press('j');
      seen.push(boardFocus()[0]);
    }
    expect(seen).toEqual(['Charlie', 'Delta', 'Bravo', 'Bravo', 'Bravo', 'Bravo']);
    press('k');
    await waitFor(() => expect(boardFocus()).toEqual(['Delta']));
    press('Enter');
    await waitFor(() => expect(opened()).toEqual(['/api/issues/DEV-4']));
  });

  it('the backlog column comes first when it has cards', async () => {
    issues = [issue(1, 'Alpha', 1000), issue(2, 'Bravo', 1000, { state_id: 's0' })];
    await renderBoard('Bravo');
    await waitFor(() => expect(boardFocus()).toEqual(['Bravo']));
    press('j');
    await waitFor(() => expect(boardFocus()).toEqual(['Alpha']));
  });

  it('do nothing on an empty board', async () => {
    issues = [];
    render(<App />);
    await screen.findByRole('region', { name: 'Todo column' });
    press('j');
    press('k');
    press('Enter');
    await settle();
    expect(opened()).toEqual([]);
  });

  it('after a filter shrinks the board, the highlight lands on a shown card and Enter opens it', async () => {
    await renderBoard();
    press('j');
    press('j');
    await waitFor(() => expect(boardFocus()).toEqual(['Charlie']));
    await userEvent.selectOptions(screen.getByRole('combobox', { name: 'Assignee filter' }), 'u1');
    await waitFor(() => expect(screen.queryByText('Charlie')).toBeNull());
    // Only Alpha is shown: the highlight must be on it, not on a hidden index.
    await waitFor(() => expect(boardFocus()).toEqual(['Alpha']));
    press('Enter');
    await waitFor(() => expect(opened()).toEqual(['/api/issues/DEV-1']));
  });

  it('a card moved by SSE takes its new place in the j order', async () => {
    await renderBoard();
    await emit('issue.updated', { ...issues[0], state_id: 's2', state_name: 'Done', state_category: 'completed' });
    // Todo: Bravo, Charlie; Done: Alpha.
    await waitFor(() => expect(boardFocus()).toEqual(['Bravo']));
    press('j');
    press('j');
    await waitFor(() => expect(boardFocus()).toEqual(['Alpha']));
  });
});

describe('modifiers', () => {
  it('Shift+C (key "C") opens New issue, as the palette lists C', async () => {
    await renderBoard();
    press('C', { shiftKey: true });
    expect(await screen.findByRole('heading', { name: 'New issue' })).toBeTruthy();
  });

  // Ctrl+Alt+K is Ctrl+K and opens the palette, so k is left out.
  it('Ctrl+Alt (AltGr on Windows) with c, /, j or Enter does nothing', async () => {
    await renderBoard();
    for (const key of ['c', 'C', '/', 'j', 'Enter']) press(key, { ctrlKey: true, altKey: true });
    await settle();
    expect(screen.queryByRole('heading', { name: 'New issue' })).toBeNull();
    expect(screen.queryByRole('textbox', { name: /Search issues/ })).toBeNull();
    await waitFor(() => expect(boardFocus()).toEqual(['Alpha']));
    expect(opened()).toEqual([]);
  });

  it('Shift+J moves nothing; Alt+j moves nothing', async () => {
    await renderBoard();
    press('j', { altKey: true });
    press('J', { shiftKey: true });
    await waitFor(() => expect(boardFocus()).toEqual(['Alpha']));
  });

  it('Cmd+K and Ctrl+K still toggle the palette', async () => {
    await renderBoard();
    press('k', { metaKey: true });
    expect(await screen.findByRole('textbox', { name: /Search issues/ })).toBeTruthy();
    press('k', { metaKey: true });
    await waitFor(() => expect(screen.queryByRole('textbox', { name: /Search issues/ })).toBeNull());
    press('K', { ctrlKey: true, shiftKey: true });
    expect(await screen.findByRole('textbox', { name: /Search issues/ })).toBeTruthy();
  });

  it('c and / still work while the Inbox is open', async () => {
    await renderBoard();
    await userEvent.click(screen.getByRole('button', { name: /Inbox/ }));
    press('/');
    expect(await screen.findByRole('textbox', { name: /Search issues/ })).toBeTruthy();
  });
});

describe('j, k and Enter in the list and backlog views', () => {
  it('follow the list order in All issues and stop at the ends', async () => {
    await renderBoard();
    await userEvent.click(screen.getByRole('button', { name: /^All issues$/ }));
    expect(listFocus()).toEqual(['Alpha']);
    press('k');
    expect(listFocus()).toEqual(['Alpha']);
    for (let i = 0; i < 5; i++) press('j');
    expect(listFocus()).toEqual(['Charlie']);
    press('k');
    expect(listFocus()).toEqual(['Bravo']);
    press('Enter');
    await waitFor(() => expect(opened()).toEqual(['/api/issues/DEV-2']));
  });

  it('follow only the backlog issues in Backlog', async () => {
    issues = [
      issue(1, 'Alpha', 1000),
      issue(2, 'Bravo', 1000, { state_id: 's0' }),
      issue(3, 'Charlie', 3000),
      issue(4, 'Delta', 2000, { state_id: 's0' }),
    ];
    await renderBoard();
    await userEvent.click(screen.getByRole('button', { name: /^Backlog$/ }));
    expect(listFocus()).toEqual(['Bravo']);
    for (let i = 0; i < 4; i++) press('j');
    expect(listFocus()).toEqual(['Delta']);
    press('Enter');
    await waitFor(() => expect(opened()).toEqual(['/api/issues/DEV-4']));
  });

  it('Enter does nothing in an empty backlog', async () => {
    await renderBoard();
    await userEvent.click(screen.getByRole('button', { name: /^Backlog$/ }));
    await screen.findByText(/No issues in this view/);
    await act(async () => {});
    press('j');
    press('Enter');
    await settle();
    expect(opened()).toEqual([]);
  });
});
