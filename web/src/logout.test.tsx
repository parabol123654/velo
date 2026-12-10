// @vitest-environment jsdom
// A sign-out the server refuses (a large import holds the database, gap 34)
// is shown, and the user stays signed in, as the session still is.
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { cleanup, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { App } from './App';

const me = { id: 'u1', email: 'me@velo.dev', name: 'Me', role: 'admin', created_at: '' };
const project = { id: 'p1', key: 'DEV', name: 'Dev', description: '', issue_seq: 0, issue_count: 0, open_issue_count: 0, created_at: '' };
const todo = { id: 's1', project_id: 'p1', name: 'Todo', category: 'unstarted', color: '#888', position: 1 };
const busy = 'the database is busy with a large import; try again shortly';

const json = (status: number, body: unknown) =>
  new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });

async function fakeFetch(input: RequestInfo | URL, init?: RequestInit): Promise<Response> {
  const path = new URL(String(input), 'http://velo.test').pathname;
  const method = init?.method ?? 'GET';
  if (path === '/api/auth/logout') return json(503, { error: busy });
  if (path === '/api/auth/status') return json(200, { has_users: true, user: me });
  if (path === '/api/projects') return json(200, [project]);
  if (path === '/api/projects/DEV') return json(200, { project, states: [todo], labels: [], cycles: [] });
  if (path === '/api/notifications') return json(200, { notifications: [], unread_count: 0 });
  if (method === 'GET') return json(200, []);
  return json(404, { error: `fake API: no ${method} ${path}` });
}

class FakeEventSource {
  onmessage: ((e: MessageEvent) => void) | null = null;
  onerror: (() => void) | null = null;
  addEventListener() {}
  close() {}
}

beforeEach(() => {
  vi.stubGlobal('fetch', vi.fn(fakeFetch));
  vi.stubGlobal('EventSource', FakeEventSource);
});
afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

it('shows a refused sign-out and stays signed in', async () => {
  const alert = vi.spyOn(window, 'alert').mockImplementation(() => {});
  render(<App />);
  await userEvent.click(await screen.findByTitle('Sign out'));
  await waitFor(() => expect(alert).toHaveBeenCalledWith(busy));
  expect(screen.getByTitle('Sign out')).toBeTruthy();
});
