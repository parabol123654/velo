// @vitest-environment jsdom
// #5: due dates on cards and in the list, set in the drawer and the new issue form.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { App } from './App';
import type { Issue } from './api';
import { isOverdue, localToday } from './due';
import { describeActivity } from './api';

const me = { id: 'u1', email: 'me@velo.dev', name: 'Me', role: 'admin', created_at: '' };
const project = { id: 'p1', key: 'DEV', name: 'Dev', description: '', issue_seq: 3, issue_count: 3, open_issue_count: 3, created_at: '' };
const todo = { id: 's1', project_id: 'p1', name: 'Todo', category: 'unstarted', color: '#888', position: 1 };
const done = { id: 's2', project_id: 'p1', name: 'Done', category: 'completed', color: '#0a0', position: 2 };

const issue = (n: number, title: string, extra: Partial<Issue> = {}): Issue => ({
  id: `i${n}`, project_id: 'p1', project_key: 'DEV', number: n, identifier: `DEV-${n}`, title, description: '',
  state_id: 's1', state_name: 'Todo', state_category: 'unstarted', state_color: '#888', priority: 0,
  creator_id: 'u1', creator_name: 'Me', position: n * 1000, labels: [], sub_issue_count: 0, sub_issue_done_count: 0,
  comment_count: 0, blocked_by_count: 0, created_at: '', updated_at: '', ...extra,
} as Issue);

let issues: Issue[];
let calls: { method: string; url: string; body?: unknown }[];
// When set, PATCH replies wait for it.
let patchGate: Promise<void> | null;

const json = (status: number, body: unknown) =>
  new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });

async function fakeFetch(input: RequestInfo | URL, init?: RequestInit): Promise<Response> {
  const url = new URL(String(input), 'http://velo.test');
  const method = init?.method ?? 'GET';
  const body = init?.body ? JSON.parse(String(init.body)) : undefined;
  calls.push({ method, url: url.pathname + url.search, body });
  const path = url.pathname;
  if (path === '/api/auth/status') return json(200, { has_users: true, user: me });
  if (path === '/api/projects') return json(200, [project]);
  if (path === '/api/users') return json(200, [me]);
  if (path === '/api/filters') return json(200, []);
  if (path === '/api/projects/DEV') return json(200, { project, states: [todo, done], labels: [], cycles: [] });
  if (path === '/api/issues' && method === 'GET') return json(200, issues);
  if (path === '/api/issues' && method === 'POST') return json(201, issue(9, (body as { title: string }).title, body as Partial<Issue>));
  const m = path.match(/^\/api\/issues\/(DEV-\d+)$/);
  if (m && method === 'PATCH') {
    if (patchGate) await patchGate;
    const cur = issues.find((i) => i.identifier === m[1])!;
    const next = { ...cur, ...(body as object) } as Issue;
    if (next.due_date === '') delete next.due_date;
    return json(200, next);
  }
  if (m && url.searchParams.get('detail')) {
    const cur = issues.find((i) => i.identifier === m[1])!;
    const activities = [
      { id: `a${cur.id}`, issue_id: cur.id, actor_id: 'u1', actor_name: 'Me', action: 'updated', field: 'title', old_value: '', new_value: `${cur.title} activity`, created_at: '' },
    ];
    return json(200, { issue: cur, comments: [], activities });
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
    issue(1, 'Late', { due_date: '2000-01-01' }),
    issue(2, 'Later', { due_date: '2999-12-31' }),
    issue(3, 'Finished', { due_date: '2000-01-01', state_id: 's2', state_name: 'Done', state_category: 'completed' }),
    issue(4, 'Undated'),
  ];
  calls = [];
  patchGate = null;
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
  await screen.findByText('Undated');
}

const card = (title: string) => screen.getByText(title).closest('[draggable]') as HTMLElement;

describe('isOverdue', () => {
  it('is due before today and not finished', () => {
    expect(isOverdue({ due_date: '2026-06-14', state_category: 'started' }, '2026-06-15')).toBe(true);
    expect(isOverdue({ due_date: '2026-06-15', state_category: 'started' }, '2026-06-15')).toBe(false);
    expect(isOverdue({ due_date: '2026-06-14', state_category: 'completed' }, '2026-06-15')).toBe(false);
    expect(isOverdue({ due_date: '2026-06-14', state_category: 'canceled' }, '2026-06-15')).toBe(false);
    expect(isOverdue({ state_category: 'started' }, '2026-06-15')).toBe(false);
  });
  it('localToday is the local date as YYYY-MM-DD', () => {
    expect(localToday(new Date(2026, 0, 5, 23, 30))).toBe('2026-01-05');
  });
});

describe('due date activity', () => {
  it('reads as a due date change', () => {
    expect(describeActivity({ action: 'updated', field: 'due_date', old_value: '', new_value: '2026-12-31' })).toBe(
      'changed due date from "none" to "2026-12-31"'
    );
  });
});

describe('due dates on the board and in the list', () => {
  it('cards show the due date, and mark it overdue only for unfinished issues', async () => {
    await renderBoard();
    expect(within(card('Late')).getByLabelText('Due 2000-01-01, overdue')).toBeTruthy();
    expect(within(card('Later')).getByLabelText('Due 2999-12-31')).toBeTruthy();
    expect(within(card('Finished')).getByLabelText('Due 2000-01-01')).toBeTruthy();
    expect(within(card('Undated')).queryByLabelText(/^Due /)).toBeNull();
  });

  it('the list shows the due date too', async () => {
    await renderBoard();
    await userEvent.click(screen.getByRole('button', { name: /All Issues/ }));
    await waitFor(() => expect(screen.getByLabelText('Due 2000-01-01, overdue')).toBeTruthy());
    expect(screen.getByLabelText('Due 2999-12-31')).toBeTruthy();
  });
});

describe('setting a due date', () => {
  const patchBodies = () => calls.filter((c) => c.method === 'PATCH').map((c) => c.body);

  it('the drawer sets and clears it with one PATCH of due_date on blur', async () => {
    await renderBoard();
    await userEvent.click(screen.getByText('Undated'));
    const input = (await screen.findByLabelText('Due date')) as HTMLInputElement;
    expect(input.value).toBe('');
    fireEvent.change(input, { target: { value: '2026-12-31' } });
    fireEvent.blur(input);
    await waitFor(() => expect(patchBodies()).toEqual([{ due_date: '2026-12-31' }]));
    await waitFor(() => expect((screen.getByLabelText('Due date') as HTMLInputElement).value).toBe('2026-12-31'));
    fireEvent.change(screen.getByLabelText('Due date'), { target: { value: '' } });
    fireEvent.blur(screen.getByLabelText('Due date'));
    await waitFor(() => expect(patchBodies()).toEqual([{ due_date: '2026-12-31' }, { due_date: '' }]));
  });

  // Typing a year in a date input fires a change per digit (0002-, 0020-,
  // 0202-, 2026-): none of them may reach the server, and the value typed so
  // far must stay in the input.
  it('typing sends nothing until blur, then one PATCH with the final value', async () => {
    await renderBoard();
    await userEvent.click(screen.getByText('Undated'));
    const input = (await screen.findByLabelText('Due date')) as HTMLInputElement;
    for (const v of ['0002-12-31', '0020-12-31', '0202-12-31', '2026-12-31']) {
      fireEvent.change(input, { target: { value: v } });
      expect(input.value).toBe(v);
    }
    await new Promise((r) => setTimeout(r, 50));
    expect(patchBodies()).toEqual([]);
    fireEvent.blur(input);
    await waitFor(() => expect(patchBodies()).toEqual([{ due_date: '2026-12-31' }]));
  });

  // Clicking card B blurs A's date input, so A's save is still in flight
  // when B opens: its late reply must not pull A back into the drawer.
  it("a late reply to A's save does not replace B in the drawer", async () => {
    await renderBoard();
    await userEvent.click(screen.getByText('Undated'));
    const input = (await screen.findByLabelText('Due date')) as HTMLInputElement;
    let release!: () => void;
    patchGate = new Promise((r) => (release = r));
    fireEvent.change(input, { target: { value: '2026-12-31' } });
    fireEvent.blur(input);
    await waitFor(() => expect(patchBodies()).toEqual([{ due_date: '2026-12-31' }]));
    await userEvent.click(within(card('Later')).getByText('Later'));
    await waitFor(() => expect((screen.getByLabelText('Due date') as HTMLInputElement).value).toBe('2999-12-31'));
    release();
    patchGate = null;
    await new Promise((r) => setTimeout(r, 50));
    expect((screen.getByLabelText('Due date') as HTMLInputElement).value).toBe('2999-12-31');
    expect(screen.queryByText(/Later activity/)).toBeTruthy();
    expect(screen.queryByText(/Undated activity/)).toBeNull();
    fireEvent.change(screen.getByLabelText('Due date'), { target: { value: '2999-01-01' } });
    fireEvent.blur(screen.getByLabelText('Due date'));
    await waitFor(() => expect(calls.filter((c) => c.method === 'PATCH').map((c) => c.url)).toEqual(['/api/issues/DEV-4', '/api/issues/DEV-2']));
  });

  it('Enter saves the date', async () => {
    await renderBoard();
    await userEvent.click(screen.getByText('Undated'));
    const input = (await screen.findByLabelText('Due date')) as HTMLInputElement;
    fireEvent.change(input, { target: { value: '2027-02-01' } });
    fireEvent.keyDown(input, { key: 'Enter' });
    await waitFor(() => expect(patchBodies()).toEqual([{ due_date: '2027-02-01' }]));
  });

  it('no PATCH when the date did not change', async () => {
    await renderBoard();
    await userEvent.click(screen.getByText('Later'));
    const input = (await screen.findByLabelText('Due date')) as HTMLInputElement;
    expect(input.value).toBe('2999-12-31');
    fireEvent.change(input, { target: { value: '2999-01-01' } });
    fireEvent.change(input, { target: { value: '2999-12-31' } });
    fireEvent.blur(input);
    fireEvent.focus(input);
    fireEvent.blur(input);
    await new Promise((r) => setTimeout(r, 50));
    expect(patchBodies()).toEqual([]);
  });

  it('the new issue form sends due_date, and leaves it out when empty', async () => {
    await renderBoard();
    await userEvent.keyboard('c');
    await userEvent.type(await screen.findByPlaceholderText(/title/i), 'Dated');
    fireEvent.change(screen.getByLabelText('Due date'), { target: { value: '2027-03-01' } });
    await userEvent.click(screen.getByRole('button', { name: /Create Issue/ }));
    await waitFor(() => expect(calls.find((c) => c.method === 'POST' && c.url === '/api/issues')).toBeTruthy());
    expect((calls.find((c) => c.method === 'POST' && c.url === '/api/issues')!.body as { due_date?: string }).due_date).toBe('2027-03-01');

    await userEvent.keyboard('c');
    await userEvent.type(await screen.findByPlaceholderText(/title/i), 'Plain');
    expect((screen.getByLabelText('Due date') as HTMLInputElement).value).toBe('');
    await userEvent.click(screen.getByRole('button', { name: /Create Issue/ }));
    await waitFor(() => expect(calls.filter((c) => c.method === 'POST' && c.url === '/api/issues')).toHaveLength(2));
    expect(calls.filter((c) => c.method === 'POST' && c.url === '/api/issues')[1].body).not.toHaveProperty('due_date');
  });
});
