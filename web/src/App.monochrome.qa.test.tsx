// @vitest-environment jsdom
// QA for the monochrome redesign: the rules the restyle must keep, checked on
// the rendered DOM of the whole app against a fake API (same shape as
// App.ui.test.tsx): state glyph + text label everywhere, dim finished/blocked
// titles, no hue in any class or inline style, one inverted primary per
// screen, keyboard use, accessible names, overdue in words, copy feedback,
// auth errors and the theme switch.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { App } from './App';
import type { Cycle, Issue, Label } from './api';

const me = { id: 'u1', email: 'me@velo.dev', name: 'Me', role: 'admin', created_at: '' };
const bob = { id: 'u2', email: 'bob@velo.dev', name: 'Bob', role: 'member', created_at: '' };
const gone = { id: 'u3', email: 'gone@velo.dev', name: 'Gone', role: 'member', created_at: '', disabled_at: '2026-01-01' };
const project = { id: 'p1', key: 'DEV', name: 'Dev', description: '', issue_seq: 9, issue_count: 9, open_issue_count: 5, created_at: '' };

// Every state category, each with a loud color that must never reach the DOM.
const st = (id: string, name: string, category: string, color: string, position: number) => ({
  id, project_id: 'p1', name, category, color, position,
});
const states = [
  st('sB', 'Backlog', 'backlog', '#ff00ff', 1),
  st('sT', 'Todo', 'unstarted', '#00ff00', 2),
  st('sP', 'In Progress', 'started', '#ffaa00', 3),
  st('sR', 'In Review', 'started', '#0000ff', 4),
  st('sD', 'Done', 'completed', '#00aa00', 5),
  st('sC', 'Canceled', 'canceled', '#ff0000', 6),
];
const bug: Label = { id: 'l1', project_id: 'p1', name: 'bug', color: '#e11d48' };
const cycles: Cycle[] = [
  { id: 'c1', project_id: 'p1', name: 'Sprint A', description: '', start_date: '2026-01-01', end_date: '2026-01-14', status: 'active', issue_count: 4, completed_count: 1, created_at: '' },
  { id: 'c2', project_id: 'p1', name: 'Sprint B', description: '', start_date: '', end_date: '', status: 'completed', issue_count: 2, completed_count: 2, created_at: '' },
  { id: 'c3', project_id: 'p1', name: 'Sprint C', description: '', start_date: '', end_date: '', status: 'upcoming', issue_count: 0, completed_count: 0, created_at: '' },
];

const mk = (n: number, title: string, stateId: string, extra: Partial<Issue> = {}): Issue => {
  const s = states.find((x) => x.id === stateId)!;
  return {
    id: `i${n}`, project_id: 'p1', project_key: 'DEV', number: n, identifier: `DEV-${n}`, title, description: '',
    state_id: s.id, state_name: s.name, state_category: s.category, state_color: s.color, priority: 0,
    creator_id: 'u1', creator_name: 'Me', position: n * 1000, labels: [], sub_issue_count: 0, sub_issue_done_count: 0,
    comment_count: 0, blocked_by_count: 0, created_at: '', updated_at: '', ...extra,
  } as Issue;
};

// title, state, expected glyph and label on the board, faded or not.
const cases: { n: number; title: string; state: string; glyph: string; label: string; faded: boolean; extra?: Partial<Issue> }[] = [
  { n: 1, title: 'Bk item', state: 'sB', glyph: 'not-started', label: 'Backlog', faded: false },
  { n: 2, title: 'Td item', state: 'sT', glyph: 'ready', label: 'Todo', faded: false,
    extra: { labels: [bug], priority: 4, due_date: '2000-01-01', assignee_id: 'u2', assignee_name: 'Bob', comment_count: 2, sub_issue_count: 2, sub_issue_done_count: 1, cycle_id: 'c1', cycle_name: 'Sprint A' } },
  { n: 3, title: 'Ip item', state: 'sP', glyph: 'progress', label: 'In Progress', faded: false },
  { n: 4, title: 'Ir item', state: 'sR', glyph: 'review', label: 'In Review', faded: false },
  { n: 5, title: 'Dn item', state: 'sD', glyph: 'done', label: 'Done', faded: true, extra: { due_date: '2000-01-01' } },
  { n: 6, title: 'Cn item', state: 'sC', glyph: 'stopped', label: 'Canceled', faded: true },
  { n: 7, title: 'Blocked item', state: 'sP', glyph: 'blocked', label: 'Blocked', faded: true, extra: { blocked_by_count: 1 } },
  { n: 8, title: 'Done blocked item', state: 'sD', glyph: 'done', label: 'Done', faded: true, extra: { blocked_by_count: 2 } },
  { n: 9, title: 'Future item', state: 'sT', glyph: 'ready', label: 'Todo', faded: false, extra: { due_date: '2999-12-31' } },
];

let issues: Issue[];
let loggedIn: boolean;
let calls: { method: string; url: string; body?: unknown }[];

const json = (status: number, body: unknown) =>
  new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });

const summary = (i: Issue) => ({
  id: i.id, identifier: i.identifier, title: i.title, state_id: i.state_id, state_name: i.state_name,
  state_category: i.state_category, state_color: i.state_color, priority: i.priority,
});

async function fakeFetch(input: RequestInfo | URL, init?: RequestInit): Promise<Response> {
  const url = new URL(String(input), 'http://velo.test');
  const method = init?.method ?? 'GET';
  const body = init?.body && typeof init.body === 'string' ? JSON.parse(init.body) : undefined;
  calls.push({ method, url: url.pathname + url.search, body });
  const path = url.pathname;
  if (path === '/api/auth/status') return json(200, { has_users: true, user: loggedIn ? me : null });
  if (path === '/api/auth/login') {
    if (body.password === 'throttled') return json(429, { error: 'too many failed attempts; try again later' });
    return json(401, { error: 'invalid email or password' });
  }
  if (path === '/api/projects' && method === 'GET') return json(200, [project]);
  if (path === '/api/users') return json(200, [me, bob, gone]);
  if (path === '/api/filters' && method === 'GET') return json(200, []);
  if (path === '/api/projects/DEV') return json(200, { project, states, labels: [bug], cycles });
  if (path === '/api/search') return json(200, issues);
  if (path === '/api/issues' && method === 'GET') {
    const q = url.searchParams.get('q');
    if (q?.startsWith('bad:')) return json(400, { error: 'validation error: unknown filter "bad:"' });
    return json(200, issues);
  }
  const m = path.match(/^\/api\/issues\/(DEV-\d+)$/);
  if (m && method === 'GET') {
    const cur = issues.find((i) => i.identifier === m[1])!;
    const detail = {
      ...cur,
      sub_issues: [summary(issues[4]), summary(issues[2])],
      links: [
        { kind: 'blocked_by', issue: summary(issues[4]) },
        { kind: 'blocks', issue: summary(issues[0]) },
      ],
    };
    return json(200, {
      issue: detail,
      comments: [{ id: 'cm1', issue_id: cur.id, author_id: 'u2', author_name: 'Bob', body: 'Looks **good**', via: 'agent', created_at: '2026-01-01T00:00:00Z', updated_at: '2026-01-02T00:00:00Z' }],
      activities: [{ id: 'a1', issue_id: cur.id, actor_id: 'u1', actor_name: 'Me', action: 'updated', field: 'state', old_value: 'Todo', new_value: 'Done', created_at: '2026-01-01T00:00:00Z' }],
    });
  }
  if (path === '/api/tokens' && method === 'GET')
    return json(200, [{ id: 't1', name: 'ci', token_prefix: 'velo_ab', access: 'read', project_keys: ['DEV'], created_at: '' }]);
  if (path === '/api/tokens' && method === 'POST')
    return json(201, { token: 'velo_secret_raw', token_meta: { id: 't2', name: body.name, token_prefix: 'velo_se', access: 'write', project_keys: [], created_at: '' } });
  if (path === '/api/invites' && method === 'GET')
    return json(200, [
      { id: 'v1', code: 'aaa111', role: 'member', created_by: 'u1', expires_at: '', created_at: '' },
      { id: 'v2', code: 'bbb222', role: 'member', created_by: 'u1', expires_at: '', created_at: '' },
      { id: 'v3', code: 'ccc333', role: 'member', created_by: 'u1', used_by: 'u2', expires_at: '', created_at: '' },
    ]);
  if (path === '/api/webhooks' && method === 'GET')
    return json(200, [
      { id: 'w1', url: 'https://hooks.example/a', project_id: '', project_key: '', enabled: true, last_status: 500, last_error: 'HTTP 500', last_delivery_at: '2026-01-01T00:00:00Z', created_at: '' },
      { id: 'w2', url: 'https://hooks.example/b', project_id: 'p1', project_key: 'DEV', enabled: false, last_status: 200, last_error: '', last_delivery_at: '2026-01-01T00:00:00Z', created_at: '' },
    ]);
  return json(404, { error: `fake API: no ${method} ${path}` });
}

class FakeEventSource {
  onmessage: ((e: MessageEvent) => void) | null = null;
  onerror: (() => void) | null = null;
  addEventListener() {}
  close() {}
}

beforeEach(() => {
  issues = cases.map((c) => mk(c.n, c.title, c.state, c.extra));
  loggedIn = true;
  calls = [];
  localStorage.clear();
  document.documentElement.classList.remove('dark');
  vi.stubGlobal('fetch', vi.fn(fakeFetch));
  vi.stubGlobal('EventSource', FakeEventSource);
  Object.defineProperty(navigator, 'clipboard', {
    value: { writeText: vi.fn(async () => {}) },
    configurable: true,
  });
});
afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
  localStorage.clear();
  document.documentElement.classList.remove('dark');
});

async function renderBoard() {
  render(<App />);
  await screen.findByText('Future item');
}

const card = (title: string) => screen.getByText(title).closest('[draggable]') as HTMLElement;
const listRow = (title: string) => screen.getByText(title).closest('.group') as HTMLElement;
const drawerOpen = () => screen.queryByRole('button', { name: 'Delete issue' }) !== null;

async function openDrawer(title = 'Td item') {
  await userEvent.click(screen.getByText(title));
  await screen.findByRole('button', { name: 'Delete issue' });
  await screen.findByText('Looks');
}

async function openSettings(tab?: string) {
  await userEvent.click(screen.getByRole('button', { name: /Settings/ }));
  const dlg = await screen.findByRole('dialog', { name: 'Settings' });
  if (tab) await userEvent.click(within(dlg).getByRole('button', { name: tab }));
  return dlg;
}

// glyphLabel: the text the glyph sits next to (its parent's text).
const glyphLabel = (g: Element) => (g.parentElement?.textContent ?? '').trim();

// --- style scan of the rendered DOM ---------------------------------------

const HUE = /\b(zinc|slate|gray|grey|neutral|stone|indigo|violet|purple|rose|red|emerald|green|amber|yellow|orange|sky|blue|cyan|teal|pink|lime|fuchsia)-\d{2,3}\b/;
const ARBITRARY_COLOR = /\b(bg|text|border|ring|fill|stroke|from|via|to|outline|decoration|accent|caret|divide|shadow)-\[(#|rgb|hsl|oklch|color)/;
const OTHER = /\bdark:(bg|text|border|ring|fill|stroke|divide)-|\bfont-(mono|semibold|bold|extrabold|black)\b|\buppercase\b|\btracking-(wide|wider|widest|tight|tighter)\b|\bshadow(-(sm|md|lg|xl|2xl|inner))?\b(?!-none)|\bbg-gradient-|\bbg-linear-/;

function styleViolations(root: Element): string[] {
  const out: string[] = [];
  const els = [root, ...Array.from(root.querySelectorAll('*'))];
  for (const el of els) {
    const tag = el.tagName.toLowerCase();
    const cls = el.getAttribute('class') ?? '';
    for (const re of [HUE, ARBITRARY_COLOR, OTHER]) {
      const m = cls.match(re);
      if (m) out.push(`<${tag} class="${cls}">: ${m[0]}`);
    }
    const style = el.getAttribute('style') ?? '';
    if (/color|background|fill|stroke|shadow|gradient|filter|opacity/i.test(style)) out.push(`<${tag} style="${style}">`);
    for (const attr of ['fill', 'stroke', 'color', 'bgcolor']) {
      const v = el.getAttribute(attr);
      if (v && v !== 'none' && v !== 'currentColor') out.push(`<${tag} ${attr}="${v}">`);
    }
  }
  return out;
}

const visiblePrimaries = (root: ParentNode) =>
  Array.from(root.querySelectorAll('.btn-primary, .bg-invert')).map((b) => (b.textContent ?? '').trim());

// --- 1. glyph + text label for every state ----------------------------------

describe('state glyphs on the board', () => {
  for (const c of cases) {
    it(`${c.title}: ${c.glyph} glyph next to "${c.label}", ${c.faded ? 'dim' : 'not dim'} title`, async () => {
      await renderBoard();
      const el = card(c.title);
      const glyphs = Array.from(el.querySelectorAll('[data-glyph]'));
      const stateGlyphs = glyphs.filter((g) => g.getAttribute('data-glyph') !== 'waiting');
      expect(stateGlyphs.map((g) => g.getAttribute('data-glyph'))).toEqual([c.glyph]);
      expect(stateGlyphs[0].getAttribute('aria-hidden')).toBe('true');
      expect(glyphLabel(stateGlyphs[0])).toBe(c.label);
      const title = within(el).getByText(c.title);
      expect(title.classList.contains('text-dim')).toBe(c.faded);
    });
  }

  it('each column header has its state glyph next to its name', async () => {
    await renderBoard();
    for (const s of states) {
      const col = screen.getByRole('region', { name: `${s.name} column` });
      const g = col.querySelector('[data-glyph]')!;
      expect(g, s.name).toBeTruthy();
      expect(g.getAttribute('aria-hidden')).toBe('true');
      expect(g.parentElement!.textContent).toContain(s.name);
    }
  });

  it('every glyph in the app is aria-hidden', async () => {
    await renderBoard();
    const all = Array.from(document.querySelectorAll('[data-glyph]'));
    expect(all.length).toBeGreaterThan(cases.length);
    for (const g of all) expect(g.getAttribute('aria-hidden')).toBe('true');
  });
});

describe('state glyphs in the list', () => {
  for (const c of cases) {
    it(`${c.title}: state glyph + workflow state name, ${c.faded ? 'dim' : 'not dim'} title`, async () => {
      await renderBoard();
      await userEvent.click(screen.getByRole('button', { name: 'All issues' }));
      const row = listRow(c.title);
      const glyphs = Array.from(row.querySelectorAll('[data-glyph]')).filter((g) => g.getAttribute('data-glyph') !== 'waiting');
      for (const g of glyphs) expect(g.getAttribute('aria-hidden')).toBe('true');
      const isBlocked = c.glyph === 'blocked';
      const s = states.find((x) => x.id === c.state)!;
      // The last glyph is the workflow state, with its name.
      const last = glyphs[glyphs.length - 1];
      expect(glyphLabel(last)).toBe(s.name);
      if (isBlocked) {
        expect(glyphs.map((g) => g.getAttribute('data-glyph'))).toEqual(['blocked', 'progress']);
        expect(glyphLabel(glyphs[0])).toBe('Blocked');
      } else {
        expect(glyphs.length).toBe(1);
        expect(last.getAttribute('data-glyph')).toBe(c.glyph);
        expect(within(row).queryByText('Blocked')).toBeNull();
      }
      expect(within(row).getByText(c.title).classList.contains('text-dim')).toBe(c.faded);
    });
  }

  it('the backlog view shows the backlog glyph and label too', async () => {
    await renderBoard();
    await userEvent.click(screen.getByRole('button', { name: 'Backlog' }));
    await waitFor(() => expect(screen.queryByText('Td item')).toBeNull());
    const g = listRow('Bk item').querySelector('[data-glyph]')!;
    expect(g.getAttribute('data-glyph')).toBe('not-started');
    expect(glyphLabel(g)).toBe('Backlog');
  });
});

describe('state glyphs in the palette and the drawer', () => {
  it('palette results show glyph + state name and dim finished or blocked issues', async () => {
    await renderBoard();
    await userEvent.keyboard('{Control>}k{/Control}');
    const input = await screen.findByLabelText('Search issues or run a command');
    await userEvent.type(input, 'item');
    const palette = within(input.closest('.max-w-xl') as HTMLElement);
    const blocked = (await palette.findByText('Blocked item')).closest('button')!;
    const g = blocked.querySelector('[data-glyph]')!;
    expect(g.getAttribute('data-glyph')).toBe('blocked');
    expect(g.getAttribute('aria-hidden')).toBe('true');
    expect(glyphLabel(g)).not.toBe('');
    expect(palette.getByText('Blocked item').closest('.text-dim')).toBeTruthy();
    expect(palette.getByText('Td item').closest('.text-dim')).toBeNull();
  });

  it('each linked issue in the drawer says its state in words next to the glyph', async () => {
    await renderBoard();
    await openDrawer();
    // Links: "blocked by DEV-5 (Done)" and "blocks DEV-1 (Backlog)".
    for (const [ident, stateName] of [['DEV-5', 'Done'], ['DEV-1', 'Backlog']]) {
      const linkBtn = screen.getAllByText(ident).map((e) => e.closest('button')).filter((b): b is HTMLButtonElement => !!b).find((b) => /blocked by|blocks/.test(b.textContent ?? ''))!;
      expect(linkBtn, ident).toBeTruthy();
      expect(linkBtn.querySelector('[data-glyph]')).toBeTruthy();
      expect(linkBtn.parentElement!.textContent, `${ident} link row`).toContain(stateName);
    }
  });

  it('sub-issues in the drawer show glyph + state name, finished ones dim', async () => {
    await renderBoard();
    await openDrawer();
    const doneSub = screen.getAllByText('DEV-5').map((e) => e.closest('button')).filter((b): b is HTMLButtonElement => !!b).find((b) => !/blocked by|blocks/.test(b.textContent ?? ''))!;
    expect(doneSub.querySelector('[data-glyph="done"]')).toBeTruthy();
    expect(doneSub.textContent).toContain('Done');
    expect(doneSub.classList.contains('text-dim')).toBe(true);
  });
});

// --- 2. no hue anywhere in the rendered DOM ---------------------------------

describe('no hue in the rendered DOM', () => {
  it('board (labels with data colors, priorities, overdue, blocked)', async () => {
    await renderBoard();
    expect(styleViolations(document.body)).toEqual([]);
    // The label color from data is not rendered anywhere.
    expect(document.body.innerHTML).not.toMatch(/#e11d48|#ff0000|#00ff00|#ff00ff|#ffaa00|#0000ff|#00aa00/i);
  });

  it('list, backlog and cycles views', async () => {
    await renderBoard();
    for (const v of ['All issues', 'Backlog', 'Cycles']) {
      await userEvent.click(screen.getByRole('button', { name: v }));
      expect(styleViolations(document.body), v).toEqual([]);
    }
    expect(screen.getByText('Sprint A')).toBeTruthy();
  });

  it('query filter error', async () => {
    await renderBoard();
    const box = screen.getByLabelText('Filter issues');
    await userEvent.type(box, 'bad:x{Enter}');
    const status = await screen.findByRole('status');
    expect(status.querySelector('[data-glyph="stopped"]')).toBeTruthy();
    expect(status.textContent).toContain('unknown filter');
    expect(styleViolations(document.body)).toEqual([]);
  });

  it('command palette, quick actions and results', async () => {
    await renderBoard();
    await userEvent.keyboard('{Control>}k{/Control}');
    await screen.findByText('Create new issue');
    expect(styleViolations(document.body)).toEqual([]);
    await userEvent.type(screen.getByLabelText('Search issues or run a command'), 'item');
    await screen.findByText('Blocked item', { selector: '.truncate' });
    expect(styleViolations(document.body)).toEqual([]);
  });

  it('issue drawer (labels, sub-issues, links, comment via token, activity, overdue)', async () => {
    await renderBoard();
    await openDrawer();
    expect(styleViolations(document.body)).toEqual([]);
    await userEvent.click(screen.getByRole('button', { name: 'Edit Markdown' }));
    expect(styleViolations(document.body)).toEqual([]);
    expect(document.body.innerHTML).not.toMatch(/#e11d48/i);
  });

  for (const tab of ['API & MCP agent', 'Team & invites', 'Labels and data', 'Webhooks']) {
    it(`settings: ${tab}`, async () => {
      await renderBoard();
      const dlg = await openSettings(tab);
      await waitFor(() => expect(calls.some((c) => c.url === '/api/tokens')).toBe(true));
      if (tab === 'Webhooks') await within(dlg).findByText('https://hooks.example/a');
      if (tab === 'Team & invites') await within(dlg).findByText('Disabled');
      expect(styleViolations(document.body)).toEqual([]);
    });
  }

  it('new issue and new project dialogs', async () => {
    await renderBoard();
    await userEvent.click(screen.getByRole('button', { name: /^New issue$/ }));
    await screen.findByPlaceholderText('Issue title...');
    expect(styleViolations(document.body)).toEqual([]);
    await userEvent.click(screen.getByRole('button', { name: 'Cancel' }));
    await userEvent.click(screen.getByTitle('Create project'));
    await screen.findByPlaceholderText('DEV');
    expect(styleViolations(document.body)).toEqual([]);
  });

  it('auth screen with an error', async () => {
    loggedIn = false;
    render(<App />);
    await screen.findByText('Sign in to your workspace');
    fireEvent.change(screen.getByPlaceholderText('dev@local.team'), { target: { value: 'a@b.c' } });
    fireEvent.change(screen.getByPlaceholderText('6 characters to 72 bytes'), { target: { value: 'wrongpass' } });
    fireEvent.click(screen.getByRole('button', { name: 'Sign in' }));
    await screen.findByRole('alert');
    expect(styleViolations(document.body)).toEqual([]);
  });
});

// --- 3. one inverted primary per screen or dialog ---------------------------

describe('exactly one primary action per screen or dialog', () => {
  it('board: New issue', async () => {
    await renderBoard();
    expect(visiblePrimaries(document.body)).toEqual(['New issueC']);
  });

  it('list view: New issue', async () => {
    await renderBoard();
    await userEvent.click(screen.getByRole('button', { name: 'All issues' }));
    expect(visiblePrimaries(document.body)).toEqual(['New issueC']);
  });

  it('cycles view: one primary', async () => {
    await renderBoard();
    await userEvent.click(screen.getByRole('button', { name: 'Cycles' }));
    expect(visiblePrimaries(document.body)).toHaveLength(1);
  });

  it('new issue dialog: Create issue', async () => {
    await renderBoard();
    await userEvent.click(screen.getByRole('button', { name: /^New issue$/ }));
    const form = (await screen.findByPlaceholderText('Issue title...')).closest('form')!;
    expect(visiblePrimaries(form)).toEqual(['Create issue']);
  });

  it('new project dialog: Create project', async () => {
    await renderBoard();
    await userEvent.click(screen.getByTitle('Create project'));
    const form = (await screen.findByPlaceholderText('DEV')).closest('form')!;
    expect(visiblePrimaries(form)).toEqual(['Create project']);
  });

  it('issue drawer: Post comment', async () => {
    await renderBoard();
    await openDrawer();
    const drawer = screen.getByRole('button', { name: 'Delete issue' }).closest('.rounded-lg') as HTMLElement;
    expect(visiblePrimaries(drawer)).toEqual(['Post comment']);
  });

  for (const tab of ['API & MCP agent', 'Team & invites', 'Labels and data', 'Webhooks']) {
    it(`settings, ${tab}: one primary`, async () => {
      await renderBoard();
      const dlg = await openSettings(tab);
      await waitFor(() => expect(calls.some((c) => c.url === '/api/invites')).toBe(true));
      expect(visiblePrimaries(dlg)).toHaveLength(1);
    });
  }

  it('auth screen: Sign in', async () => {
    loggedIn = false;
    render(<App />);
    await screen.findByText('Sign in to your workspace');
    expect(visiblePrimaries(document.body)).toEqual(['Sign in']);
  });
});

// --- 4. keyboard ------------------------------------------------------------

// tabUntil presses Tab until the focused element is the button with this name.
async function tabUntil(name: string, max = 80) {
  for (let i = 0; i < max; i++) {
    await userEvent.tab();
    const a = document.activeElement as HTMLElement | null;
    if (a && a !== document.body && screen.queryAllByRole('button', { name }).includes(a)) return a;
  }
  return null;
}

describe('keyboard', () => {
  it('Tab reaches New issue on the board, and Enter on it opens the dialog', async () => {
    await renderBoard();
    const btn = await tabUntil('New issue');
    expect(btn).toBeTruthy();
    await userEvent.keyboard('{Enter}');
    expect(await screen.findByPlaceholderText('Issue title...')).toBeTruthy();
  });

  it('Tab reaches Create issue in the new issue dialog', async () => {
    await renderBoard();
    await userEvent.click(screen.getByRole('button', { name: /^New issue$/ }));
    await screen.findByPlaceholderText('Issue title...');
    expect(await tabUntil('Create issue')).toBeTruthy();
  });

  it('Tab reaches Create project in the new project dialog', async () => {
    await renderBoard();
    await userEvent.click(screen.getByTitle('Create project'));
    await screen.findByPlaceholderText('DEV');
    expect(await tabUntil('Create project')).toBeTruthy();
  });

  it('Tab reaches Sign in on the auth screen', async () => {
    loggedIn = false;
    render(<App />);
    await screen.findByText('Sign in to your workspace');
    expect(await tabUntil('Sign in')).toBeTruthy();
  });

  it('Tab reaches Create token in settings', async () => {
    await renderBoard();
    await openSettings();
    (document.activeElement as HTMLElement)?.blur?.();
    expect(await tabUntil('Create token')).toBeTruthy();
  });

  it('J/K move the highlighted card and Enter opens it', async () => {
    await renderBoard();
    const highlighted = () =>
      Array.from(document.querySelectorAll('[draggable]')).filter((c) => c.classList.contains('bg-raised')).map((c) => c.querySelector('.t-body')!.textContent);
    expect(highlighted()).toEqual(['Bk item']);
    // J/K follow the board as shown: Backlog, then Todo top to bottom.
    await userEvent.keyboard('jj');
    expect(highlighted()).toEqual(['Future item']);
    await userEvent.keyboard('k');
    expect(highlighted()).toEqual(['Td item']);
    await userEvent.keyboard('{Enter}');
    await screen.findByRole('button', { name: 'Delete issue' });
    expect(await screen.findByText('Looks')).toBeTruthy();
    expect(screen.getByRole('heading', { name: 'Td item' })).toBeTruthy();
  });

  it('Ctrl+K opens the palette, Ctrl+K again and Esc close it', async () => {
    await renderBoard();
    await userEvent.keyboard('{Control>}k{/Control}');
    expect(await screen.findByLabelText('Search issues or run a command')).toBeTruthy();
    await userEvent.keyboard('{Control>}k{/Control}');
    await waitFor(() => expect(screen.queryByLabelText('Search issues or run a command')).toBeNull());
    await userEvent.keyboard('{Control>}k{/Control}');
    await screen.findByLabelText('Search issues or run a command');
    await userEvent.keyboard('{Escape}');
    await waitFor(() => expect(screen.queryByLabelText('Search issues or run a command')).toBeNull());
  });
});

// Esc on dialogs other than the palette: none of these close on Esc today, and
// none did on origin/main either (older gap, not introduced by the restyle).
describe('Esc closes dialogs and the drawer', () => {
  it('Esc closes the issue drawer', async () => {
    await renderBoard();
    await openDrawer();
    await userEvent.keyboard('{Escape}');
    await waitFor(() => expect(drawerOpen()).toBe(false));
  });

  it('Esc closes settings', async () => {
    await renderBoard();
    await openSettings();
    await userEvent.keyboard('{Escape}');
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Settings' })).toBeNull());
  });

  it('Esc closes the new issue dialog (focus in the title)', async () => {
    await renderBoard();
    await userEvent.click(screen.getByRole('button', { name: /^New issue$/ }));
    await screen.findByPlaceholderText('Issue title...');
    await userEvent.keyboard('{Escape}');
    await waitFor(() => expect(screen.queryByPlaceholderText('Issue title...')).toBeNull());
  });

  it('Esc closes the new project dialog (focus in the key)', async () => {
    await renderBoard();
    await userEvent.click(screen.getByTitle('Create project'));
    await screen.findByPlaceholderText('DEV');
    await userEvent.keyboard('{Escape}');
    await waitFor(() => expect(screen.queryByPlaceholderText('DEV')).toBeNull());
  });
});

// --- 5. accessible names ----------------------------------------------------

const noName = { name: (n: string) => n.trim() === '' };
function unnamedButtons(root: HTMLElement): string[] {
  return [...within(root).queryAllByRole('button', noName), ...within(root).queryAllByRole('link', noName)].map((b) =>
    b.outerHTML.slice(0, 160)
  );
}

describe('every button has an accessible name', () => {
  it('board, list and cycles', async () => {
    await renderBoard();
    expect(unnamedButtons(document.body)).toEqual([]);
    await userEvent.type(screen.getByLabelText('Filter issues'), 'x');
    expect(unnamedButtons(document.body)).toEqual([]); // the clear (X) button
    await userEvent.clear(screen.getByLabelText('Filter issues'));
    for (const v of ['All issues', 'Cycles']) {
      await userEvent.click(screen.getByRole('button', { name: v }));
      expect(unnamedButtons(document.body), v).toEqual([]);
    }
  });

  it('drawer and palette', async () => {
    await renderBoard();
    await openDrawer();
    expect(unnamedButtons(document.body)).toEqual([]);
    await userEvent.click(screen.getByRole('button', { name: 'Close' }));
    await userEvent.keyboard('{Control>}k{/Control}');
    await screen.findByText('Create new issue');
    expect(unnamedButtons(document.body)).toEqual([]);
  });

  for (const tab of ['API & MCP agent', 'Team & invites', 'Labels and data', 'Webhooks']) {
    it(`settings: ${tab}`, async () => {
      await renderBoard();
      const dlg = await openSettings(tab);
      await waitFor(() => expect(calls.some((c) => c.url === '/api/invites')).toBe(true));
      expect(unnamedButtons(dlg)).toEqual([]);
    });
  }
});

// Form controls without a name: also true on origin/main (older gap).
describe('every form control in the drawer and top bar has an accessible name', () => {
  it('top bar and drawer selects/inputs', async () => {
    await renderBoard();
    await openDrawer();
    const unnamed = ['combobox', 'textbox', 'checkbox', 'listbox']
      .flatMap((role) => screen.queryAllByRole(role, noName))
      .filter((el) => !el.getAttribute('placeholder')) // a placeholder names it, weakly
      .concat(Array.from(document.querySelectorAll<HTMLInputElement>('input[type="date"]')).filter((el) => !el.labels?.length && !el.getAttribute('aria-label')))
      .map((el) => el.outerHTML.slice(0, 120));
    expect(unnamed).toEqual([]);
  });
});

// --- 6. overdue in words ----------------------------------------------------

describe('overdue due dates', () => {
  it('board and list say Overdue with the waiting glyph, only for unfinished past-due issues', async () => {
    await renderBoard();
    for (const scope of ['board', 'list'] as const) {
      if (scope === 'list') await userEvent.click(screen.getByRole('button', { name: 'All issues' }));
      const el = scope === 'board' ? card('Td item') : listRow('Td item');
      const due = within(el).getByLabelText('Due 2000-01-01, overdue');
      expect(due.querySelector('[data-glyph="waiting"]')?.getAttribute('aria-hidden')).toBe('true');
      expect(within(due).getByText('Overdue')).toBeTruthy();
      expect(due.textContent).toContain('2000-01-01');
      // Done with a past date: not overdue. Future date: not overdue.
      const doneEl = scope === 'board' ? card('Dn item') : listRow('Dn item');
      expect(within(doneEl).getByLabelText('Due 2000-01-01').textContent).not.toContain('Overdue');
      expect(doneEl.querySelector('[data-glyph="waiting"]')).toBeNull();
      const futureEl = scope === 'board' ? card('Future item') : listRow('Future item');
      expect(within(futureEl).getByLabelText('Due 2999-12-31').textContent).not.toContain('Overdue');
    }
  });

  it('the drawer says Overdue with the glyph, tied to the date input', async () => {
    await renderBoard();
    await openDrawer();
    const input = screen.getByLabelText('Due date') as HTMLInputElement;
    const id = input.getAttribute('aria-describedby')!;
    const note = document.getElementById(id)!;
    expect(note.textContent?.trim()).toBe('Overdue');
    expect(note.querySelector('[data-glyph="waiting"]')).toBeTruthy();
  });
});

// --- 7. copy feedback -------------------------------------------------------

describe('settings copy buttons', () => {
  it('only the clicked copy button says Copied (token vs MCP JSON)', async () => {
    await renderBoard();
    const dlg = await openSettings();
    await userEvent.type(within(dlg).getByLabelText('Token label'), 'agent');
    await userEvent.click(within(dlg).getByRole('button', { name: 'Create token' }));
    await within(dlg).findByText('velo_secret_raw');
    await userEvent.click(within(dlg).getByRole('button', { name: 'Copy' }));
    expect(within(dlg).getAllByRole('button', { name: 'Copied' })).toHaveLength(1);
    expect(within(dlg).getByRole('button', { name: 'Copy JSON' })).toBeTruthy();
    await userEvent.click(within(dlg).getByRole('button', { name: 'Copy JSON' }));
    expect(within(dlg).getAllByRole('button', { name: 'Copied' })).toHaveLength(1);
    expect(within(dlg).getByRole('button', { name: 'Copy' })).toBeTruthy();
    const copied = within(dlg).getByRole('button', { name: 'Copied' });
    expect(copied.querySelector('[data-glyph="done"]')).toBeTruthy();
    expect(navigator.clipboard.writeText).toHaveBeenCalledWith('velo_secret_raw');
  });

  it('only the clicked invite link says Copied', async () => {
    await renderBoard();
    const dlg = await openSettings('Team & invites');
    const links = await within(dlg).findAllByRole('button', { name: 'Copy link' });
    expect(links).toHaveLength(2);
    await userEvent.click(links[1]);
    expect(within(dlg).getAllByRole('button', { name: 'Copied' })).toHaveLength(1);
    expect(within(dlg).getAllByRole('button', { name: 'Copy link' })).toHaveLength(1);
    expect(navigator.clipboard.writeText).toHaveBeenCalledWith(expect.stringContaining('/invite/bbb222'));
    // The used invite says Used with a glyph, no copy button.
    const used = within(dlg).getByText('Used');
    expect(used.querySelector('[data-glyph="done"]')).toBeTruthy();
  });
});

// --- 8. auth errors ---------------------------------------------------------

describe('auth errors', () => {
  async function failLogin(password: string) {
    loggedIn = false;
    render(<App />);
    await screen.findByText('Sign in to your workspace');
    fireEvent.change(screen.getByPlaceholderText('dev@local.team'), { target: { value: 'a@b.c' } });
    fireEvent.change(screen.getByPlaceholderText('6 characters to 72 bytes'), { target: { value: password } });
    fireEvent.click(screen.getByRole('button', { name: 'Sign in' }));
    return await screen.findByRole('alert');
  }

  it('a wrong password shows the stopped glyph, the message and what to do next', async () => {
    const alert = await failLogin('wrongpass');
    expect(alert.querySelector('[data-glyph="stopped"]')?.getAttribute('aria-hidden')).toBe('true');
    expect(alert.textContent).toContain('invalid email or password');
    expect(alert.textContent).toContain('Check the details and try again.');
    expect(screen.getByRole('button', { name: 'Sign in' })).toBeTruthy();
  });

  it('a "too many" error has no "Check the details" hint', async () => {
    const alert = await failLogin('throttled');
    expect(alert.querySelector('[data-glyph="stopped"]')).toBeTruthy();
    expect(alert.textContent).toContain('too many failed attempts; try again later');
    expect(alert.textContent).not.toContain('Check the details');
  });
});

// --- 9. theme ----------------------------------------------------------------

describe('theme switch', () => {
  it('Dark adds and Light removes the dark class; the pressed button follows', async () => {
    await renderBoard();
    const html = document.documentElement;
    await userEvent.click(screen.getByRole('button', { name: 'Dark theme' }));
    expect(html.classList.contains('dark')).toBe(true);
    expect(screen.getByRole('button', { name: 'Dark theme' }).getAttribute('aria-pressed')).toBe('true');
    expect(styleViolations(document.body)).toEqual([]);
    await userEvent.click(screen.getByRole('button', { name: 'Light theme' }));
    expect(html.classList.contains('dark')).toBe(false);
    expect(screen.getByRole('button', { name: 'Light theme' }).getAttribute('aria-pressed')).toBe('true');
    expect(screen.getByRole('button', { name: 'Dark theme' }).getAttribute('aria-pressed')).toBe('false');
  });

  it('the palette theme action cycles system -> light -> dark', async () => {
    await renderBoard();
    const html = document.documentElement;
    const run = async () => {
      await userEvent.keyboard('{Control>}k{/Control}');
      await userEvent.click(await screen.findByText(/Next theme/));
    };
    await run(); // light
    expect(html.classList.contains('dark')).toBe(false);
    expect(localStorage.getItem('velo-theme')).toBe('light');
    await run(); // dark
    expect(html.classList.contains('dark')).toBe(true);
  });
});
