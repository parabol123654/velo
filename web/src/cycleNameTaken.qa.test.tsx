// @vitest-environment jsdom
// QA for Known gap 21: the server now refuses a cycle name the project has
// (409). The Cycles view must say so, not fail silently.
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { cleanup, render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { App } from './App';
import type { Cycle, Project } from './api';

const me = { id: 'u1', email: 'me@velo.dev', name: 'Me', role: 'admin', created_at: '' };
const project = { id: 'p1', key: 'DEV', name: 'Dev', description: '', issue_seq: 0, issue_count: 0, open_issue_count: 0, created_at: '' } as Project;
const todo = { id: 's1', project_id: 'p1', name: 'Todo', category: 'unstarted', color: '#888', position: 1 };
const sprintA: Cycle = {
  id: 'c1', project_id: 'p1', name: 'Sprint A', description: '', start_date: '', end_date: '', status: 'active',
  issue_count: 0, completed_count: 0, created_at: '',
};
let posts = 0;

const json = (status: number, body: unknown) =>
  new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });

async function fakeFetch(input: RequestInfo | URL, init?: RequestInit): Promise<Response> {
  const url = new URL(String(input), 'http://velo.test');
  const method = init?.method ?? 'GET';
  const path = url.pathname;
  if (path === '/api/auth/status') return json(200, { has_users: true, user: me });
  if (path === '/api/projects') return json(200, [project]);
  if (path === '/api/users') return json(200, [me]);
  if (path === '/api/filters') return json(200, []);
  if (path === '/api/search') return json(200, []);
  if (path === '/api/projects/DEV') return json(200, { project, states: [todo], labels: [], cycles: [sprintA] });
  if (path === '/api/issues' && method === 'GET') return json(200, []);
  if (path === '/api/projects/DEV/cycles' && method === 'POST') {
    posts++;
    return json(409, { error: 'conflict: the project already has a cycle named "Sprint A"' });
  }
  return json(404, { error: `fake API: no ${method} ${path}` });
}

class FakeEventSource {
  onmessage: ((e: MessageEvent) => void) | null = null;
  onerror: (() => void) | null = null;
  addEventListener() {}
  close() {}
}

// Node's process, without @types/node (the web build has no Node types).
type Listener = (reason: unknown) => void;
const proc = (globalThis as unknown as { process: { on(e: string, f: Listener): void; off(e: string, f: Listener): void } }).process;
const unhandled: unknown[] = [];
const onUnhandled = (reason: unknown) => void unhandled.push(reason);

beforeEach(() => {
  posts = 0;
  unhandled.length = 0;
  proc.on('unhandledRejection', onUnhandled);
  vi.stubGlobal('fetch', vi.fn(fakeFetch));
  vi.stubGlobal('EventSource', FakeEventSource);
});
afterEach(() => {
  proc.off('unhandledRejection', onUnhandled);
  cleanup();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

it('shows the 409 when a cycle name is taken, and keeps the draft', async () => {
  render(<App />);
  await userEvent.click(await screen.findByRole('button', { name: /^Cycles$/ }));
  const name = (await screen.findByPlaceholderText('Sprint 1 — Core MVP')) as HTMLInputElement;
  await userEvent.type(name, 'sprint a');
  await userEvent.click(screen.getByRole('button', { name: /^Create cycle$/ }));
  await vi.waitFor(() => expect(posts).toBe(1));
  expect(await screen.findByText(/already has a cycle named "Sprint A"/, {}, { timeout: 2000 })).toBeTruthy();
  expect(name.value).toBe('sprint a');
  expect(unhandled).toEqual([]);
});
