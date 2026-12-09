// @vitest-environment jsdom
// QA for memoized board cards (gap 31): what a card shows that does not come
// from its issue object. Overdue depends on today's date; before memo every
// app render (any live event, j/k, a filter) re-read the date on every card.
// Only Date is faked: no timers, no sleeps, no wall clock.
import { act } from 'react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { cleanup, render, screen, waitFor } from '@testing-library/react';
import { App } from './App';
import type { Issue } from './api';

const me = { id: 'u1', email: 'me@velo.dev', name: 'Me', role: 'admin', created_at: '' };
const project = { id: 'p1', key: 'DEV', name: 'Dev', description: '', issue_seq: 2, issue_count: 2, open_issue_count: 2, created_at: '' };
const todo = { id: 's1', project_id: 'p1', name: 'Todo', category: 'unstarted', color: '#888', position: 1 };
const mk = (n: number, title: string, extra: Partial<Issue> = {}) =>
  ({
    id: `i${n}`, project_id: 'p1', project_key: 'DEV', number: n, identifier: `DEV-${n}`, title, description: '',
    state_id: 's1', state_name: 'Todo', state_category: 'unstarted', state_color: '#888', priority: 0,
    creator_id: 'u1', creator_name: 'Me', position: n * 1000, labels: [], sub_issue_count: 0, sub_issue_done_count: 0,
    comment_count: 0, blocked_by_count: 0, created_at: '', updated_at: '', ...extra,
  }) as Issue;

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
  if (path === '/api/projects/DEV') return json(200, { project, states: [todo], labels: [], cycles: [] });
  if (path === '/api/search') return json(200, []);
  if (path === '/api/notifications') return json(200, { notifications: [], unread_count: 0 });
  if (path === '/api/issues' && method === 'GET') return json(200, [mk(1, 'Alpha', { due_date: '2026-03-10' }), mk(2, 'Bravo')]);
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
  es = null;
  vi.useFakeTimers({ toFake: ['Date'] });
  vi.setSystemTime(new Date(2026, 2, 10, 23, 0, 0)); // local 2026-03-10: due today, not overdue
  vi.stubGlobal('fetch', vi.fn(fakeFetch));
  vi.stubGlobal('EventSource', FakeEventSource);
});
afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

const alphaCard = () => screen.getByText('Alpha').closest('[draggable]') as HTMLElement;

describe('overdue on a board card (gap 31)', () => {
  it('a card that becomes overdue at midnight says so on the next board render', async () => {
    render(<App />);
    await screen.findByText('Bravo');
    await waitFor(() => expect(es).not.toBeNull());
    await act(async () => {});
    expect(alphaCard().textContent).not.toContain('Overdue');

    vi.setSystemTime(new Date(2026, 2, 11, 0, 30, 0)); // the next local day
    // Something unrelated happens on the board: a comment on Bravo.
    await act(async () => {
      es!.onmessage!({ data: JSON.stringify({ type: 'comment.created', payload: { issue_id: 'i2' } }) } as MessageEvent);
    });
    await waitFor(() => expect((screen.getByText('Bravo').closest('[draggable]') as HTMLElement).textContent).toMatch(/1$/));
    expect(alphaCard().textContent).toContain('Overdue');
  });
});
