// @vitest-environment jsdom
// QA: the drawer's "(edited)" mark on imported comments. The server gives an
// imported comment identical created_at and updated_at strings; a real edit
// gives a later updated_at. Whole app against a small fake API.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { cleanup, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { App } from './App';
import type { Comment, Issue } from './api';

const me = { id: 'u1', email: 'me@velo.dev', name: 'Me', role: 'admin', created_at: '' };
const project = { id: 'p1', key: 'DEV', name: 'Dev', description: '', issue_seq: 1, issue_count: 1, open_issue_count: 1, created_at: '' };
const todo = { id: 's1', project_id: 'p1', name: 'Todo', category: 'unstarted', color: '#888', position: 1 };
const alpha = {
  id: 'i1', project_id: 'p1', project_key: 'DEV', number: 1, identifier: 'DEV-1', title: 'Alpha', description: '',
  state_id: 's1', state_name: 'Todo', state_category: 'unstarted', state_color: '#888', priority: 0,
  creator_id: 'u1', creator_name: 'Me', position: 1000, labels: [], sub_issue_count: 0, sub_issue_done_count: 0,
  comment_count: 3, blocked_by_count: 0, created_at: '', updated_at: '',
} as unknown as Issue;

const comment = (id: string, body: string, created_at: string, updated_at: string): Comment => ({
  id, issue_id: 'i1', author_id: 'u1', author_name: 'Me', body, created_at, updated_at,
});

let comments: Comment[];
let patched: { id: string; body: unknown }[];
const EDIT_TIME = '2026-11-30T14:00:00Z';

const json = (status: number, body: unknown) =>
  new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });

async function fakeFetch(input: RequestInfo | URL, init?: RequestInit): Promise<Response> {
  const url = new URL(String(input), 'http://velo.test');
  const method = init?.method ?? 'GET';
  const path = url.pathname;
  const body = init?.body ? JSON.parse(String(init.body)) : undefined;
  if (path === '/api/auth/status') return json(200, { has_users: true, user: me });
  if (path === '/api/projects') return json(200, [project]);
  if (path === '/api/users') return json(200, [me]);
  if (path === '/api/filters' && method === 'GET') return json(200, []);
  if (path === '/api/projects/DEV') return json(200, { project, states: [todo], labels: [], cycles: [] });
  if (path === '/api/search') return json(200, []);
  if (path === '/api/issues' && method === 'GET') return json(200, [alpha]);
  if (path === '/api/issues/DEV-1') return json(200, { issue: alpha, comments, activities: [] });
  const m = path.match(/^\/api\/comments\/(\w+)$/);
  if (m && method === 'PATCH') {
    patched.push({ id: m[1], body });
    const cur = comments.find((c) => c.id === m[1])!;
    // As UpdateComment: a new body and updated_at = now, created_at kept.
    return json(200, { ...cur, body: (body as { body: string }).body, updated_at: EDIT_TIME });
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
  comments = [
    // Imported with a date, as the server now returns it.
    comment('c1', '**@bob** · 2024-03-02\n\nimported dated', '2024-03-02T03:00:00.123456789Z', '2024-03-02T03:00:00.123456789Z'),
    // Imported without a date: the import time in both.
    comment('c2', 'imported undated', '2026-11-30T13:00:00Z', '2026-11-30T13:00:00Z'),
    // Imported, later edited.
    comment('c3', 'imported then edited', '2020-01-01T00:00:00Z', '2026-11-30T13:30:00Z'),
  ];
  patched = [];
  vi.stubGlobal('fetch', vi.fn(fakeFetch));
  vi.stubGlobal('EventSource', FakeEventSource);
});
afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

// The comment card that shows this text.
const card = (text: string) => screen.getByText(text).closest('div.rounded-xl') as HTMLElement;

async function openDrawer() {
  render(<App />);
  await screen.findByText('Alpha');
  await userEvent.keyboard('j{Enter}');
  await screen.findByText('imported dated');
}

describe('imported comments in the drawer', () => {
  it('shows "(edited)" only on the comment that was edited', async () => {
    await openDrawer();
    expect(within(card('imported dated')).queryByText('(edited)')).toBeNull();
    expect(within(card('imported undated')).queryByText('(edited)')).toBeNull();
    expect(within(card('imported then edited')).getByText('(edited)')).toBeTruthy();
    expect(screen.getAllByText('(edited)')).toHaveLength(1);
  });

  it('editing an imported comment in the drawer marks it edited', async () => {
    await openDrawer();
    await userEvent.click(within(card('imported dated')).getByTitle('Edit comment'));
    const box = within(card('Cancel')).getByRole('textbox');
    await userEvent.clear(box);
    await userEvent.type(box, 'rewritten');
    await userEvent.click(within(card('Cancel')).getByText('Save'));
    await waitFor(() => expect(patched).toEqual([{ id: 'c1', body: { body: 'rewritten' } }]));
    await screen.findByText('rewritten');
    expect(within(card('rewritten')).getByText('(edited)')).toBeTruthy();
    expect(within(card('imported undated')).queryByText('(edited)')).toBeNull();
    expect(screen.getAllByText('(edited)')).toHaveLength(2);
  });
});
