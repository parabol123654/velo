// @vitest-environment jsdom
// #7: the Inbox (unread count, open marks read, mark all read, live updates)
// and the drawer's Watch/Unwatch toggle.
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
let watching: boolean;
let calls: { method: string; url: string; body?: unknown }[];

const json = (status: number, body: unknown) =>
  new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });
const unread = () => notifications.filter((n) => !n.read_at).length;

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
  if (path === '/api/notifications') return json(200, { notifications, unread_count: unread() });
  if (path === '/api/notifications/read' && method === 'POST') {
    const b = body as { ids?: string[]; all?: boolean };
    notifications = notifications.map((n) => (b.all || b.ids?.includes(n.id) ? { ...n, read_at: '2026-12-06T11:00:00Z' } : n));
    return json(200, { unread_count: unread() });
  }
  if (path === '/api/issues/DEV-1/watch') {
    watching = method === 'PUT';
    return json(200, { watching });
  }
  if (path === '/api/issues/DEV-1' && url.searchParams.get('detail'))
    return json(200, { issue: alpha, comments: [], activities: [], watching });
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

beforeEach(() => {
  notifications = [note('n2', 'state'), note('n1', 'comment')];
  watching = true;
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

const inboxButton = () => screen.getByRole('button', { name: /^Inbox/ });
const reads = () => calls.filter((c) => c.method === 'POST' && c.url === '/api/notifications/read');

describe('Inbox', () => {
  it('shows the unread count, opens an item and marks it read', async () => {
    render(<App />);
    await screen.findByText('Alpha');
    await waitFor(() => expect(inboxButton().textContent).toContain('2'));

    await userEvent.click(inboxButton());
    const list = await screen.findByRole('list', { name: 'Notifications' });
    expect(within(list).getByText(/commented on/)).toBeTruthy();
    expect(within(list).getByText(/changed the state of/)).toBeTruthy();

    await userEvent.click(within(list).getByText(/commented on/));
    await waitFor(() => expect(reads()).toHaveLength(1));
    expect(reads()[0].body).toEqual({ ids: ['n1'] });
    await waitFor(() => expect(calls.some((c) => c.url === '/api/issues/DEV-1?detail=1')).toBe(true));
    await waitFor(() => expect(inboxButton().textContent).toContain('1'));
  });

  it('marks all read', async () => {
    render(<App />);
    await screen.findByText('Alpha');
    await userEvent.click(inboxButton());
    await userEvent.click(await screen.findByRole('button', { name: 'Mark all read' }));
    await waitFor(() => expect(reads()).toHaveLength(1));
    expect(reads()[0].body).toEqual({ all: true });
    await waitFor(() => expect(inboxButton().textContent).not.toMatch(/\d/));
  });

  it('adds a notification from the live stream without reloading the workspace', async () => {
    render(<App />);
    await screen.findByText('Alpha');
    await waitFor(() => expect(inboxButton().textContent).toContain('2'));
    const loads = calls.filter((c) => c.url.startsWith('/api/projects')).length;
    act(() => {
      es!.onmessage!({ data: JSON.stringify({ type: 'notification.created', payload: note('n3', 'assigned') }) } as MessageEvent);
    });
    await waitFor(() => expect(inboxButton().textContent).toContain('3'));
    await new Promise((r) => setTimeout(r, 400)); // past the reload debounce
    expect(calls.filter((c) => c.url.startsWith('/api/projects')).length).toBe(loads);
    await userEvent.click(inboxButton());
    expect(await screen.findByText(/changed the assignee of/)).toBeTruthy();
  });
});

describe('Watch toggle', () => {
  it('unwatches and watches the open issue', async () => {
    render(<App />);
    await userEvent.click(await screen.findByText('Alpha'));
    await userEvent.click(await screen.findByRole('button', { name: 'Unwatch' }));
    await waitFor(() => expect(calls.some((c) => c.method === 'DELETE' && c.url === '/api/issues/DEV-1/watch')).toBe(true));
    await userEvent.click(await screen.findByRole('button', { name: 'Watch' }));
    await waitFor(() => expect(calls.some((c) => c.method === 'PUT' && c.url === '/api/issues/DEV-1/watch')).toBe(true));
    expect(await screen.findByRole('button', { name: 'Unwatch' })).toBeTruthy();
  });
});
