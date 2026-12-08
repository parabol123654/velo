// @vitest-environment jsdom
// QA for the modal dialogs (dialog part of Known gap 25): New issue, New
// project, the palette, the issue drawer and Settings, opened and closed in
// sequences and nested, under StrictMode, with the opener moved or deleted
// while a dialog is open, closed from the backdrop, with disabled controls at
// the edges of the Tab trap, and with the board's shortcuts behind them.
import { act, StrictMode, useRef, useState } from 'react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { App } from './App';
import type { Issue } from './api';
import { useDialog } from './components/useDialog';

const me = { id: 'u1', email: 'me@velo.dev', name: 'Me', role: 'admin', created_at: '' };
const project = { id: 'p1', key: 'DEV', name: 'Dev', description: '', issue_seq: 4, issue_count: 4, open_issue_count: 4, created_at: '' };
const ops = { id: 'p2', key: 'OPS', name: 'Ops', description: '', issue_seq: 0, issue_count: 0, open_issue_count: 0, created_at: '' };
const todo = { id: 's1', project_id: 'p1', name: 'Todo', category: 'unstarted', color: '#888', position: 1 };
const done = { id: 's2', project_id: 'p1', name: 'Done', category: 'completed', color: '#0a0', position: 2 };

const issue = (n: number, title: string, position: number, extra: Partial<Issue> = {}): Issue =>
  ({
    id: `i${n}`, project_id: 'p1', project_key: 'DEV', number: n, identifier: `DEV-${n}`, title, description: '',
    state_id: 's1', state_name: 'Todo', state_category: 'unstarted', state_color: '#888', priority: 0,
    creator_id: 'u1', creator_name: 'Me', position, labels: [], sub_issue_count: 0, sub_issue_done_count: 0,
    comment_count: 0, blocked_by_count: 0, created_at: '', updated_at: '', ...extra,
  }) as Issue;

let issues: Issue[];
let calls: { method: string; url: string; body?: unknown }[];
let refuseCreate: boolean;
let projects: (typeof project)[];

const json = (status: number, body: unknown) =>
  new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });

async function fakeFetch(input: RequestInfo | URL, init?: RequestInit): Promise<Response> {
  const url = new URL(String(input), 'http://velo.test');
  const method = init?.method ?? 'GET';
  const body = init?.body && typeof init.body === 'string' ? JSON.parse(init.body) : undefined;
  calls.push({ method, url: url.pathname + url.search, body });
  const path = url.pathname;
  if (path === '/api/auth/status') return json(200, { has_users: true, user: me });
  if (path === '/api/projects' && method === 'GET') return json(200, projects);
  if (path === '/api/projects' && method === 'POST') {
    const p = { ...ops, id: 'p9', key: body.key, name: body.name };
    projects = [...projects, p];
    return json(201, p);
  }
  if (path === '/api/users') return json(200, [me]);
  if (path === '/api/filters') return json(200, []);
  if (path === '/api/projects/DEV') return json(200, { project, states: [todo, done], labels: [], cycles: [] });
  const pm = path.match(/^\/api\/projects\/([A-Z0-9]+)$/);
  if (pm) return json(200, { project: projects.find((p) => p.key === pm[1]) ?? ops, states: [], labels: [], cycles: [] });
  if (path === '/api/search') {
    const q = (url.searchParams.get('q') ?? '').toLowerCase();
    return json(200, issues.filter((i) => i.title.toLowerCase().includes(q) || i.identifier.toLowerCase() === q));
  }
  if (['/api/tokens', '/api/invites', '/api/webhooks'].includes(path) && method === 'GET') return json(200, []);
  if (path === '/api/notifications') return json(200, { notifications: [], unread_count: 0 });
  if (path === '/api/issues' && method === 'GET') {
    if (url.searchParams.get('project') && url.searchParams.get('project') !== 'DEV') return json(200, []);
    return json(200, issues);
  }
  if (path === '/api/issues' && method === 'POST') {
    if (refuseCreate) return json(400, { error: 'validation error: title too long' });
    const created = issue(9, body.title, 9000);
    issues = [...issues, created];
    return json(201, created);
  }
  const m = path.match(/^\/api\/issues\/(DEV-\d+)$/);
  if (m && method === 'PATCH') {
    const cur = issues.find((i) => i.identifier === m[1])!;
    const st = body.state_id === 's2' ? done : todo;
    const saved = { ...cur, ...body, state_name: st.name, state_category: st.category } as Issue;
    issues = issues.map((i) => (i.id === saved.id ? saved : i));
    return json(200, saved);
  }
  if (m && method === 'DELETE') {
    issues = issues.filter((i) => i.identifier !== m[1]);
    return json(200, { ok: true });
  }
  if (m && url.searchParams.get('detail')) {
    const cur = issues.find((i) => i.identifier === m[1]);
    if (!cur) return json(404, { error: 'not found' });
    return json(200, { issue: cur, comments: [], activities: [] });
  }
  if (/^\/api\/issues\/DEV-\d+\/watch$/.test(path)) return json(200, { watching: false });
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
    issue(1, 'Alpha', 1000, { sub_issue_count: 1, sub_issues: [issue(4, 'Delta', 4000, { parent_identifier: 'DEV-1' })] } as Partial<Issue>),
    issue(2, 'Bravo', 2000, { links: [{ kind: 'blocks', issue: issue(3, 'Charlie', 3000) }] } as Partial<Issue>),
    issue(3, 'Charlie', 3000),
    issue(4, 'Delta', 4000, { parent_id: 'i1', parent_identifier: 'DEV-1' } as Partial<Issue>),
  ];
  projects = [project, ops];
  calls = [];
  refuseCreate = false;
  es = null;
  vi.stubGlobal('fetch', vi.fn(fakeFetch));
  vi.stubGlobal('EventSource', FakeEventSource);
});
afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

async function renderBoard(strict = false) {
  render(strict ? <StrictMode><App /></StrictMode> : <App />);
  await screen.findByText('Charlie');
  await act(async () => {});
}

const card = (title: string) => document.querySelector<HTMLElement>(`[data-issue-id="${issues.find((i) => i.title === title)!.id}"]`)!;
const press = (key: string, mods: Partial<KeyboardEventInit> = {}) =>
  fireEvent.keyDown(document.activeElement ?? document.body, { key, ...mods });
const dialogs = () => screen.queryAllByRole('dialog');
const inside = (d: HTMLElement) => d.contains(document.activeElement);
const settle = () => act(() => new Promise((r) => setTimeout(r, 30)));
const opened = () =>
  calls.filter((c) => c.method === 'GET' && /^\/api\/issues\/DEV-\d+\?detail=1/.test(c.url)).map((c) => c.url.split('?')[0]);

async function openDrawerFrom(title: string) {
  const c = card(title);
  act(() => c.focus());
  press('Enter');
  const id = issues.find((i) => i.title === title)!.identifier;
  const drawer = await screen.findByRole('dialog', { name: new RegExp(`^${id} `) });
  await waitFor(() => expect(inside(drawer)).toBe(true));
  return { c, drawer };
}

// Escape where focus is, but never from a drawer field (the drawer leaves those to the field).
async function escapeFromDialog(d: HTMLElement) {
  if (/^(INPUT|TEXTAREA|SELECT)$/.test(document.activeElement?.tagName ?? '')) act(() => d.focus());
  await userEvent.keyboard('{Escape}');
}

async function expectTrapped(d: HTMLElement, n = 30) {
  for (let i = 0; i < n; i++) {
    await userEvent.tab();
    expect(inside(d)).toBe(true);
  }
  for (let i = 0; i < n; i++) {
    await userEvent.tab({ shift: true });
    expect(inside(d)).toBe(true);
  }
}

describe('drawer: switching issues inside the drawer', () => {
  it('a sub-issue link switches the drawer; focus stays inside it and returns to the first card on close', async () => {
    await renderBoard();
    const { c, drawer: first } = await openDrawerFrom('Alpha');
    const sub = within(first).getByRole('button', { name: /DEV-4.*Delta/ });
    await userEvent.click(sub);
    const drawer = await screen.findByRole('dialog', { name: /^DEV-4 Delta/ });
    await settle();
    expect(inside(drawer)).toBe(true);
    await escapeFromDialog(drawer);
    await waitFor(() => expect(dialogs()).toEqual([]));
    expect(document.activeElement).toBe(c);
  });

  it('the parent link switches back; Tab still stays inside and close returns to the card', async () => {
    await renderBoard();
    const { c } = await openDrawerFrom('Delta');
    await userEvent.click(screen.getByRole('button', { name: 'Parent: DEV-1' }));
    const drawer = await screen.findByRole('dialog', { name: /^DEV-1 Alpha/ });
    await settle();
    expect(inside(drawer)).toBe(true);
    await expectTrapped(drawer, 10);
    await escapeFromDialog(drawer);
    await waitFor(() => expect(dialogs()).toEqual([]));
    expect(document.activeElement).toBe(c);
  });

  it('a link to a blocked issue switches the drawer and keeps one dialog on screen', async () => {
    await renderBoard();
    const { c, drawer: first } = await openDrawerFrom('Bravo');
    await userEvent.click(within(first).getByRole('button', { name: /DEV-3.*Charlie/ }));
    const drawer = await screen.findByRole('dialog', { name: /^DEV-3 Charlie/ });
    expect(dialogs()).toHaveLength(1);
    await settle();
    expect(inside(drawer)).toBe(true);
    await escapeFromDialog(drawer);
    await waitFor(() => expect(dialogs()).toEqual([]));
    expect(document.activeElement).toBe(c);
  });
});

describe('palette and drawer together', () => {
  it('palette -> issue result -> drawer -> Escape: focus is back on the card the palette was opened from', async () => {
    await renderBoard();
    const bravo = card('Bravo');
    act(() => bravo.focus());
    press('k', { ctrlKey: true });
    const input = await screen.findByRole('textbox', { name: /Search issues/ });
    await userEvent.type(input, 'Charlie');
    await userEvent.click(await within(await screen.findByRole('dialog', { name: 'Command palette' })).findByRole('button', { name: /DEV-3.*Charlie/ }));
    const drawer = await screen.findByRole('dialog', { name: /^DEV-3 / });
    await waitFor(() => expect(inside(drawer)).toBe(true));
    expect(screen.queryByRole('dialog', { name: 'Command palette' })).toBeNull();
    await escapeFromDialog(drawer);
    await waitFor(() => expect(dialogs()).toEqual([]));
    expect(document.activeElement).toBe(bravo);
  });

  it('palette over the drawer: Escape on a result button closes the palette only, a second Escape the drawer', async () => {
    await renderBoard();
    const { c, drawer } = await openDrawerFrom('Bravo');
    press('k', { ctrlKey: true });
    const input = await screen.findByRole('textbox', { name: /Search issues/ });
    await userEvent.type(input, 'Charlie');
    const result = await within(await screen.findByRole('dialog', { name: 'Command palette' })).findByRole('button', { name: /DEV-3.*Charlie/ });
    act(() => result.focus());
    await userEvent.keyboard('{Escape}');
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Command palette' })).toBeNull());
    expect(screen.getByRole('dialog', { name: /^DEV-2 / })).toBe(drawer);
    expect(inside(drawer)).toBe(true);
    await escapeFromDialog(drawer);
    await waitFor(() => expect(dialogs()).toEqual([]));
    expect(document.activeElement).toBe(c);
  });

  it('palette over the drawer choosing another issue: the drawer switches, focus in it, close returns to the card', async () => {
    await renderBoard();
    const { c } = await openDrawerFrom('Bravo');
    press('k', { ctrlKey: true });
    await userEvent.type(await screen.findByRole('textbox', { name: /Search issues/ }), 'Charlie');
    await userEvent.click(await within(await screen.findByRole('dialog', { name: 'Command palette' })).findByRole('button', { name: /DEV-3.*Charlie/ }));
    const drawer = await screen.findByRole('dialog', { name: /^DEV-3 / });
    await settle();
    expect(inside(drawer)).toBe(true);
    await escapeFromDialog(drawer);
    await waitFor(() => expect(dialogs()).toEqual([]));
    expect(document.activeElement).toBe(c);
  });

  it('Ctrl+K toggles the palette over the drawer; closing it leaves the drawer open with focus', async () => {
    await renderBoard();
    const { drawer } = await openDrawerFrom('Bravo');
    for (let i = 0; i < 3; i++) {
      press('k', { ctrlKey: true });
      const pal = await screen.findByRole('dialog', { name: 'Command palette' });
      await waitFor(() => expect(inside(pal)).toBe(true));
      press('k', { ctrlKey: true });
      await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Command palette' })).toBeNull());
      expect(inside(drawer)).toBe(true);
    }
    await expectTrapped(drawer, 10);
  });

  it('a drawer still loading when the palette picks another issue: the later issue opens with focus, close returns to the card', async () => {
    await renderBoard();
    let release: (() => void) | null = null;
    const f = globalThis.fetch as unknown as ReturnType<typeof vi.fn>;
    f.mockImplementation((i: RequestInfo | URL, init?: RequestInit) =>
      String(i).includes('DEV-2?detail=1') && !release
        ? new Promise<Response>((r) => (release = () => void fakeFetch(i, init).then(r)))
        : fakeFetch(i, init)
    );
    const bravo = card('Bravo');
    act(() => bravo.focus());
    press('Enter');
    await waitFor(() => expect(release).not.toBeNull());
    press('k', { ctrlKey: true });
    await userEvent.type(await screen.findByRole('textbox', { name: /Search issues/ }), 'Charlie');
    await userEvent.click(await within(await screen.findByRole('dialog', { name: 'Command palette' })).findByRole('button', { name: /DEV-3.*Charlie/ }));
    const drawer = await screen.findByRole('dialog', { name: /^DEV-3 / });
    await waitFor(() => expect(inside(drawer)).toBe(true));
    await act(async () => release!());
    await settle();
    expect(screen.getByRole('dialog', { name: /^DEV-3 / })).toBe(drawer);
    expect(inside(drawer)).toBe(true);
    await escapeFromDialog(drawer);
    await waitFor(() => expect(dialogs()).toEqual([]));
    expect(document.activeElement).toBe(bravo);
  });
});

describe('dialogs opened from the palette over other dialogs', () => {
  it('Settings -> palette -> an issue: the drawer loads under Settings, and Escape closes Settings (the top one) first', async () => {
    await renderBoard();
    const open = screen.getByRole('button', { name: /^Settings/ });
    await userEvent.click(open);
    const settings = screen.getByRole('dialog', { name: 'Settings' });
    press('k', { ctrlKey: true });
    await userEvent.type(await screen.findByRole('textbox', { name: /Search issues/ }), 'Charlie');
    await userEvent.click(await within(await screen.findByRole('dialog', { name: 'Command palette' })).findByRole('button', { name: /DEV-3.*Charlie/ }));
    const drawer = await screen.findByRole('dialog', { name: /^DEV-3 / });
    await settle();
    // Settings (z-50) is drawn over the drawer (z-40) and keeps focus.
    expect(inside(settings)).toBe(true);
    act(() => settings.focus());
    await userEvent.keyboard('{Escape}');
    await settle();
    expect(dialogs().map((d) => d.getAttribute('aria-label'))).toEqual(['DEV-3 Charlie']);
    expect(screen.queryByRole('dialog', { name: 'Settings' })).toBeNull();
    expect(screen.getByRole('dialog', { name: /^DEV-3 / })).toBe(drawer);
  });

  it('drawer -> palette -> Create new issue -> submit: focus is back in the drawer', async () => {
    await renderBoard();
    const { drawer } = await openDrawerFrom('Bravo');
    press('k', { ctrlKey: true });
    await userEvent.click(await screen.findByRole('button', { name: /Create new issue/ }));
    const title = screen.getByRole('textbox', { name: 'Issue title' });
    await waitFor(() => expect(document.activeElement).toBe(title));
    await expectTrapped(screen.getByRole('dialog', { name: 'New issue' }), 10);
    act(() => title.focus());
    await userEvent.type(title, 'Echo{Enter}');
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'New issue' })).toBeNull());
    expect(inside(drawer)).toBe(true);
    await expectTrapped(drawer, 10);
  });
});

describe('New issue and New project', () => {
  it('Ctrl+K over New issue, then Escape: focus is back in the title field and New issue stays open', async () => {
    await renderBoard();
    const bravo = card('Bravo');
    act(() => bravo.focus());
    press('c');
    const form = screen.getByRole('dialog', { name: 'New issue' });
    const title = screen.getByRole('textbox', { name: 'Issue title' });
    await waitFor(() => expect(document.activeElement).toBe(title));
    press('k', { ctrlKey: true });
    const pal = await screen.findByRole('dialog', { name: 'Command palette' });
    await waitFor(() => expect(inside(pal)).toBe(true));
    await userEvent.keyboard('{Escape}');
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Command palette' })).toBeNull());
    expect(document.activeElement).toBe(title);
    expect(screen.getByRole('dialog', { name: 'New issue' })).toBe(form);
    await userEvent.keyboard('{Escape}');
    await waitFor(() => expect(dialogs()).toEqual([]));
    expect(document.activeElement).toBe(bravo);
  });

  it('palette -> Settings over New issue: Escape closes Settings first, then New issue, focus walking back', async () => {
    await renderBoard();
    const bravo = card('Bravo');
    act(() => bravo.focus());
    press('c');
    const title = screen.getByRole('textbox', { name: 'Issue title' });
    await waitFor(() => expect(document.activeElement).toBe(title));
    press('k', { ctrlKey: true });
    await userEvent.click(await screen.findByRole('button', { name: /Settings, API tokens/ }));
    const settings = screen.getByRole('dialog', { name: 'Settings' });
    await waitFor(() => expect(inside(settings)).toBe(true));
    await expectTrapped(settings, 10);
    await userEvent.keyboard('{Escape}');
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Settings' })).toBeNull());
    expect(screen.getByRole('dialog', { name: 'New issue' })).toBeTruthy();
    expect(document.activeElement).toBe(title);
    await userEvent.keyboard('{Escape}');
    await waitFor(() => expect(dialogs()).toEqual([]));
    expect(document.activeElement).toBe(bravo);
  });

  it('submitting New issue closes it, shows the card and gives focus back to the opener card', async () => {
    await renderBoard();
    const bravo = card('Bravo');
    act(() => bravo.focus());
    press('c');
    await userEvent.type(screen.getByRole('textbox', { name: 'Issue title' }), 'Echo{Enter}');
    await waitFor(() => expect(dialogs()).toEqual([]));
    await screen.findByText('Echo');
    expect(document.activeElement).toBe(bravo);
  });

  it('a column "New issue" button opener gets focus back after a submit', async () => {
    await renderBoard();
    const btn = screen.getAllByRole('button', { name: /new issue/i }).find((b) => b.closest('[role="region"]'))!;
    await userEvent.click(btn);
    await userEvent.type(screen.getByRole('textbox', { name: 'Issue title' }), 'Echo{Enter}');
    await waitFor(() => expect(dialogs()).toEqual([]));
    expect(document.activeElement).toBe(btn);
  });

  it('a refused New issue keeps the dialog open with focus inside, and Tab still trapped', async () => {
    refuseCreate = true;
    // The refusal is not shown (Known gap 26): the handler's promise rejects unhandled.
    const swallow = (e: PromiseRejectionEvent) => e.preventDefault();
    window.addEventListener('unhandledrejection', swallow);
    const proc = (globalThis as unknown as { process: { on: (e: string, f: () => void) => void; off: (e: string, f: () => void) => void } }).process;
    const onProc = () => {};
    proc.on('unhandledRejection', onProc);
    try {
      await renderBoard();
      act(() => card('Bravo').focus());
      press('c');
      const form = screen.getByRole('dialog', { name: 'New issue' });
      await userEvent.type(screen.getByRole('textbox', { name: 'Issue title' }), 'Echo{Enter}');
      await settle();
      expect(screen.getByRole('dialog', { name: 'New issue' })).toBe(form);
      expect(inside(form)).toBe(true);
      await expectTrapped(form, 10);
    } finally {
      window.removeEventListener('unhandledrejection', swallow);
      proc.off('unhandledRejection', onProc);
    }
  });

  it('submitting New project closes it and gives focus back to the New project button', async () => {
    await renderBoard();
    const open = screen.getByRole('button', { name: 'New project' });
    await userEvent.click(open);
    await userEvent.type(screen.getByLabelText(/Key prefix/), 'QA');
    await userEvent.type(screen.getByLabelText('Project name'), 'Quality{Enter}');
    await waitFor(() => expect(dialogs()).toEqual([]));
    await screen.findByRole('button', { name: /^QA/ });
    await settle();
    expect(document.activeElement).toBe(screen.getByRole('button', { name: 'New project' }));
  });
});

describe('Settings', () => {
  for (const tab of ['Team', 'Data', 'Webhooks']) {
    it(`switching to the ${tab} tab keeps Tab trapped and Escape returns focus to the Settings button`, async () => {
      await renderBoard();
      const open = screen.getByRole('button', { name: /^Settings/ });
      await userEvent.click(open);
      const settings = screen.getByRole('dialog', { name: 'Settings' });
      const tabBtn = Array.from(settings.querySelectorAll('button[aria-pressed]')).find((b) =>
        (b.textContent ?? '').toLowerCase().includes(tab.toLowerCase())
      ) as HTMLElement;
      await userEvent.click(tabBtn);
      expect(tabBtn.getAttribute('aria-pressed')).toBe('true');
      expect(inside(settings)).toBe(true);
      await expectTrapped(settings, 25);
      act(() => settings.focus());
      await userEvent.keyboard('{Escape}');
      await waitFor(() => expect(dialogs()).toEqual([]));
      expect(document.activeElement).toBe(open);
    });
  }
});

describe('StrictMode', () => {
  const openers: [string, () => Promise<HTMLElement>, RegExp | string][] = [
    ['New issue', async () => { const c = card('Bravo'); act(() => c.focus()); press('c'); return c; }, 'New issue'],
    ['the palette', async () => { const c = card('Bravo'); act(() => c.focus()); press('k', { ctrlKey: true }); return c; }, 'Command palette'],
    ['the drawer', async () => { const c = card('Bravo'); act(() => c.focus()); press('Enter'); return c; }, /^DEV-2 /],
    ['Settings', async () => { const b = screen.getByRole('button', { name: /^Settings/ }); await userEvent.click(b); return b; }, 'Settings'],
    ['New project', async () => { const b = screen.getByRole('button', { name: 'New project' }); await userEvent.click(b); return b; }, 'New project'],
  ];
  for (const [label, openIt, name] of openers) {
    it(`${label}: focus moves in, Tab is trapped, Escape gives focus back (twice in a row)`, async () => {
      await renderBoard(true);
      for (let round = 0; round < 2; round++) {
        const opener = await openIt();
        const d = await screen.findByRole('dialog', { name });
        await waitFor(() => expect(inside(d)).toBe(true));
        await expectTrapped(d, 10);
        await escapeFromDialog(d);
        await waitFor(() => expect(dialogs()).toEqual([]));
        expect(document.activeElement).toBe(opener);
      }
    });
  }
});

describe('repeated opening does not leak dialogs', () => {
  it('ten rounds of every dialog, then each still traps Tab and gives focus back', async () => {
    await renderBoard();
    const bravo = card('Bravo');
    for (let i = 0; i < 10; i++) {
      act(() => bravo.focus());
      press('c');
      await userEvent.keyboard('{Escape}');
      act(() => bravo.focus());
      press('k', { ctrlKey: true });
      await screen.findByRole('dialog', { name: 'Command palette' });
      await userEvent.keyboard('{Escape}');
      act(() => bravo.focus());
      press('Enter');
      const d = await screen.findByRole('dialog', { name: /^DEV-2 / });
      await escapeFromDialog(d);
      await waitFor(() => expect(dialogs()).toEqual([]));
    }
    expect(document.activeElement).toBe(bravo);
    const { drawer } = await openDrawerFrom('Charlie');
    await expectTrapped(drawer, 10);
    // Focus moved outside programmatically is pulled back in.
    act(() => screen.getByRole('textbox', { name: 'Filter issues' }).focus());
    expect(inside(drawer)).toBe(true);
  });
});

describe('the opener changes while the dialog is open', () => {
  it('the opener card moved to another column by SSE: closing the drawer focuses the card in its new place', async () => {
    await renderBoard();
    const { drawer } = await openDrawerFrom('Bravo');
    await emit('issue.updated', { ...issues[1], state_id: 's2', state_name: 'Done', state_category: 'completed' });
    await waitFor(() => expect(screen.getByRole('region', { name: 'Done column' }).textContent).toContain('Bravo'));
    await escapeFromDialog(drawer);
    await waitFor(() => expect(dialogs()).toEqual([]));
    expect(document.activeElement).toBe(card('Bravo'));
  });

  it('the issue moved with the drawer Status field: closing the drawer focuses its card in the new column', async () => {
    await renderBoard();
    const { drawer } = await openDrawerFrom('Bravo');
    await userEvent.selectOptions(screen.getByRole('combobox', { name: 'Status' }), 's2');
    // The server announces the change, as it does for every write.
    await emit('issue.updated', issues.find((i) => i.title === 'Bravo'));
    await waitFor(() => expect(screen.getByRole('region', { name: 'Done column' }).textContent).toContain('Bravo'));
    await escapeFromDialog(drawer);
    await waitFor(() => expect(dialogs()).toEqual([]));
    expect(document.activeElement).toBe(card('Bravo'));
  });

  it('the opener card deleted by SSE while New issue is open: closing leaves focus on the page, not on a removed node', async () => {
    await renderBoard();
    act(() => card('Bravo').focus());
    press('c');
    await screen.findByRole('dialog', { name: 'New issue' });
    issues = issues.filter((i) => i.title !== 'Bravo');
    await emit('issue.deleted', { id: 'i2', identifier: 'DEV-2', project_id: 'p1' });
    await waitFor(() => expect(screen.queryByText('Bravo')).toBeNull());
    await userEvent.keyboard('{Escape}');
    await waitFor(() => expect(dialogs()).toEqual([]));
    expect(document.activeElement?.isConnected).toBe(true);
  });

  it('the drawer issue deleted by SSE closes the drawer without throwing; focus is on a node in the page', async () => {
    await renderBoard();
    await openDrawerFrom('Bravo');
    issues = issues.filter((i) => i.title !== 'Bravo');
    await emit('issue.deleted', { id: 'i2', identifier: 'DEV-2', project_id: 'p1' });
    await waitFor(() => expect(dialogs()).toEqual([]));
    expect(document.activeElement?.isConnected).toBe(true);
  });
});

describe('backdrop click', () => {
  const cases: [string, () => Promise<HTMLElement>, RegExp | string][] = [
    ['New issue', async () => { const c = card('Bravo'); act(() => c.focus()); press('c'); return c; }, 'New issue'],
    ['the palette', async () => { const c = card('Bravo'); act(() => c.focus()); press('k', { ctrlKey: true }); return c; }, 'Command palette'],
    ['the drawer', async () => { const c = card('Bravo'); act(() => c.focus()); press('Enter'); return c; }, /^DEV-2 /],
    ['Settings', async () => { const b = screen.getByRole('button', { name: /^Settings/ }); await userEvent.click(b); return b; }, 'Settings'],
    ['New project', async () => { const b = screen.getByRole('button', { name: 'New project' }); await userEvent.click(b); return b; }, 'New project'],
  ];
  for (const [label, openIt, name] of cases) {
    it(`${label}: a click on the backdrop closes it and gives focus back`, async () => {
      await renderBoard();
      const opener = await openIt();
      const d = await screen.findByRole('dialog', { name });
      await waitFor(() => expect(inside(d)).toBe(true));
      await userEvent.click(d.parentElement!);
      await waitFor(() => expect(dialogs()).toEqual([]));
      expect(document.activeElement).toBe(opener);
    });
  }
});

describe('shortcuts behind a dialog', () => {
  it('with each dialog focused, c / j k Enter and Shift+Arrow do nothing to the board', async () => {
    await renderBoard();
    const open = async (which: string) => {
      if (which === 'settings') await userEvent.click(screen.getByRole('button', { name: /^Settings/ }));
      if (which === 'project') await userEvent.click(screen.getByRole('button', { name: 'New project' }));
      if (which === 'drawer') await openDrawerFrom('Bravo');
    };
    for (const which of ['settings', 'project', 'drawer']) {
      await open(which);
      const d = dialogs()[0];
      act(() => d.focus());
      const before = calls.length;
      for (const k of ['c', '/', 'j', 'k', 'Enter']) press(k);
      press('ArrowRight', { shiftKey: true });
      await settle();
      expect(dialogs()).toEqual([d]);
      expect(inside(d)).toBe(true);
      expect(calls.slice(before).filter((c) => c.method !== 'GET' || /detail=1/.test(c.url))).toEqual([]);
      act(() => d.focus());
      await userEvent.keyboard('{Escape}');
      await waitFor(() => expect(dialogs()).toEqual([]));
    }
    expect(opened()).toEqual(['/api/issues/DEV-2']);
  });
});

// The hook on its own: the edges of the Tab trap with controls Tab cannot reach.
function Harness({ edge }: { edge: 'disabled' | 'tabindex' }) {
  const [open, setOpen] = useState(false);
  const ref = useRef<HTMLDivElement>(null);
  return (
    <>
      <button onClick={() => setOpen(true)}>Open</button>
      <button>Outside</button>
      {open && <Dialog edge={edge} dialogRef={ref} onClose={() => setOpen(false)} />}
      <button>After</button>
    </>
  );
}
function Dialog({ edge, dialogRef, onClose }: { edge: string; dialogRef: React.RefObject<HTMLDivElement | null>; onClose: () => void }) {
  useDialog(dialogRef);
  const unreachable = edge === 'disabled' ? { disabled: true } : { tabIndex: -1 };
  return (
    <div ref={dialogRef} role="dialog" aria-modal="true" aria-label="Harness" tabIndex={-1}>
      <button {...unreachable}>Edge first</button>
      <button>First</button>
      <input aria-label="Middle" />
      <button onClick={onClose}>Last</button>
      <button {...unreachable}>Edge last</button>
    </div>
  );
}

describe('useDialog: Tab wraps past controls Tab cannot reach', () => {
  for (const edge of ['disabled', 'tabindex'] as const) {
    it(`${edge} buttons at both edges: Tab from Last goes to First, Shift+Tab from First to Last`, async () => {
      render(<Harness edge={edge} />);
      const open = screen.getByRole('button', { name: 'Open' });
      await userEvent.click(open);
      const d = screen.getByRole('dialog', { name: 'Harness' });
      expect(document.activeElement).toBe(d);
      const first = screen.getByRole('button', { name: 'First' });
      const last = screen.getByRole('button', { name: 'Last' });
      await userEvent.tab();
      expect(document.activeElement).toBe(first);
      act(() => last.focus());
      await userEvent.tab();
      expect(document.activeElement).toBe(first);
      await userEvent.tab({ shift: true });
      expect(document.activeElement).toBe(last);
      await userEvent.click(last);
      expect(screen.queryByRole('dialog')).toBeNull();
      expect(document.activeElement).toBe(open);
    });
  }
});
