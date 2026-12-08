// @vitest-environment jsdom
// QA for keyboard access to cards, list rows and the drawer title (keyboard
// part of Known gap 25): Shift+Left/Right moves through every column, with
// held, out-of-order and refused answers, live updates during a move, focus
// that must not be stolen back, modifiers, the list and backlog views, a
// filter, a project switch, and editing the drawer title from the keyboard.
import { act } from 'react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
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
let onPatch: (ident: string, body: Record<string, unknown>) => Promise<Response>;

const json = (status: number, body: unknown) =>
  new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });

// The server stores what it accepts, as the real one does.
const accept = (ident: string, body: Record<string, unknown>) => {
  const cur = issues.find((i) => i.identifier === ident)!;
  const st = stateOf[(body.state_id ?? cur.state_id) as keyof typeof stateOf];
  const saved = { ...cur, ...body, state_name: st.name, state_category: st.category, state_color: st.color } as Issue;
  issues = issues.map((i) => (i.id === saved.id ? saved : i));
  return json(200, saved);
};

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
    const q = url.searchParams.get('q');
    if (!q) return json(200, issues);
    if (q === 'state:todo') return json(200, issues.filter((i) => i.state_id === 's1'));
    return json(200, []);
  }
  const m = path.match(/^\/api\/issues\/(DEV-\d+)$/);
  if (m && method === 'PATCH') {
    if (body && 'title' in body) return accept(m[1], body);
    return onPatch(m[1], body);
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
async function emit(type: string, payload: unknown) {
  await act(async () => {
    es!.onmessage!({ data: JSON.stringify({ type, payload }) } as MessageEvent);
  });
}

beforeEach(() => {
  issues = [
    issue(1, 'Alpha', 1000, { state_id: 's0' }),
    issue(2, 'Bravo', 1000),
    issue(3, 'Charlie', 2000),
    issue(4, 'Delta', 1000, { state_id: 's2' }),
  ];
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

async function renderBoard() {
  render(<App />);
  await screen.findByText('Delta');
  await act(async () => {});
}

const card = (title: string) => screen.getByText(title).closest('[data-issue-id]') as HTMLElement;
const column = (name: string) => screen.getByRole('region', { name: `${name} column` });
const order = (col: string) =>
  Array.from(column(col).querySelectorAll('[data-issue-id] .t-body')).map((el) => el.textContent);
const patches = () => calls.filter((c) => c.method === 'PATCH' && c.url.startsWith('/api/issues/'));
const opened = () =>
  calls.filter((c) => c.method === 'GET' && /^\/api\/issues\/DEV-\d+\?detail=1/.test(c.url)).map((c) => c.url.split('?')[0]);
const note = () => document.querySelector('[aria-live="polite"]')?.textContent ?? null;
// A key pressed where focus is, as a browser sends it.
const press = (key: string, mods: Partial<KeyboardEventInit> = {}) =>
  fireEvent.keyDown(document.activeElement ?? document.body, { key, ...mods });
const right = () => press('ArrowRight', { shiftKey: true });
const left = () => press('ArrowLeft', { shiftKey: true });
const settle = () => act(() => new Promise((r) => setTimeout(r, 30)));
const focusCard = (title: string) => act(() => card(title).focus());
const focused = () => (document.activeElement as HTMLElement | null)?.getAttribute('aria-label') ?? document.activeElement?.tagName;

describe('Shift+Arrow through every column', () => {
  it('rapid Shift+Right carries a card from the first column to the last, one PATCH per step', async () => {
    await renderBoard();
    await focusCard('Alpha');
    right();
    right();
    right(); // already in the last column: nothing
    await waitFor(() => expect(order('Done')).toEqual(['Delta', 'Alpha']));
    await settle();
    expect(patches().map((c) => (c.body as { state_id: string }).state_id)).toEqual(['s1', 's2']);
    expect(document.activeElement).toBe(card('Alpha'));
    expect(note()).toBe('DEV-1 moved to Done.');
    left();
    left();
    left(); // first column: nothing
    await waitFor(() => expect(order('Later')).toEqual(['Alpha']));
    await settle();
    expect(patches()).toHaveLength(4);
    expect(document.activeElement).toBe(card('Alpha'));
    expect(note()).toBe('DEV-1 moved to Later.');
  });

  it('a moved card lands at the bottom of the column, below the cards there', async () => {
    await renderBoard();
    await focusCard('Bravo');
    right();
    await waitFor(() => expect(order('Done')).toEqual(['Delta', 'Bravo']));
    expect(patches()[0].body).toEqual({ state_id: 's2', position: 2000 });
  });

  it('the highlight follows the moved card, and j/k continue from its new place', async () => {
    await renderBoard();
    await focusCard('Bravo');
    right();
    await waitFor(() => expect(document.activeElement).toBe(card('Bravo')));
    await waitFor(() => expect(card('Bravo').classList.contains('bg-raised')).toBe(true));
    // Order now: Alpha, Charlie, Delta, Bravo.
    press('k');
    await waitFor(() => expect(document.activeElement).toBe(card('Delta')));
    press('j');
    await waitFor(() => expect(document.activeElement).toBe(card('Bravo')));
    press('j'); // last card: stays
    expect(document.activeElement).toBe(card('Bravo'));
  });

  it('keys are default-prevented so the page neither scrolls nor selects text', async () => {
    await renderBoard();
    await focusCard('Charlie');
    expect(fireEvent.keyDown(card('Charlie'), { key: 'ArrowRight', shiftKey: true })).toBe(false);
    await waitFor(() => expect(order('Done')).toContain('Charlie'));
    await focusCard('Bravo');
    expect(fireEvent.keyDown(card('Bravo'), { key: ' ' })).toBe(false);
  });
});

describe('held and out-of-order answers', () => {
  for (const secondFirst of [false, true]) {
    it(`two keyboard moves answered ${secondFirst ? 'last first' : 'in order'}: the card ends in Done, focused, announced once`, async () => {
      holdPatches();
      await renderBoard();
      await focusCard('Alpha');
      right();
      await waitFor(() => expect(order('Todo')).toContain('Alpha'));
      right();
      await waitFor(() => expect(order('Done')).toContain('Alpha'));
      expect(held.map((h) => h.body.state_id)).toEqual(['s1', 's2']);
      const [a, b] = held;
      const seen: (string | null)[] = [];
      for (const h of secondFirst ? [b, a] : [a, b]) {
        await answer(h, accept(h.ident, h.body));
        seen.push(note());
      }
      expect(order('Done')).toEqual(['Delta', 'Alpha']);
      expect(document.activeElement).toBe(card('Alpha'));
      expect(seen.filter((s) => s === 'DEV-1 moved to Todo.')).toEqual([]);
      expect(note()).toBe('DEV-1 moved to Done.');
      expect(screen.queryByRole('alert')).toBeNull();
    });
  }

  it('the first move refused after the second was accepted: card stays in Done, focus kept, alert names the earlier move', async () => {
    holdPatches();
    await renderBoard();
    await focusCard('Alpha');
    right();
    right();
    await waitFor(() => expect(held).toHaveLength(2));
    await answer(held[1], accept('DEV-1', held[1].body));
    await answer(held[0], json(409, { error: 'conflict' }));
    expect(order('Done')).toEqual(['Delta', 'Alpha']);
    expect(document.activeElement).toBe(card('Alpha'));
    expect(screen.getByRole('alert').textContent).toMatch(/earlier move of DEV-1/);
    expect(note()).toBe('DEV-1 moved to Done.');
  });

  it('the second move refused after the first was accepted: card goes to Todo, focused, no "moved to Done"', async () => {
    holdPatches();
    await renderBoard();
    await focusCard('Alpha');
    right();
    right();
    await waitFor(() => expect(held).toHaveLength(2));
    await answer(held[0], accept('DEV-1', held[0].body));
    await answer(held[1], json(403, { error: 'forbidden' }));
    await waitFor(() => expect(order('Todo')).toContain('Alpha'));
    expect(order('Done')).toEqual(['Delta']);
    await waitFor(() => expect(document.activeElement).toBe(card('Alpha')));
    expect(note()).not.toMatch(/moved to Done/);
  });

  it('both refused: the card is back in Later with focus', async () => {
    holdPatches();
    await renderBoard();
    await focusCard('Alpha');
    right();
    right();
    await waitFor(() => expect(held).toHaveLength(2));
    await answer(held[1], json(403, { error: 'forbidden' }));
    await answer(held[0], json(403, { error: 'forbidden' }));
    await waitFor(() => expect(order('Later')).toEqual(['Alpha']));
    expect(document.activeElement).toBe(card('Alpha'));
    expect(note()).toBe('');
  });

  it('a network error on a keyboard move puts the card back with focus', async () => {
    holdPatches();
    await renderBoard();
    await focusCard('Bravo');
    right();
    await waitFor(() => expect(held).toHaveLength(1));
    await answer(held[0], new TypeError('Failed to fetch'));
    await waitFor(() => expect(order('Todo')).toEqual(['Bravo', 'Charlie']));
    expect(document.activeElement).toBe(card('Bravo'));
    expect(screen.getByRole('alert').textContent).toMatch(/Could not move DEV-2/);
  });
});

describe('live updates during a keyboard move', () => {
  it('SSE moving the card elsewhere mid-move: focus follows the card, then the accepted answer places it', async () => {
    holdPatches();
    await renderBoard();
    await focusCard('Bravo');
    right();
    await waitFor(() => expect(held).toHaveLength(1));
    await emit('issue.updated', { ...issues[1], state_id: 's0', state_name: 'Later', state_category: 'backlog', position: 9000 });
    await waitFor(() => expect(order('Later')).toContain('Bravo'));
    expect(document.activeElement).toBe(card('Bravo'));
    await answer(held[0], accept('DEV-2', held[0].body));
    await waitFor(() => expect(order('Done')).toContain('Bravo'));
    expect(document.activeElement).toBe(card('Bravo'));
  });

  it('SSE deleting the focused card mid-move: it stays gone, nothing else takes focus', async () => {
    holdPatches();
    await renderBoard();
    await focusCard('Bravo');
    right();
    await waitFor(() => expect(held).toHaveLength(1));
    await emit('issue.deleted', { id: 'i2', identifier: 'DEV-2', project_id: 'p1' });
    await waitFor(() => expect(screen.queryByText('Bravo')).toBeNull());
    await answer(held[0], json(404, { error: 'not found' }));
    await settle();
    expect(screen.queryByText('Bravo')).toBeNull();
    expect([document.body, null]).toContain(document.activeElement);
  });

  it('SSE re-rendering after the user moved on with j does not pull focus back', async () => {
    holdPatches();
    await renderBoard();
    await focusCard('Bravo');
    right();
    await waitFor(() => expect(held).toHaveLength(1));
    press('k'); // back up to another card
    const other = document.activeElement;
    expect(other).not.toBe(card('Bravo'));
    await answer(held[0], json(403, { error: 'forbidden' })); // Bravo remounts in Todo
    await emit('issue.updated', { ...issues[3], title: 'Delta 2' });
    await settle();
    expect(document.activeElement).toBe(other);
  });
});

describe('focus is not stolen back', () => {
  it('typing in the filter box while a move is in flight keeps focus in the box when the move is undone', async () => {
    holdPatches();
    await renderBoard();
    await focusCard('Bravo');
    right();
    await waitFor(() => expect(held).toHaveLength(1));
    const box = screen.getByRole('textbox', { name: 'Filter issues' });
    await userEvent.click(box);
    await userEvent.keyboard('abc');
    await answer(held[0], json(403, { error: 'forbidden' }));
    await settle();
    expect(document.activeElement).toBe(box);
    expect((box as HTMLInputElement).value).toBe('abc');
  });

  it('focusing the filter box with Tab (no pointer) also ends the refocus', async () => {
    holdPatches();
    await renderBoard();
    await focusCard('Bravo');
    right();
    await waitFor(() => expect(held).toHaveLength(1));
    const box = screen.getByRole('textbox', { name: 'Filter issues' });
    act(() => box.focus());
    await answer(held[0], accept('DEV-2', held[0].body));
    await emit('issue.updated', { ...issues[1], state_id: 's0', state_name: 'Later', state_category: 'backlog' });
    await settle();
    expect(document.activeElement).toBe(box);
  });

  it('opening the palette with / after a move keeps focus in the palette when the move answers', async () => {
    holdPatches();
    await renderBoard();
    await focusCard('Bravo');
    right();
    await waitFor(() => expect(held).toHaveLength(1));
    press('/');
    const input = await screen.findByRole('textbox', { name: 'Search issues or run a command' });
    await waitFor(() => expect(document.activeElement).toBe(input));
    await answer(held[0], json(403, { error: 'forbidden' }));
    await settle();
    expect(document.activeElement).toBe(input);
  });

  it('opening New issue with c after a move keeps focus in its form when the move is undone', async () => {
    holdPatches();
    await renderBoard();
    await focusCard('Bravo');
    right();
    await waitFor(() => expect(held).toHaveLength(1));
    press('c');
    await waitFor(() => expect(document.activeElement?.tagName).toBe('INPUT'));
    const input = document.activeElement;
    await answer(held[0], json(403, { error: 'forbidden' }));
    await settle();
    expect(document.activeElement).toBe(input);
  });

  it('a click on blank space after the move is respected by later renders', async () => {
    await renderBoard();
    await focusCard('Bravo');
    right();
    await waitFor(() => expect(note()).toBe('DEV-2 moved to Done.'));
    fireEvent.pointerDown(document.body);
    act(() => (document.activeElement as HTMLElement).blur());
    await emit('issue.updated', { ...issues[1], state_id: 's0', state_name: 'Later', state_category: 'backlog' });
    await settle();
    expect(document.activeElement).toBe(document.body);
  });
});

describe('modifiers and other keys', () => {
  for (const mods of [{ ctrlKey: true }, { altKey: true }, { metaKey: true }]) {
    it(`Shift+Right with ${Object.keys(mods)[0]} moves nothing`, async () => {
      await renderBoard();
      await focusCard('Bravo');
      press('ArrowRight', { shiftKey: true, ...mods });
      press('ArrowLeft', { shiftKey: true, ...mods });
      await settle();
      expect(patches()).toEqual([]);
      expect(order('Todo')).toEqual(['Bravo', 'Charlie']);
    });
  }

  it('plain arrows and Shift+Up/Down move nothing', async () => {
    await renderBoard();
    await focusCard('Bravo');
    for (const key of ['ArrowRight', 'ArrowLeft']) press(key);
    for (const key of ['ArrowUp', 'ArrowDown']) press(key, { shiftKey: true });
    await settle();
    expect(patches()).toEqual([]);
  });

  it('Ctrl+Enter and Alt+Space on a card open nothing', async () => {
    await renderBoard();
    await focusCard('Bravo');
    press('Enter', { ctrlKey: true });
    press(' ', { altKey: true });
    await settle();
    expect(opened()).toEqual([]);
  });
});

describe('list and backlog views', () => {
  for (const [view, title] of [['All issues', 'Bravo'], ['Backlog', 'Alpha']] as const) {
    it(`${view}: Shift+Arrow on a row moves nothing, Space opens it`, async () => {
      await renderBoard();
      await userEvent.click(screen.getByRole('button', { name: new RegExp(`^${view}$`) }));
      const row = await screen.findByRole('button', { name: new RegExp(`DEV-\\d ${title}`) });
      act(() => row.focus());
      press('ArrowRight', { shiftKey: true });
      press('ArrowLeft', { shiftKey: true });
      await settle();
      expect(patches()).toEqual([]);
      press(' ');
      await waitFor(() => expect(opened()).toHaveLength(1));
    });
  }

  it('j/k in the list move real focus to rows', async () => {
    await renderBoard();
    await userEvent.click(screen.getByRole('button', { name: /^All issues$/ }));
    await screen.findByRole('button', { name: /DEV-1 Alpha/ });
    act(() => (document.activeElement as HTMLElement)?.blur());
    press('j');
    await waitFor(() => expect(focused()).toMatch(/^DEV-\d /));
  });
});

describe('the filter box and other fields', () => {
  it('Space and Enter typed in the filter box open no card', async () => {
    await renderBoard();
    await focusCard('Charlie'); // highlight on Charlie
    const box = screen.getByRole('textbox', { name: 'Filter issues' });
    await userEvent.click(box);
    await userEvent.keyboard('a b{Enter}');
    await settle();
    expect(opened()).toEqual([]);
    expect(patches()).toEqual([]);
  });

  it('a filter hiding the moved card: the card leaves, focus is not stolen when the filter is cleared', async () => {
    await renderBoard();
    const box = screen.getByRole('textbox', { name: 'Filter issues' });
    await userEvent.click(box);
    await userEvent.keyboard('state:todo{Enter}');
    await waitFor(() => expect(screen.queryByText('Delta')).toBeNull());
    await focusCard('Bravo');
    right();
    await waitFor(() => expect(note()).toBe('DEV-2 moved to Done.'));
    await waitFor(() => expect(screen.queryByText('Bravo')).toBeNull(), { timeout: 2000 });
    await userEvent.click(box);
    await userEvent.clear(box);
    await userEvent.keyboard('{Enter}');
    await screen.findByText('Bravo');
    await settle();
    expect(document.activeElement).toBe(box);
  });
});

describe('tab order', () => {
  it('cards are in the DOM in the j order, each reachable with Tab', async () => {
    await renderBoard();
    const cards = Array.from(document.querySelectorAll<HTMLElement>('[data-issue-id]'));
    expect(cards.map((c) => c.getAttribute('aria-label'))).toEqual(['DEV-1 Alpha', 'DEV-2 Bravo', 'DEV-3 Charlie', 'DEV-4 Delta']);
    expect(cards.every((c) => c.tabIndex === 0)).toBe(true);
    act(() => cards[0].focus());
    await userEvent.tab();
    expect(document.activeElement?.getAttribute('aria-label')).not.toBe('DEV-1 Alpha');
    // Tab from Alpha reaches the next column's "New issue" button or Bravo; Bravo is reached eventually.
    for (let i = 0; i < 5 && document.activeElement !== cards[1]; i++) await userEvent.tab();
    expect(document.activeElement).toBe(cards[1]);
  });

  it('a card focused with Tab is the one Enter on the window would open (highlight follows focus)', async () => {
    await renderBoard();
    await focusCard('Charlie');
    expect(card('Charlie').classList.contains('bg-raised')).toBe(true);
    expect(card('Alpha').classList.contains('bg-raised')).toBe(false);
  });
});

describe('project switch during a keyboard move', () => {
  it('an accepted answer arriving in another project announces nothing there', async () => {
    holdPatches();
    await renderBoard();
    await focusCard('Bravo');
    right();
    await waitFor(() => expect(held).toHaveLength(1));
    await userEvent.click(screen.getByRole('button', { name: /^OPS/ }));
    await waitFor(() => expect(screen.queryByText('Delta')).toBeNull());
    await answer(held[0], accept('DEV-2', held[0].body));
    await settle();
    expect(note()).toBe('');
    expect(screen.queryByRole('alert')).toBeNull();
  });

  it('a refused answer arriving in another project shows nothing there, and focus is not pulled anywhere', async () => {
    holdPatches();
    await renderBoard();
    await focusCard('Bravo');
    right();
    await waitFor(() => expect(held).toHaveLength(1));
    await userEvent.click(screen.getByRole('button', { name: /^OPS/ }));
    await waitFor(() => expect(screen.queryByText('Delta')).toBeNull());
    const was = document.activeElement;
    await answer(held[0], json(403, { error: 'forbidden' }));
    await settle();
    expect(screen.queryByRole('alert')).toBeNull();
    expect(document.activeElement).toBe(was);
  });
});

describe('drawer title from the keyboard', () => {
  async function openDrawer(title: string) {
    await focusCard(title);
    press('Enter');
    return screen.findByRole('button', { name: `Edit title: ${title}` });
  }

  it('is a button inside the heading', async () => {
    await renderBoard();
    const edit = await openDrawer('Bravo');
    expect(edit.closest('h2')).not.toBeNull();
    expect(screen.getByRole('heading', { name: /Bravo/ })).toBeTruthy();
  });

  it('Space starts editing; Escape cancels without saving and keeps the drawer open', async () => {
    await renderBoard();
    const edit = await openDrawer('Bravo');
    act(() => edit.focus());
    await userEvent.keyboard(' ');
    const input = await screen.findByRole('textbox', { name: 'Title' });
    expect(document.activeElement).toBe(input);
    await userEvent.keyboard('{Control>}a{/Control}Changed{Escape}');
    await settle();
    expect(calls.filter((c) => c.method === 'PATCH')).toEqual([]);
    expect(screen.getByRole('button', { name: 'Edit title: Bravo' })).toBeTruthy();
  });

  it('Escape in the title editor returns focus to the title button', async () => {
    await renderBoard();
    const edit = await openDrawer('Bravo');
    act(() => edit.focus());
    await userEvent.keyboard('{Enter}');
    await screen.findByRole('textbox', { name: 'Title' });
    await userEvent.keyboard('{Escape}');
    const back = await screen.findByRole('button', { name: 'Edit title: Bravo' });
    expect(document.activeElement).toBe(back);
  });

  it('Enter saves the new title; the button is renamed and gets focus back', async () => {
    await renderBoard();
    const edit = await openDrawer('Bravo');
    act(() => edit.focus());
    await userEvent.keyboard('{Enter}');
    const input = await screen.findByRole('textbox', { name: 'Title' });
    await userEvent.clear(input);
    await userEvent.keyboard('Bravo 2{Enter}');
    const renamed = await screen.findByRole('button', { name: 'Edit title: Bravo 2' });
    expect(calls.filter((c) => c.method === 'PATCH').map((c) => c.body)).toEqual([{ title: 'Bravo 2' }]);
    expect(document.activeElement).toBe(renamed);
  });

  it('card keys stay off while editing the title (Space typed in the title is text)', async () => {
    await renderBoard();
    const edit = await openDrawer('Bravo');
    act(() => edit.focus());
    await userEvent.keyboard('{Enter}');
    await screen.findByRole('textbox', { name: 'Title' });
    await userEvent.keyboard(' x');
    expect((screen.getByRole('textbox', { name: 'Title' }) as HTMLInputElement).value).toBe('Bravo x');
    expect(opened()).toEqual(['/api/issues/DEV-2']);
  });
});
