// @vitest-environment jsdom
// Interactive tests of the whole app against a fake API (#3): board drag and
// drop, keyboard shortcuts, the issue drawer and the query filter.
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
}

const loads = (key: string) => calls.filter((c) => c.method === 'GET' && c.url === `/api/issues?project=${key}&summary=1`).length;

// #39: the workspace loads once at start and once per project switch.
describe('workspace loading', () => {
  it('loads the issues once at start', async () => {
    await renderBoard();
    await new Promise((r) => setTimeout(r, 200)); // time for a stray second load
    expect(loads('DEV')).toBe(1);
  });

  it('loads the issues once when switching project, and not the old project again', async () => {
    await renderBoard();
    await userEvent.click(screen.getByRole('button', { name: /OPS/ }));
    await waitFor(() => expect(screen.queryByText('Charlie')).toBeNull());
    await new Promise((r) => setTimeout(r, 200)); // time for a stray second load
    expect(loads('OPS')).toBe(1);
    expect(loads('DEV')).toBe(1);
  });
});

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

describe('board drag and drop', () => {
  it('a card dropped on the card below takes its place', async () => {
    await renderBoard();
    drag('Alpha', card('Bravo'));
    await waitFor(() => expect(patches()).toHaveLength(1));
    expect(patches()[0]).toMatchObject({ url: '/api/issues/DEV-1', body: { state_id: 's1', position: 2500 } });
    await waitFor(() => expect(order('Todo')).toEqual(['Bravo', 'Alpha', 'Charlie']));
  });

  it('a card dropped on a card above takes its place', async () => {
    await renderBoard();
    drag('Charlie', card('Alpha'));
    await waitFor(() => expect(patches()).toHaveLength(1));
    expect(patches()[0]).toMatchObject({ url: '/api/issues/DEV-3', body: { position: 500 } });
    await waitFor(() => expect(order('Todo')).toEqual(['Charlie', 'Alpha', 'Bravo']));
  });

  it('drops a card on another column at its end, in that state', async () => {
    await renderBoard();
    drag('Bravo', screen.getByRole('region', { name: 'Done column' }));
    await waitFor(() => expect(patches()).toHaveLength(1));
    expect(patches()[0]).toMatchObject({ url: '/api/issues/DEV-2', body: { state_id: 's2', position: 1000 } });
    await waitFor(() => expect(order('Done')).toEqual(['Bravo']));
    expect(order('Todo')).toEqual(['Alpha', 'Charlie']);
  });
});

describe('keyboard shortcuts', () => {
  it('C opens the new issue form', async () => {
    await renderBoard();
    await userEvent.keyboard('c');
    expect(await screen.findByPlaceholderText('Issue title...')).toBeTruthy();
  });

  it('Ctrl+K opens the command palette', async () => {
    await renderBoard();
    await userEvent.keyboard('{Control>}k{/Control}');
    expect(await screen.findByPlaceholderText(/Search issues/)).toBeTruthy();
  });

  it('J and K move the focus and Enter opens that issue in the drawer', async () => {
    await renderBoard();
    await userEvent.keyboard('jjk{Enter}'); // down, down, up: the second issue
    await waitFor(() => expect(calls.some((c) => c.url === '/api/issues/DEV-2?detail=1')).toBe(true));
    // The drawer shows it: its title appears a second time, beside the card.
    await waitFor(() => expect(screen.getAllByText('Bravo').length).toBeGreaterThan(1));
  });

  it('typing in the filter box is not a shortcut', async () => {
    await renderBoard();
    await userEvent.type(screen.getByLabelText('Filter issues'), 'c');
    expect(screen.queryByPlaceholderText('Issue title...')).toBeNull();
  });
});

// Ticking a checklist item must not send the whole description back: an edit
// made meanwhile by someone else (an agent through the CLI) would be lost.
describe('issue drawer checklist', () => {
  it('ticks an item through the checklist endpoint, not a description PATCH', async () => {
    issues[1] = { ...issues[1], description: '- [ ] write tests\n- [ ] deploy' };
    await renderBoard();
    await userEvent.keyboard('j{Enter}'); // the second issue
    await userEvent.click(await screen.findByRole('checkbox', { name: 'deploy' }));
    await waitFor(() =>
      expect(calls.find((c) => c.method === 'POST' && c.url === '/api/issues/DEV-2/checklist')?.body).toEqual({
        index: 2,
        expect: 'deploy',
        checked: true,
      })
    );
    expect(patches()).toEqual([]);
  });

  it('shows the error and reloads the issue when the item is gone on the server', async () => {
    issues[1] = { ...issues[1], description: '- [ ] write tests\n- [ ] deploy' };
    await renderBoard();
    await userEvent.keyboard('j{Enter}'); // the second issue
    const box = await screen.findByRole('checkbox', { name: 'deploy' });
    issues[1] = { ...issues[1], description: '- [ ] write tests' }; // an agent removed it meanwhile
    await userEvent.click(box);
    expect(await screen.findByText(/no checklist item matches/)).toBeTruthy();
    await waitFor(() => expect(screen.queryByRole('checkbox', { name: 'deploy' })).toBeNull());
  });
});

describe('query filter', () => {
  it('shows only the matching issues, and all again when cleared', async () => {
    await renderBoard();
    const box = screen.getByLabelText('Filter issues');
    await userEvent.type(box, 'assignee:me{Enter}');
    await waitFor(() => expect(screen.queryByText('Bravo')).toBeNull());
    expect(screen.getByText('Alpha')).toBeTruthy();
    expect(calls.some((c) => c.url === '/api/issues?project=DEV&q=assignee%3Ame&summary=1')).toBe(true);
    await userEvent.type(box, '{Escape}');
    expect(await screen.findByText('Bravo')).toBeTruthy();
  });

  it("shows the server's syntax error and does not filter", async () => {
    await renderBoard();
    await userEvent.type(screen.getByLabelText('Filter issues'), 'bad:x{Enter}');
    expect(await screen.findByText('unknown filter "bad:"')).toBeTruthy();
    expect(screen.getByText('Bravo')).toBeTruthy();
    expect(screen.getByLabelText('Filter issues').getAttribute('aria-invalid')).toBe('true');
  });

  it('saves the applied query under a name', async () => {
    vi.spyOn(window, 'prompt').mockReturnValue('Mine');
    await renderBoard();
    await userEvent.type(screen.getByLabelText('Filter issues'), 'assignee:me{Enter}');
    await userEvent.click(await screen.findByTitle('Save this filter'));
    await waitFor(() =>
      expect(calls.find((c) => c.method === 'POST' && c.url === '/api/filters')?.body).toEqual({ name: 'Mine', query: 'assignee:me' })
    );
  });
});

// The sidebar's System / Light / Dark buttons set the page theme and keep it
// for the next visit; System follows the OS.
describe('theme', () => {
  afterEach(() => {
    localStorage.clear();
    document.documentElement.classList.remove('dark');
  });

  it('switches between System, Light and Dark and remembers the choice', async () => {
    vi.stubGlobal('matchMedia', (q: string) => ({
      matches: q === '(prefers-color-scheme: dark)',
      addEventListener: () => {},
      removeEventListener: () => {},
    }));
    await renderBoard();
    const html = document.documentElement;
    expect(screen.getByRole('button', { name: 'System theme' }).getAttribute('aria-pressed')).toBe('true');
    expect(html.classList.contains('dark')).toBe(true); // the OS is dark

    await userEvent.click(screen.getByRole('button', { name: 'Light theme' }));
    expect(html.classList.contains('dark')).toBe(false);
    expect(localStorage.getItem('velo-theme')).toBe('light');
    expect(screen.getByRole('button', { name: 'Light theme' }).getAttribute('aria-pressed')).toBe('true');

    await userEvent.click(screen.getByRole('button', { name: 'Dark theme' }));
    expect(html.classList.contains('dark')).toBe(true);
    expect(localStorage.getItem('velo-theme')).toBe('dark');

    cleanup();
    await renderBoard();
    expect(screen.getByRole('button', { name: 'Dark theme' }).getAttribute('aria-pressed')).toBe('true');
  });

  it('System follows the OS while the page is open, until another theme is picked', async () => {
    let osDark = false;
    const listeners = new Set<() => void>();
    vi.stubGlobal('matchMedia', () => ({
      get matches() {
        return osDark;
      },
      addEventListener: (_: string, f: () => void) => listeners.add(f),
      removeEventListener: (_: string, f: () => void) => listeners.delete(f),
    }));
    await renderBoard();
    const html = document.documentElement;
    expect(html.classList.contains('dark')).toBe(false);
    osDark = true;
    listeners.forEach((f) => f());
    expect(html.classList.contains('dark')).toBe(true);

    await userEvent.click(screen.getByRole('button', { name: 'Light theme' }));
    expect(listeners.size).toBe(0);
    expect(html.classList.contains('dark')).toBe(false);
  });

  it('the command palette action cycles System, Light and Dark', async () => {
    await renderBoard();
    const next = async () => {
      await userEvent.keyboard('{Control>}k{/Control}');
      await userEvent.click(await screen.findByRole('button', { name: /Next Theme/ }));
    };
    await next();
    expect(localStorage.getItem('velo-theme')).toBe('light');
    await next();
    expect(localStorage.getItem('velo-theme')).toBe('dark');
    await next();
    expect(localStorage.getItem('velo-theme')).toBeNull();
    expect(screen.getByRole('button', { name: 'System theme' }).getAttribute('aria-pressed')).toBe('true');
  });
});

// QA (fix/checklist-toggle-atomic): attacks on the drawer's checklist call.
describe('issue drawer checklist QA', () => {
  // The server's rule (internal/db/checklist.go): by index (refused when the
  // item there no longer has the expected text), else exact text first
  // (ignoring case), else a unique substring.
  function serverTick(desc: string, body: { item?: string; index?: number; expect?: string; checked: boolean }) {
    const lines = desc.split('\n');
    const items = lines.flatMap((ln, i) => {
      const m = ln.match(/^(\s*[-*]\s+)\[([ xX])\](.*)$/);
      return m ? [{ i, text: m[3].trim() }] : [];
    });
    let pick: { i: number; text: string } | undefined;
    if (body.index) {
      pick = items[body.index - 1];
      if (pick && body.expect && pick.text.toLowerCase() !== body.expect.toLowerCase()) pick = undefined;
    } else {
      const want = (body.item ?? '').trim().toLowerCase();
      const exact = items.filter((it) => it.text.toLowerCase() === want);
      const partial = items.filter((it) => it.text.toLowerCase() !== want && it.text.toLowerCase().includes(want));
      const matches = exact.length ? exact : partial;
      if (matches.length === 1) pick = matches[0];
    }
    if (!pick) return null;
    lines[pick.i] = lines[pick.i].replace(/\[[ xX]\]/, body.checked ? '[x]' : '[ ]');
    return lines.join('\n');
  }

  it('does not tick a different item when the clicked one was removed meanwhile', async () => {
    issues[1] = { ...issues[1], description: '- [ ] deploy\n- [ ] deploy docs' };
    vi.stubGlobal(
      'fetch',
      vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
        const url = new URL(String(input), 'http://velo.test');
        if (url.pathname === '/api/issues/DEV-2/checklist' && init?.method === 'POST') {
          const body = JSON.parse(String(init.body));
          calls.push({ method: 'POST', url: url.pathname, body });
          const next = serverTick(issues[1].description, body);
          if (next === null) return json(400, { error: 'validation error: no checklist item matches' });
          issues[1] = { ...issues[1], description: next };
          return json(200, issues[1]);
        }
        return fakeFetch(input, init);
      })
    );
    await renderBoard();
    await userEvent.keyboard('j{Enter}');
    const box = await screen.findByRole('checkbox', { name: 'deploy' });
    issues[1] = { ...issues[1], description: '- [ ] deploy docs' }; // an agent removed "deploy" meanwhile
    await userEvent.click(box);
    await waitFor(() => expect(calls.some((c) => c.url === '/api/issues/DEV-2/checklist')).toBe(true));
    await new Promise((r) => setTimeout(r, 50));
    // SPEC: "show the server's error and reload if the item is gone". The user
    // ticked "deploy"; "deploy docs" must not be ticked in its place.
    expect(issues[1].description).toBe('- [ ] deploy docs');
  });

  it('a slow failing tick does not pull the old issue back into the drawer after switching', async () => {
    issues[1] = { ...issues[1], description: '- [ ] deploy' };
    issues[2] = { ...issues[2], description: '- [ ] charlie task' };
    let release: () => void = () => {};
    const gate = new Promise<void>((r) => (release = r));
    vi.stubGlobal(
      'fetch',
      vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
        const url = new URL(String(input), 'http://velo.test');
        if (url.pathname === '/api/issues/DEV-2/checklist') {
          calls.push({ method: 'POST', url: url.pathname });
          await gate;
          return json(400, { error: 'validation error: no checklist item matches "deploy"' });
        }
        return fakeFetch(input, init);
      })
    );
    await renderBoard();
    await userEvent.keyboard('j{Enter}'); // Bravo
    await userEvent.click(await screen.findByRole('checkbox', { name: 'deploy' }));
    await waitFor(() => expect(calls.some((c) => c.url === '/api/issues/DEV-2/checklist')).toBe(true));
    fireEvent.click(card('Charlie')); // open another issue while the tick is in flight
    await screen.findByRole('checkbox', { name: 'charlie task' });
    release();
    await new Promise((r) => setTimeout(r, 100));
    expect(screen.queryByText(/no checklist item matches/)).toBeNull();
    expect(screen.queryByRole('checkbox', { name: 'deploy' })).toBeNull();
    expect(screen.getByRole('checkbox', { name: 'charlie task' })).toBeTruthy();
  });

  it("the reload after a failed tick does not pull the old issue back after switching", async () => {
    issues[1] = { ...issues[1], description: '- [ ] deploy' };
    issues[2] = { ...issues[2], description: '- [ ] charlie task' };
    let release: () => void = () => {};
    const gate = new Promise<void>((r) => (release = r));
    let failed = false;
    vi.stubGlobal(
      'fetch',
      vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
        const url = new URL(String(input), 'http://velo.test');
        if (url.pathname === '/api/issues/DEV-2/checklist') {
          failed = true;
          return json(400, { error: 'validation error: item 1 is now "x"' });
        }
        if (failed && url.pathname === '/api/issues/DEV-2' && url.searchParams.get('detail')) await gate; // the reload is slow
        return fakeFetch(input, init);
      })
    );
    await renderBoard();
    await userEvent.keyboard('j{Enter}');
    await userEvent.click(await screen.findByRole('checkbox', { name: 'deploy' }));
    await screen.findByText(/item 1 is now/);
    fireEvent.click(card('Charlie')); // open another issue while the reload is in flight
    await screen.findByRole('checkbox', { name: 'charlie task' });
    release();
    await new Promise((r) => setTimeout(r, 100));
    expect(screen.queryByRole('checkbox', { name: 'deploy' })).toBeNull();
    expect(screen.getByRole('checkbox', { name: 'charlie task' })).toBeTruthy();
  });

  it('a slow successful tick does not pull the old issue back into the drawer after switching', async () => {
    issues[1] = { ...issues[1], description: '- [ ] deploy' };
    issues[2] = { ...issues[2], description: '- [ ] charlie task' };
    let release: () => void = () => {};
    const gate = new Promise<void>((r) => (release = r));
    vi.stubGlobal(
      'fetch',
      vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
        const url = new URL(String(input), 'http://velo.test');
        if (url.pathname === '/api/issues/DEV-2/checklist') {
          calls.push({ method: 'POST', url: url.pathname });
          await gate;
          return json(200, { ...issues[1], description: '- [x] deploy' });
        }
        return fakeFetch(input, init);
      })
    );
    await renderBoard();
    await userEvent.keyboard('j{Enter}');
    await userEvent.click(await screen.findByRole('checkbox', { name: 'deploy' }));
    await waitFor(() => expect(calls.some((c) => c.url === '/api/issues/DEV-2/checklist')).toBe(true));
    fireEvent.click(card('Charlie'));
    await screen.findByRole('checkbox', { name: 'charlie task' });
    release();
    await new Promise((r) => setTimeout(r, 100));
    expect(screen.queryByRole('checkbox', { name: 'deploy' })).toBeNull();
    expect(screen.getByRole('checkbox', { name: 'charlie task' })).toBeTruthy();
  });
});

// QA round 2: the {index, expect} design and the late-reply guard.
describe('issue drawer checklist QA 2', () => {
  it('a slow tick reply does not overwrite Markdown the user started typing meanwhile', async () => {
    issues[1] = { ...issues[1], description: '- [ ] deploy' };
    let release: () => void = () => {};
    const gate = new Promise<void>((r) => (release = r));
    vi.stubGlobal(
      'fetch',
      vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
        const url = new URL(String(input), 'http://velo.test');
        if (url.pathname === '/api/issues/DEV-2/checklist') {
          calls.push({ method: 'POST', url: url.pathname });
          await gate;
          return json(200, { ...issues[1], description: '- [x] deploy' });
        }
        return fakeFetch(input, init);
      })
    );
    await renderBoard();
    await userEvent.keyboard('j{Enter}');
    await userEvent.click(await screen.findByRole('checkbox', { name: 'deploy' }));
    await userEvent.click(screen.getByRole('button', { name: 'Edit Markdown' }));
    const box = screen.getByDisplayValue('- [ ] deploy') as HTMLTextAreaElement;
    await userEvent.type(box, '\nnew line');
    release();
    await new Promise((r) => setTimeout(r, 100));
    // The SSE refresh keeps a draft being edited (!editingDesc); the tick reply should too.
    expect(box.value).toContain('new line');
  });

  it('a live event for the previous issue does not pull it back after switching', async () => {
    issues[1] = { ...issues[1], description: '- [ ] deploy' };
    issues[2] = { ...issues[2], description: '- [ ] charlie task' };
    let es: { onmessage: ((e: MessageEvent) => void) | null } | null = null;
    vi.stubGlobal(
      'EventSource',
      class {
        onmessage: ((e: MessageEvent) => void) | null = null;
        onerror: (() => void) | null = null;
        constructor() {
          es = this; // eslint-disable-line @typescript-eslint/no-this-alias
        }
        addEventListener() {}
        close() {}
      }
    );
    let releaseDev3: () => void = () => {};
    const gateDev3 = new Promise<void>((r) => (releaseDev3 = r));
    let releaseDev2: () => void = () => {};
    const gateDev2 = new Promise<void>((r) => (releaseDev2 = r));
    let dev2Loads = 0;
    vi.stubGlobal(
      'fetch',
      vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
        const url = new URL(String(input), 'http://velo.test');
        if (url.pathname === '/api/issues/DEV-3' && url.searchParams.get('detail')) await gateDev3;
        if (url.pathname === '/api/issues/DEV-2' && url.searchParams.get('detail') && ++dev2Loads > 1) await gateDev2;
        return fakeFetch(input, init);
      })
    );
    await renderBoard();
    await userEvent.keyboard('j{Enter}');
    await screen.findByRole('checkbox', { name: 'deploy' });
    fireEvent.click(card('Charlie')); // DEV-3 detail still loading
    // The tick made before switching comes back as a live event for DEV-2.
    es!.onmessage!({ data: JSON.stringify({ type: 'issue.updated', project_id: 'p1', payload: issues[1] }) } as MessageEvent);
    await new Promise((r) => setTimeout(r, 50));
    releaseDev3();
    await screen.findByRole('checkbox', { name: 'charlie task' });
    releaseDev2();
    await new Promise((r) => setTimeout(r, 100));
    expect(screen.queryByRole('checkbox', { name: 'deploy' })).toBeNull();
    expect(screen.getByRole('checkbox', { name: 'charlie task' })).toBeTruthy();
  });
});

// QA round 3: editingDescRef must not keep the previous issue's draft.
describe('issue drawer checklist QA 3', () => {
  it('switching issues while editing Markdown loads the new issue into the editor', async () => {
    issues[1] = { ...issues[1], description: '- [ ] deploy' };
    issues[2] = { ...issues[2], description: '- [ ] charlie task' };
    await renderBoard();
    await userEvent.keyboard('j{Enter}');
    await screen.findByRole('checkbox', { name: 'deploy' });
    await userEvent.click(screen.getByRole('button', { name: 'Edit Markdown' }));
    await userEvent.type(screen.getByDisplayValue('- [ ] deploy'), ' typed');
    fireEvent.click(card('Charlie'));
    await screen.findByRole('checkbox', { name: 'charlie task' });
    await userEvent.click(screen.getByRole('button', { name: 'Edit Markdown' }));
    expect(screen.getByDisplayValue('- [ ] charlie task')).toBeTruthy();
  });

  it('a live event for the open issue still refreshes the drawer', async () => {
    issues[1] = { ...issues[1], description: '- [ ] deploy' };
    let es: { onmessage: ((e: MessageEvent) => void) | null } | null = null;
    vi.stubGlobal(
      'EventSource',
      class {
        onmessage: ((e: MessageEvent) => void) | null = null;
        constructor() {
          es = this; // eslint-disable-line @typescript-eslint/no-this-alias
        }
        addEventListener() {}
        close() {}
      }
    );
    await renderBoard();
    await userEvent.keyboard('j{Enter}');
    await screen.findByRole('checkbox', { name: 'deploy' });
    issues[1] = { ...issues[1], description: '- [ ] deploy\n- [ ] added by agent' };
    es!.onmessage!({ data: JSON.stringify({ type: 'issue.updated', project_id: 'p1', payload: issues[1] }) } as MessageEvent);
    expect(await screen.findByRole('checkbox', { name: 'added by agent' })).toBeTruthy();
  });
});
