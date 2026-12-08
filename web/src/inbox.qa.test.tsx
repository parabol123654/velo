// @vitest-environment jsdom
// QA for #7: the Inbox badge and list stay right across reconnects, races
// with the live stream, failed requests and deletions.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { act, cleanup, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { App } from './App';
import type { Issue, Notification } from './api';

const me = { id: 'u1', email: 'me@velo.dev', name: 'Me', role: 'admin', created_at: '' };
const project = { id: 'p1', key: 'DEV', name: 'Dev', description: '', issue_seq: 1, issue_count: 1, open_issue_count: 1, created_at: '' };
const todo = { id: 's1', project_id: 'p1', name: 'Todo', category: 'unstarted', color: '#888', position: 1 };
const alpha = {
  id: 'i1', project_id: 'p1', project_key: 'DEV', number: 1, identifier: 'DEV-1', title: 'Alpha', description: '',
  state_id: 's1', state_name: 'Todo', state_category: 'unstarted', state_color: '#888', priority: 0,
  creator_id: 'u1', creator_name: 'Me', position: 1000, labels: [], sub_issue_count: 0, sub_issue_done_count: 0,
  comment_count: 0, blocked_by_count: 0, created_at: '', updated_at: '',
} as unknown as Issue;

const note = (id: string, kind: string, extra: Partial<Notification> = {}): Notification => ({
  id, user_id: 'u1', issue_id: 'i1', identifier: 'DEV-1', title: 'Alpha', project_id: 'p1', project_key: 'DEV',
  actor_id: 'u2', actor_name: 'Bob', kind, created_at: '2026-12-06T10:00:00Z', ...extra,
});

let notifications: Notification[];
let calls: { method: string; url: string; body?: unknown }[];
// When set, GET /api/notifications waits for it and answers with what it resolves to.
let listGate: Promise<Notification[]> | null;
let failRead: boolean;
let failWatch: boolean;

const json = (status: number, body: unknown) =>
  new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });
const unreadOf = (ns: Notification[]) => ns.filter((n) => !n.read_at).length;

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
  if (path === '/api/projects/DEV') return json(200, { project, states: [todo], labels: [], cycles: [] });
  if (path === '/api/search') return json(200, []);
  if (path === '/api/issues' && method === 'GET') return json(200, [alpha]);
  if (path === '/api/notifications') {
    if (listGate) {
      const snap = await listGate;
      return json(200, { notifications: snap, unread_count: unreadOf(snap) });
    }
    return json(200, { notifications, unread_count: unreadOf(notifications) });
  }
  if (path === '/api/notifications/read' && method === 'POST') {
    if (failRead) return json(500, { error: 'internal server error' });
    const b = body as { ids?: string[]; all?: boolean };
    notifications = notifications.map((n) => (b.all || b.ids?.includes(n.id) ? { ...n, read_at: '2026-12-06T11:00:00Z' } : n));
    return json(200, { unread_count: unreadOf(notifications) });
  }
  if (path === '/api/issues/DEV-1/watch') {
    if (failWatch) return json(403, { error: 'forbidden: nope' });
    return json(200, { watching: method === 'PUT' });
  }
  if (path === '/api/issues/DEV-1' && url.searchParams.get('detail'))
    return json(200, { issue: alpha, comments: [], activities: [], watching: true });
  return json(404, { error: `fake API: no ${method} ${path}` });
}

let es: FakeEventSource | null;
class FakeEventSource {
  onmessage: ((e: MessageEvent) => void) | null = null;
  onerror: (() => void) | null = null;
  listeners: Record<string, (() => void)[]> = {};
  constructor() {
    es = this; // eslint-disable-line @typescript-eslint/no-this-alias
  }
  addEventListener(type: string, f: () => void) {
    (this.listeners[type] ??= []).push(f);
  }
  close() {}
  fire(type: string) {
    (this.listeners[type] ?? []).forEach((f) => f());
  }
}

beforeEach(() => {
  notifications = [note('n2', 'state'), note('n1', 'comment')];
  calls = [];
  listGate = null;
  failRead = false;
  failWatch = false;
  es = null;
  vi.stubGlobal('fetch', vi.fn(fakeFetch));
  vi.stubGlobal('EventSource', FakeEventSource);
  vi.stubGlobal('alert', vi.fn());
});
afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

const inboxButton = () => screen.getByRole('button', { name: /^Inbox/ });
const badge = () => (inboxButton().textContent ?? '').replace(/\D/g, '');
const send = (ev: unknown) =>
  act(() => {
    es!.onmessage!({ data: JSON.stringify(ev) } as MessageEvent);
  });

async function ready() {
  render(<App />);
  await screen.findByText('Alpha');
  await waitFor(() => expect(badge()).toBe('2'));
}

describe('Inbox QA', () => {
  it('recounts the badge from the server after the stream reconnects', async () => {
    await ready();
    act(() => es!.fire('connected'));
    act(() => es!.onerror!());
    // Missed while disconnected: one new, and n2 read in another tab.
    notifications = [note('n3', 'assigned'), { ...note('n2', 'state'), read_at: '2026-12-06T10:30:00Z' }, note('n1', 'comment')];
    act(() => es!.fire('connected'));
    await waitFor(() => expect(badge()).toBe('2'));
    await userEvent.click(inboxButton());
    const list = await screen.findByRole('list', { name: 'Notifications' });
    expect(within(list).getByText(/changed the assignee of/)).toBeTruthy();
    expect(within(list).getAllByLabelText('unread')).toHaveLength(2);
  });

  it('keeps a live notification that arrives while the inbox is still loading', async () => {
    let release!: (ns: Notification[]) => void;
    listGate = new Promise((r) => (release = r));
    const snapshot = [...notifications]; // what the server had when it answered
    render(<App />);
    await screen.findByText('Alpha');
    await waitFor(() => expect(es).not.toBeNull());
    send({ type: 'notification.created', payload: note('n3', 'assigned') });
    await act(async () => release(snapshot));
    // Before the answer the badge shows 1 (the live one); after it, the
    // snapshot's 2 plus the live one. It never shows 3 by accident.
    await waitFor(() => expect(badge()).toBe('3'));
    await userEvent.click(inboxButton());
    expect(await screen.findByText(/changed the assignee of/)).toBeTruthy();
  });

  it('drops a live notification whose issue is deleted while the inbox is loading', async () => {
    let release!: (ns: Notification[]) => void;
    listGate = new Promise((r) => (release = r));
    const snapshot = [...notifications];
    render(<App />);
    await screen.findByText('Alpha');
    await waitFor(() => expect(es).not.toBeNull());
    send({ type: 'notification.created', payload: note('n3', 'assigned', { issue_id: 'i9', identifier: 'DEV-9', title: 'Gone' }) });
    send({ type: 'issue.deleted', payload: { id: 'i9', identifier: 'DEV-9' } });
    await act(async () => release(snapshot));
    await waitFor(() => expect(badge()).toBe('2'));
    await userEvent.click(inboxButton());
    expect(screen.queryByText('Gone')).toBeNull();
  });

  it('keeps a live notification when two reloads overlap and the older answers first', async () => {
    await ready();
    act(() => es!.fire('connected'));
    const snapshot = [...notifications];
    let releaseA!: (ns: Notification[]) => void;
    listGate = new Promise((r) => (releaseA = r));
    act(() => es!.onerror!());
    act(() => es!.fire('connected')); // reload A
    let releaseB!: (ns: Notification[]) => void;
    listGate = new Promise((r) => (releaseB = r));
    act(() => es!.onerror!());
    act(() => es!.fire('connected')); // reload B
    await act(async () => releaseA(snapshot));
    send({ type: 'notification.created', payload: note('n3', 'assigned') });
    await act(async () => releaseB(snapshot)); // B's answer predates n3
    await waitFor(() => expect(badge()).toBe('3'));
    await userEvent.click(inboxButton());
    expect(await screen.findByText(/changed the assignee of/)).toBeTruthy();
  });

  it('counts a new notification after mark all read', async () => {
    await ready();
    await userEvent.click(inboxButton());
    await userEvent.click(await screen.findByRole('button', { name: 'Mark all read' }));
    await waitFor(() => expect(badge()).toBe(''));
    send({ type: 'notification.created', payload: note('n3', 'comment') });
    await waitFor(() => expect(badge()).toBe('1'));
    const list = screen.getByRole('list', { name: 'Notifications' });
    expect(within(list).getAllByLabelText('unread')).toHaveLength(1);
  });

  it('keeps the list and the badge in agreement when mark all read fails', async () => {
    failRead = true;
    await ready();
    await userEvent.click(inboxButton());
    await userEvent.click(await screen.findByRole('button', { name: 'Mark all read' }));
    await waitFor(() => expect(window.alert).toHaveBeenCalled());
    const list = screen.getByRole('list', { name: 'Notifications' });
    const dots = within(list).queryAllByLabelText('unread').length;
    expect(String(dots || '')).toBe(badge());
  });

  it('leaves the count alone when a deleted issue had only read notifications', async () => {
    notifications = [note('n3', 'comment', { issue_id: 'i9', identifier: 'DEV-9', title: 'Gone', read_at: '2026-12-06T10:00:00Z' }), ...notifications];
    await ready();
    send({ type: 'issue.deleted', payload: { id: 'i9', identifier: 'DEV-9' } });
    expect(badge()).toBe('2');
    await userEvent.click(inboxButton());
    expect(screen.queryByText('Gone')).toBeNull();
  });

  it('counts a notification from another project without reloading the board', async () => {
    await ready();
    const loads = calls.filter((c) => c.url.startsWith('/api/projects')).length;
    send({ type: 'notification.created', payload: note('n9', 'state', { issue_id: 'o1', identifier: 'OPS-1', title: 'Ops thing', project_id: 'p2', project_key: 'OPS' }) });
    await waitFor(() => expect(badge()).toBe('3'));
    await new Promise((r) => setTimeout(r, 400)); // past the reload debounce
    expect(calls.filter((c) => c.url.startsWith('/api/projects')).length).toBe(loads);
  });

  it('keeps the Watch button as it was when the request fails', async () => {
    failWatch = true;
    render(<App />);
    await userEvent.click(await screen.findByText('Alpha'));
    await userEvent.click(await screen.findByRole('button', { name: 'Unwatch' }));
    // The refusal is shown in the drawer (an alert), not in a browser dialog.
    await waitFor(() => expect(screen.getByRole('alert').textContent).toMatch(/nope/));
    expect(screen.getByRole('button', { name: 'Unwatch' })).toBeTruthy();
  });

  it('opening an already read notification sends no mark-read request', async () => {
    notifications = [{ ...note('n1', 'comment'), read_at: '2026-12-06T10:00:00Z' }, note('n2', 'state')];
    render(<App />);
    await screen.findByText('Alpha');
    await waitFor(() => expect(badge()).toBe('1'));
    await userEvent.click(inboxButton());
    await userEvent.click(await screen.findByText(/commented on/));
    await waitFor(() => expect(calls.some((c) => c.url === '/api/issues/DEV-1?detail=1')).toBe(true));
    expect(calls.filter((c) => c.url === '/api/notifications/read')).toHaveLength(0);
    expect(badge()).toBe('1');
  });
});
