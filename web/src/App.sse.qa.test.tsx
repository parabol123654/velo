// @vitest-environment jsdom
// QA: the server now ends a slow SSE stream instead of dropping its events
// (internal/server/sse.go). The browser's EventSource then fires `error` and
// reconnects; the app must reload the workspace once when the new stream says
// `connected`, so the board picks up whatever the closed stream did not carry.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { act, cleanup, render, screen, waitFor } from '@testing-library/react';
import { App } from './App';
import type { Issue } from './api';

const me = { id: 'u1', email: 'me@velo.dev', name: 'Me', role: 'admin', created_at: '' };
const project = { id: 'p1', key: 'DEV', name: 'Dev', description: '', issue_seq: 2, issue_count: 1, open_issue_count: 1, created_at: '' };
const todo = { id: 's1', project_id: 'p1', name: 'Todo', category: 'unstarted', color: '#888', position: 1 };
const mk = (n: number, title: string) =>
  ({
    id: `i${n}`, project_id: 'p1', project_key: 'DEV', number: n, identifier: `DEV-${n}`, title, description: '',
    state_id: 's1', state_name: 'Todo', state_category: 'unstarted', state_color: '#888', priority: 0,
    creator_id: 'u1', creator_name: 'Me', position: n * 1000, labels: [], sub_issue_count: 0, sub_issue_done_count: 0,
    comment_count: 0, blocked_by_count: 0, created_at: '', updated_at: '',
  }) as unknown as Issue;

let issues: Issue[];
let issueLoads = 0;

const json = (status: number, body: unknown) =>
  new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });

async function fakeFetch(input: RequestInfo | URL, init?: RequestInit): Promise<Response> {
  const url = new URL(String(input), 'http://velo.test');
  const method = init?.method ?? 'GET';
  const path = url.pathname;
  if (path === '/api/auth/status') return json(200, { has_users: true, user: me });
  if (path === '/api/projects') return json(200, [project]);
  if (path === '/api/users') return json(200, [me]);
  if (path === '/api/filters' && method === 'GET') return json(200, []);
  if (path === '/api/projects/DEV') return json(200, { project, states: [todo], labels: [], cycles: [] });
  if (path === '/api/search') return json(200, []);
  if (path === '/api/issues' && method === 'GET') {
    issueLoads++;
    return json(200, issues);
  }
  return json(404, { error: `fake API: no ${method} ${path}` });
}

// One EventSource per app; the test drives its lifecycle like a browser does
// when the server ends the response: `error`, then a new `connected`.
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
  issues = [mk(1, 'Alpha')];
  issueLoads = 0;
  es = null;
  vi.stubGlobal('fetch', vi.fn(fakeFetch));
  vi.stubGlobal('EventSource', FakeEventSource);
});
afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe('SSE stream closed by the server (QA)', () => {
  it('reloads the workspace once when the stream reconnects, showing what the closed stream missed', async () => {
    render(<App />);
    await screen.findByText('Alpha');
    await waitFor(() => expect(es).not.toBeNull());
    act(() => es!.fire('connected'));
    await new Promise((r) => setTimeout(r, 100));
    const before = issueLoads;

    // Changes the closed stream never delivered.
    issues = [mk(1, 'Alpha'), mk(2, 'Bravo')];
    act(() => es!.onerror?.());
    expect(issueLoads).toBe(before); // not on the error itself
    act(() => es!.fire('connected'));
    await screen.findByText('Bravo');
    await new Promise((r) => setTimeout(r, 200));
    expect(issueLoads).toBe(before + 1);

    // A second connected without a new error does not reload again.
    act(() => es!.fire('connected'));
    await new Promise((r) => setTimeout(r, 200));
    expect(issueLoads).toBe(before + 1);
  });

  it('several errors before the reconnect still reload only once', async () => {
    render(<App />);
    await screen.findByText('Alpha');
    act(() => es!.fire('connected'));
    await new Promise((r) => setTimeout(r, 100));
    const before = issueLoads;
    act(() => {
      es!.onerror?.();
      es!.onerror?.();
      es!.onerror?.();
    });
    act(() => es!.fire('connected'));
    await new Promise((r) => setTimeout(r, 200));
    expect(issueLoads).toBe(before + 1);
  });
});
