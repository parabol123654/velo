// @vitest-environment jsdom
// Gap 31: a live event re-renders only the cards it changes, not the board.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { act, cleanup, render, screen, waitFor } from '@testing-library/react';
import type { Issue } from './api';

// Every board card renders one DueBadge, so its renders count card renders.
const renders: Record<string, number> = {};
vi.mock('./components/DueBadge', () => ({
  DueBadge: ({ issue }: { issue: Issue }) => {
    renders[issue.id] = (renders[issue.id] ?? 0) + 1;
    return null;
  },
}));

const { App } = await import('./App');

const me = { id: 'u1', email: 'me@velo.dev', name: 'Me', role: 'admin', created_at: '' };
const project = { id: 'p1', key: 'DEV', name: 'Dev', description: '', issue_seq: 3, issue_count: 3, open_issue_count: 3, created_at: '' };
const todo = { id: 's1', project_id: 'p1', name: 'Todo', category: 'unstarted', color: '#888', position: 1 };
const mk = (n: number, title: string) =>
  ({
    id: `i${n}`, project_id: 'p1', project_key: 'DEV', number: n, identifier: `DEV-${n}`, title, description: '',
    state_id: 's1', state_name: 'Todo', state_category: 'unstarted', state_color: '#888', priority: 0,
    creator_id: 'u1', creator_name: 'Me', position: n * 1000, labels: [], sub_issue_count: 0, sub_issue_done_count: 0,
    comment_count: 0, blocked_by_count: 0, created_at: '', updated_at: '',
  }) as unknown as Issue;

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
  if (path === '/api/notifications') return json(200, { notifications: [], unread: 0 });
  if (path === '/api/issues' && method === 'GET') return json(200, [mk(1, 'Alpha'), mk(2, 'Bravo'), mk(3, 'Charlie')]);
  return json(404, { error: `fake API: no ${method} ${path}` });
}

let es: { onmessage: ((e: MessageEvent) => void) | null } | null;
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
  for (const k of Object.keys(renders)) delete renders[k];
  es = null;
  vi.stubGlobal('fetch', vi.fn(fakeFetch));
  vi.stubGlobal('EventSource', FakeEventSource);
});
afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

describe('board cards (gap 31)', () => {
  it('a live update re-renders only the card it changes', async () => {
    render(<App />);
    await screen.findByText('Charlie');
    await waitFor(() => expect(es).not.toBeNull());
    await new Promise((r) => setTimeout(r, 50));
    const before = { ...renders };

    act(() =>
      es!.onmessage?.(new MessageEvent('message', { data: JSON.stringify({ type: 'issue.updated', payload: mk(2, 'Bravo!') }) }))
    );
    await screen.findByText('Bravo!');

    expect(renders.i2).toBeGreaterThan(before.i2);
    expect(renders.i1).toBe(before.i1);
    expect(renders.i3).toBe(before.i3);
  });
});
