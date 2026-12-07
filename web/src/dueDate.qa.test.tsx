// @vitest-environment jsdom
// QA for #5: due dates in the web UI. Overdue at the edges of the local day,
// for finished issues, after live events; the drawer field on blur, Enter and
// while a save is in flight.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { App } from './App';
import type { Issue } from './api';
import { isOverdue, localToday } from './due';

const me = { id: 'u1', email: 'me@velo.dev', name: 'Me', role: 'admin', created_at: '' };
const project = { id: 'p1', key: 'DEV', name: 'Dev', description: '', issue_seq: 5, issue_count: 5, open_issue_count: 5, created_at: '' };
const todo = { id: 's1', project_id: 'p1', name: 'Todo', category: 'unstarted', color: '#888', position: 1 };
const done = { id: 's2', project_id: 'p1', name: 'Done', category: 'completed', color: '#0a0', position: 2 };
const canceled = { id: 's3', project_id: 'p1', name: 'Canceled', category: 'canceled', color: '#a00', position: 3 };

const issue = (n: number, title: string, extra: Partial<Issue> = {}): Issue =>
  ({
    id: `i${n}`, project_id: 'p1', project_key: 'DEV', number: n, identifier: `DEV-${n}`, title, description: '',
    state_id: 's1', state_name: 'Todo', state_category: 'unstarted', state_color: '#888', priority: 0,
    creator_id: 'u1', creator_name: 'Me', position: n * 1000, labels: [], sub_issue_count: 0, sub_issue_done_count: 0,
    comment_count: 0, blocked_by_count: 0, created_at: '', updated_at: '', ...extra,
  }) as Issue;

let issues: Issue[];
let calls: { method: string; url: string; body?: unknown }[];
let patchGate: Promise<void> | null;
let es: { onmessage: ((e: MessageEvent) => void) | null } | null;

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
  if (path === '/api/projects/DEV') return json(200, { project, states: [todo, done, canceled], labels: [], cycles: [] });
  if (path === '/api/issues' && method === 'GET') return json(200, issues);
  const m = path.match(/^\/api\/issues\/(DEV-\d+)$/);
  if (m && method === 'PATCH') {
    if (patchGate) await patchGate;
    const idx = issues.findIndex((i) => i.identifier === m[1]);
    const next = { ...issues[idx], ...(body as object) } as Issue;
    if (next.due_date === '') delete next.due_date;
    issues[idx] = next;
    return json(200, next);
  }
  if (m) {
    const cur = issues.find((i) => i.identifier === m[1])!;
    if (url.searchParams.get('detail')) return json(200, { issue: cur, comments: [], activities: [] });
    return json(200, cur);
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

const send = (type: string, payload: unknown) =>
  es!.onmessage!({ data: JSON.stringify({ type, project_id: 'p1', payload }) } as MessageEvent);

beforeEach(() => {
  // Local 2026-06-15 00:30: early in the local day, whatever the zone, so a
  // check against the UTC date would differ in zones east of UTC.
  vi.useFakeTimers({ toFake: ['Date'] });
  vi.setSystemTime(new Date(2026, 5, 15, 0, 30));
  issues = [
    issue(1, 'Yesterday', { due_date: '2026-06-14' }),
    issue(2, 'Today', { due_date: '2026-06-15' }),
    issue(3, 'Tomorrow', { due_date: '2026-06-16' }),
    issue(4, 'Past done', { due_date: '2026-06-01', state_id: 's2', state_name: 'Done', state_category: 'completed' }),
    issue(5, 'Past canceled', { due_date: '2026-06-01', state_id: 's3', state_name: 'Canceled', state_category: 'canceled' }),
  ];
  calls = [];
  patchGate = null;
  es = null;
  vi.stubGlobal('fetch', vi.fn(fakeFetch));
  vi.stubGlobal('EventSource', FakeEventSource);
});
afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

async function renderBoard() {
  render(<App />);
  await screen.findByText('Past canceled');
}
const card = (title: string) =>
  screen.getAllByText(title).map((e) => e.closest('[draggable]')).find(Boolean) as HTMLElement;
const badge = (title: string) => within(card(title)).queryByLabelText(/^Due /);
const patchBodies = () => calls.filter((c) => c.method === 'PATCH').map((c) => c.body);

describe('overdue edges', () => {
  it('localToday follows the local day at both ends', () => {
    expect(localToday(new Date(2026, 5, 15, 0, 0, 0))).toBe('2026-06-15');
    expect(localToday(new Date(2026, 5, 15, 23, 59, 59, 999))).toBe('2026-06-15');
    expect(localToday(new Date(2024, 1, 29, 12))).toBe('2024-02-29');
    expect(localToday(new Date(2026, 11, 31, 23, 59))).toBe('2026-12-31');
    expect(localToday(new Date(2027, 0, 1, 0, 0))).toBe('2027-01-01');
    expect(localToday()).toBe('2026-06-15');
  });

  it('isOverdue at year and leap boundaries', () => {
    expect(isOverdue({ due_date: '2026-12-31', state_category: 'started' }, '2027-01-01')).toBe(true);
    expect(isOverdue({ due_date: '2024-02-29', state_category: 'backlog' }, '2024-03-01')).toBe(true);
    expect(isOverdue({ due_date: '2024-02-29', state_category: 'backlog' }, '2024-02-29')).toBe(false);
    expect(isOverdue({ due_date: '', state_category: 'started' }, '2027-01-01')).toBe(false);
  });

  it('cards: yesterday is overdue, today and tomorrow are not, finished ones never', async () => {
    await renderBoard();
    expect(badge('Yesterday')?.getAttribute('aria-label')).toBe('Due 2026-06-14, overdue');
    expect(badge('Today')?.getAttribute('aria-label')).toBe('Due 2026-06-15');
    expect(badge('Tomorrow')?.getAttribute('aria-label')).toBe('Due 2026-06-16');
    expect(badge('Past done')?.getAttribute('aria-label')).toBe('Due 2026-06-01');
    expect(badge('Past canceled')?.getAttribute('aria-label')).toBe('Due 2026-06-01');
  });

  it('at the last minute of the local day, today is still not overdue', async () => {
    vi.setSystemTime(new Date(2026, 5, 15, 23, 59, 30));
    await renderBoard();
    expect(badge('Today')?.getAttribute('aria-label')).toBe('Due 2026-06-15');
    expect(badge('Yesterday')?.getAttribute('aria-label')).toBe('Due 2026-06-14, overdue');
  });
});

describe('live events', () => {
  it('a cleared date removes the badge; finishing an overdue issue drops the highlight', async () => {
    await renderBoard();
    const { due_date: _drop, ...cleared } = issues[2]; // eslint-disable-line @typescript-eslint/no-unused-vars
    send('issue.updated', cleared);
    await waitFor(() => expect(badge('Tomorrow')).toBeNull());
    send('issue.updated', { ...issues[0], state_id: 's2', state_name: 'Done', state_category: 'completed' });
    await waitFor(() => expect(badge('Yesterday')?.getAttribute('aria-label')).toBe('Due 2026-06-14'));
    send('issue.updated', { ...issues[1], due_date: '2026-06-10' });
    await waitFor(() => expect(badge('Today')?.getAttribute('aria-label')).toBe('Due 2026-06-10, overdue'));
  });

  it('the drawer shows a date changed elsewhere, but keeps a date being typed', async () => {
    await renderBoard();
    await userEvent.click(screen.getByText('Tomorrow'));
    const input = () => screen.getByLabelText('Due date') as HTMLInputElement;
    await waitFor(() => expect(input().value).toBe('2026-06-16'));
    issues[2] = { ...issues[2], due_date: '2026-07-01' };
    send('issue.updated', issues[2]);
    await waitFor(() => expect(input().value).toBe('2026-07-01'));
    fireEvent.change(input(), { target: { value: '2026-08-08' } });
    issues[2] = { ...issues[2], title: 'Tomorrow renamed' };
    send('issue.updated', issues[2]);
    await screen.findAllByText('Tomorrow renamed');
    expect(input().value).toBe('2026-08-08');
    fireEvent.blur(input());
    await waitFor(() => expect(patchBodies()).toEqual([{ due_date: '2026-08-08' }]));
  });
});

// The overdue note the drawer's due date field is described by, or null.
function overdueNote(): string | null {
  const id = screen.getByLabelText('Due date').getAttribute('aria-describedby');
  const el = id ? document.getElementById(id) : null;
  if (!el) return null;
  expect(el.querySelector('[data-glyph]')).not.toBeNull();
  return el.textContent;
}

describe('drawer field', () => {
  it('the drawer field is marked overdue (glyph and word) only when overdue', async () => {
    await renderBoard();
    await userEvent.click(screen.getByText('Yesterday'));
    await waitFor(() => expect((screen.getByLabelText('Due date') as HTMLInputElement).value).toBe('2026-06-14'));
    expect(overdueNote()).toBe('Overdue');
    await userEvent.click(within(card('Past done')).getByText('Past done'));
    await waitFor(() => expect((screen.getByLabelText('Due date') as HTMLInputElement).value).toBe('2026-06-01'));
    expect(overdueNote()).toBeNull();
    await userEvent.click(within(card('Today')).getByText('Today'));
    await waitFor(() => expect((screen.getByLabelText('Due date') as HTMLInputElement).value).toBe('2026-06-15'));
    expect(overdueNote()).toBeNull();
  });

  it('Enter then blur sends one PATCH, even while the first is in flight', async () => {
    await renderBoard();
    await userEvent.click(screen.getByText('Tomorrow'));
    const input = (await screen.findByLabelText('Due date')) as HTMLInputElement;
    await waitFor(() => expect(input.value).toBe('2026-06-16'));
    let release!: () => void;
    patchGate = new Promise((r) => (release = r));
    fireEvent.change(input, { target: { value: '2026-09-09' } });
    fireEvent.keyDown(input, { key: 'Enter' });
    fireEvent.blur(input);
    fireEvent.focus(input);
    fireEvent.blur(input);
    await new Promise((r) => setTimeout(r, 30));
    release();
    await waitFor(() => expect(issues[2].due_date).toBe('2026-09-09'));
    await new Promise((r) => setTimeout(r, 30));
    expect(patchBodies()).toEqual([{ due_date: '2026-09-09' }]);
  });

  // While the save is in flight the field must keep showing the date just
  // chosen, not jump back to the old one until the reply arrives.
  it('the chosen date stays in the field while its save is in flight', async () => {
    await renderBoard();
    await userEvent.click(screen.getByText('Tomorrow'));
    const input = () => screen.getByLabelText('Due date') as HTMLInputElement;
    await waitFor(() => expect(input().value).toBe('2026-06-16'));
    let release!: () => void;
    patchGate = new Promise((r) => (release = r));
    fireEvent.change(input(), { target: { value: '2026-09-09' } });
    fireEvent.blur(input());
    await waitFor(() => expect(patchBodies()).toEqual([{ due_date: '2026-09-09' }]));
    const during = input().value;
    release();
    await waitFor(() => expect(input().value).toBe('2026-09-09'));
    expect(during).toBe('2026-09-09');
  });

  it('clearing a date with the field emptied sends "" and removes the card badge', async () => {
    await renderBoard();
    await userEvent.click(screen.getByText('Yesterday'));
    const input = () => screen.getByLabelText('Due date') as HTMLInputElement;
    await waitFor(() => expect(input().value).toBe('2026-06-14'));
    fireEvent.change(input(), { target: { value: '' } });
    fireEvent.keyDown(input(), { key: 'Enter' });
    await waitFor(() => expect(patchBodies()).toEqual([{ due_date: '' }]));
    // The board learns of it through the server's live event.
    send('issue.updated', issues[0]);
    await waitFor(() => expect(badge('Yesterday')).toBeNull());
    expect(input().value).toBe('');
  });
});
