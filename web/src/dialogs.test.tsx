// @vitest-environment jsdom
// Dialogs (part of Known gap 25): New issue, New project, the palette, the
// issue drawer and Settings are modal dialogs: they are named, focus moves into
// them, Tab stays inside, and closing gives focus back to where it was.
import { act, StrictMode } from 'react';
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

function expectModal(name: RegExp | string) {
  const dialog = screen.getByRole('dialog', { name });
  expect(dialog.getAttribute('aria-modal')).toBe('true');
  return dialog;
}

// Tab and Shift+Tab from the dialog's edges wrap around inside it.
async function expectTabTrapped(dialog: HTMLElement) {
  await waitFor(() => expect(dialog.contains(document.activeElement)).toBe(true));
  for (let i = 0; i < 40; i++) {
    await userEvent.tab();
    expect(dialog.contains(document.activeElement)).toBe(true);
  }
  for (let i = 0; i < 40; i++) {
    await userEvent.tab({ shift: true });
    expect(dialog.contains(document.activeElement)).toBe(true);
  }
}

describe('modal dialogs', () => {
  it('New issue: modal, Tab stays inside, Escape gives focus back to the card', async () => {
    await renderBoard();
    const bravo = card('Bravo');
    act(() => bravo.focus());
    fireEvent.keyDown(bravo, { key: 'c' });
    const dialog = expectModal('New issue');
    await expectTabTrapped(dialog);
    await userEvent.keyboard('{Escape}');
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
    expect(document.activeElement).toBe(bravo);
  });

  it('New project: modal, and closing gives focus back to its button', async () => {
    await renderBoard();
    const open = screen.getByRole('button', { name: 'New project' });
    await userEvent.click(open);
    const dialog = expectModal('New project');
    await expectTabTrapped(dialog);
    await userEvent.keyboard('{Escape}');
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
    expect(document.activeElement).toBe(open);
  });

  it('the palette: modal, and Escape gives focus back to the card', async () => {
    await renderBoard();
    const bravo = card('Bravo');
    act(() => bravo.focus());
    fireEvent.keyDown(bravo, { key: 'k', ctrlKey: true });
    const dialog = expectModal(/command/i);
    await expectTabTrapped(dialog);
    await userEvent.keyboard('{Escape}');
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
    expect(document.activeElement).toBe(bravo);
  });

  it('the issue drawer: modal, named by the issue, focus moves in and comes back to the card', async () => {
    await renderBoard();
    const bravo = card('Bravo');
    act(() => bravo.focus());
    fireEvent.keyDown(bravo, { key: 'Enter' });
    const dialog = await screen.findByRole('dialog', { name: /DEV-2/ });
    expect(dialog.getAttribute('aria-modal')).toBe('true');
    await expectTabTrapped(dialog);
    act(() => dialog.focus()); // Escape in a drawer field is the field's
    await userEvent.keyboard('{Escape}');
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
    expect(document.activeElement).toBe(bravo);
  });

  it('Settings: modal, and closing gives focus back to its button', async () => {
    await renderBoard();
    const open = screen.getByRole('button', { name: /^Settings/ });
    await userEvent.click(open);
    const dialog = expectModal('Settings');
    await expectTabTrapped(dialog);
    await userEvent.keyboard('{Escape}');
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
    expect(document.activeElement).toBe(open);
  });

  for (const [action, name] of [
    ['Settings, API tokens & MCP config', 'Settings'],
    ['Create new issue', 'New issue'],
  ] as const) {
    it(`palette -> ${name}: closing it gives focus back to the card the palette was opened from`, async () => {
      await renderBoard();
      const bravo = card('Bravo');
      act(() => bravo.focus());
      fireEvent.keyDown(bravo, { key: 'k', ctrlKey: true });
      await userEvent.click(await screen.findByRole('button', { name: new RegExp(action.replace(/[()&]/g, '.')) }));
      const dialog = expectModal(name);
      await waitFor(() => expect(dialog.contains(document.activeElement)).toBe(true));
      await userEvent.keyboard('{Escape}');
      await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
      expect(document.activeElement).toBe(bravo);
    });
  }

  it('under StrictMode, an autoFocus field keeps focus when the dialog opens', async () => {
    render(
      <StrictMode>
        <App />
      </StrictMode>
    );
    await screen.findByText('Charlie');
    await act(async () => {});
    const bravo = card('Bravo');
    act(() => bravo.focus());
    fireEvent.keyDown(bravo, { key: 'c' });
    const dialog = expectModal('New issue');
    await waitFor(() => expect(document.activeElement?.tagName).toBe('INPUT'));
    expect(dialog.contains(document.activeElement)).toBe(true);
  });

  it('a drawer that finishes loading under the open palette does not take focus from it', async () => {
    await renderBoard();
    let release: (() => void) | null = null;
    const orig = (globalThis.fetch as unknown as { getMockImplementation: () => typeof fakeFetch }).getMockImplementation();
    (globalThis.fetch as unknown as { mockImplementation: (f: typeof fakeFetch) => void }).mockImplementation((i, init) =>
      String(i).includes('detail=1') && !release
        ? new Promise<Response>((r) => (release = () => r(orig(i, init))))
        : orig(i, init)
    );
    const bravo = card('Bravo');
    act(() => bravo.focus());
    fireEvent.keyDown(bravo, { key: 'Enter' });
    await waitFor(() => expect(release).not.toBeNull());
    fireEvent.keyDown(document.activeElement ?? window, { key: 'k', ctrlKey: true });
    const input = await screen.findByRole('textbox', { name: /Search issues or run a command/ });
    await waitFor(() => expect(document.activeElement).toBe(input));
    await act(async () => release!());
    await screen.findByRole('dialog', { name: /DEV-2/ });
    expect(document.activeElement).toBe(input);
    await userEvent.tab();
    expect(screen.getByRole('dialog', { name: 'Command palette' }).contains(document.activeElement)).toBe(true);
    // Closing both gives focus back to the card the drawer was opened from.
    await userEvent.keyboard('{Escape}');
    const drawer = await screen.findByRole('dialog', { name: /DEV-2/ });
    await waitFor(() => expect(drawer.contains(document.activeElement)).toBe(true));
    act(() => drawer.focus());
    await userEvent.keyboard('{Escape}');
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
    expect(document.activeElement).toBe(bravo);
  });

  it('Settings opened from the palette over the drawer takes focus and gives it back to the drawer', async () => {
    await renderBoard();
    act(() => card('Bravo').focus());
    fireEvent.keyDown(card('Bravo'), { key: 'Enter' });
    const drawer = await screen.findByRole('dialog', { name: /DEV-2/ });
    await waitFor(() => expect(drawer.contains(document.activeElement)).toBe(true));
    fireEvent.keyDown(document.activeElement ?? window, { key: 'k', ctrlKey: true });
    // The palette over the drawer keeps its own field's focus.
    const input = await screen.findByRole('textbox', { name: /Search issues or run a command/ });
    await waitFor(() => expect(document.activeElement).toBe(input));
    await userEvent.click(await screen.findByRole('button', { name: /Settings, API tokens . MCP config/ }));
    const settings = expectModal('Settings');
    await waitFor(() => expect(settings.contains(document.activeElement)).toBe(true));
    await expectTabTrapped(settings);
    await userEvent.keyboard('{Escape}');
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Settings' })).toBeNull());
    expect(drawer.contains(document.activeElement)).toBe(true);
  });
});

// The last part of Known gap 25: errors shown in the drawer and the palette
// are announced, and the same error again is announced again.
describe('error announcements', () => {
  // Makes matching requests fail with `error`.
  function refuse(match: (url: string, method: string) => boolean, status: number, error: string) {
    const orig = (globalThis.fetch as unknown as { getMockImplementation: () => typeof fakeFetch }).getMockImplementation();
    (globalThis.fetch as unknown as { mockImplementation: (f: typeof fakeFetch) => void }).mockImplementation((i, init) =>
      match(String(i), init?.method ?? 'GET') ? Promise.resolve(json(status, { error })) : orig(i, init)
    );
  }

  it('a refused link is announced as an alert, and again when it is refused again', async () => {
    await renderBoard();
    refuse((u, m) => m === 'POST' && u.includes('/links'), 400, 'validation error: cannot link an issue to itself');
    await userEvent.click(card('Bravo'));
    const drawer = await screen.findByRole('dialog', { name: /DEV-2/ });
    const field = within(drawer).getByPlaceholderText('DEV-…');
    await userEvent.type(field, 'DEV-2{Enter}');
    const alert = await within(drawer).findByRole('alert');
    expect(alert.textContent).toMatch(/cannot link an issue to itself/);
    // The same error again: the alert goes away and comes back, so it is read again.
    const first = alert;
    await userEvent.click(within(drawer).getByRole('button', { name: /Link/ }));
    await waitFor(() => expect(within(drawer).getByRole('alert')).not.toBe(first));
    expect(within(drawer).getByRole('alert').textContent).toMatch(/cannot link an issue to itself/);
  });

  it('a link error is not carried over to the next issue opened', async () => {
    await renderBoard();
    refuse((u, m) => m === 'POST' && u.includes('/links'), 400, 'validation error: cannot link an issue to itself');
    await userEvent.click(card('Bravo'));
    let drawer = await screen.findByRole('dialog', { name: /DEV-2/ });
    await userEvent.type(within(drawer).getByPlaceholderText('DEV-…'), 'DEV-2{Enter}');
    await within(drawer).findByRole('alert');
    act(() => drawer.focus());
    await userEvent.keyboard('{Escape}');
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
    await userEvent.click(card('Charlie'));
    drawer = await screen.findByRole('dialog', { name: /DEV-3/ });
    expect(within(drawer).queryByRole('alert')).toBeNull();
    expect((within(drawer).getByPlaceholderText('DEV-…') as HTMLInputElement).value).toBe('');
  });

  it('a refused checklist tick is announced as an alert', async () => {
    issues[1] = { ...issues[1], description: '- [ ] write docs' };
    await renderBoard();
    refuse((u, m) => m === 'POST' && u.includes('/checklist'), 409, 'conflict: the description changed');
    await userEvent.click(card('Bravo'));
    const drawer = await screen.findByRole('dialog', { name: /DEV-2/ });
    await userEvent.click(await within(drawer).findByRole('checkbox'));
    const alert = await within(drawer).findByRole('alert');
    expect(alert.textContent).toMatch(/description changed/);
    // Refused again: announced again.
    await userEvent.click(await within(drawer).findByRole('checkbox'));
    await waitFor(() => expect(within(drawer).getByRole('alert')).not.toBe(alert));
    expect(within(drawer).getByRole('alert').textContent).toMatch(/description changed/);
  });

  it('a palette search error is announced in a status region that was there before', async () => {
    await renderBoard();
    refuse((u) => u.includes('/api/search'), 400, 'validation error: unknown filter "bad:"');
    fireEvent.keyDown(window, { key: 'k', ctrlKey: true });
    const palette = screen.getByRole('dialog', { name: 'Command palette' });
    const status = within(palette).getByRole('status');
    expect(status.textContent).toBe('');
    await userEvent.type(within(palette).getByRole('textbox'), 'bad:x');
    await waitFor(() => expect(status.textContent).toMatch(/unknown filter/));
    await userEvent.clear(within(palette).getByRole('textbox'));
    await waitFor(() => expect(status.textContent).toBe(''));
  });
});

