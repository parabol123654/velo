// @vitest-environment jsdom
// QA: JSON project import keeps comment dates. The web import sends the
// file's comment dates unchanged and shows the server's 400 naming a bad
// one; the drawer shows comments of an imported bundle (dates as the server
// returns them after a JSON import, edges of the range included) in order,
// with real dates and none marked "(edited)".
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { cleanup, render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { App } from './App';
import { api, type Comment, type Issue } from './api';

const json = (status: number, body: unknown) =>
  new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe('api.importProject and comment dates', () => {
  const bundleText = `{"project":{"key":"IMP","name":"Imp"},"issues":[{"identifier":"OLD-1","title":"a","comments":[
    {"body":"nano","created_at":"2024-03-02T10:00:00.123456789+07:00"},
    {"body":"year0","created_at":"0000-01-01T00:00:00Z"},
    {"body":"far","created_at":"9999-12-31T23:59:59.999999999Z"},
    {"body":"null","created_at":null},
    {"body":"missing"}]}]}`;

  it('posts the dates exactly as the file has them', async () => {
    const sent: string[] = [];
    vi.stubGlobal('fetch', vi.fn(async (_input: RequestInfo | URL, init?: RequestInit) => {
      sent.push(String(init?.body));
      return json(201, { id: 'p9', key: 'IMP', name: 'Imp' });
    }));
    await api.importProject(JSON.parse(bundleText));
    const body = JSON.parse(sent[0]);
    const dates = body.issues[0].comments.map((c: { created_at?: string | null }) => c.created_at);
    expect(dates).toEqual([
      '2024-03-02T10:00:00.123456789+07:00',
      '0000-01-01T00:00:00Z',
      '9999-12-31T23:59:59.999999999Z',
      null,
      undefined,
    ]);
  });

  it('rejects with the server message naming the comment', async () => {
    const msg = 'validation failed: comment 2 on OLD-1 has created_at outside the years 0 to 9999 in UTC';
    vi.stubGlobal('fetch', vi.fn(async () => json(400, { error: msg })));
    await expect(api.importProject(JSON.parse(bundleText))).rejects.toThrow('comment 2 on OLD-1');
  });
});

const me = { id: 'u1', email: 'me@velo.dev', name: 'Me', role: 'admin', created_at: '' };
const project = { id: 'p1', key: 'IMP', name: 'Imp', description: '', issue_seq: 1, issue_count: 1, open_issue_count: 1, created_at: '' };
const todo = { id: 's1', project_id: 'p1', name: 'Todo', category: 'unstarted', color: '#888', position: 1 };
const alpha = {
  id: 'i1', project_id: 'p1', project_key: 'IMP', number: 1, identifier: 'IMP-1', title: 'Alpha', description: '',
  state_id: 's1', state_name: 'Todo', state_category: 'unstarted', state_color: '#888', priority: 0,
  creator_id: 'u1', creator_name: 'Me', position: 1000, labels: [], sub_issue_count: 0, sub_issue_done_count: 0,
  comment_count: 4, blocked_by_count: 0, created_at: '2026-11-30T13:00:00Z', updated_at: '2026-11-30T13:00:00Z',
} as unknown as Issue;
const comment = (id: string, body: string, at: string): Comment => ({
  id, issue_id: 'i1', author_id: 'u1', author_name: 'Me', body, created_at: at, updated_at: at,
});
// As GET /api/issues/IMP-1?detail=1 returns them after a JSON import
// (strings taken from the Go HTTP QA test), in bundle order, not date order.
const imported = [
  comment('c1', 'imported nano', '2024-03-02T03:00:00.123456789Z'),
  comment('c2', 'imported year zero', '0000-01-01T00:00:00Z'),
  comment('c3', 'imported far future', '9999-12-31T23:59:59.999999999Z'),
  comment('c4', 'imported fraction', '2020-02-02T00:02:02.2Z'),
];

class FakeEventSource {
  onmessage: ((e: MessageEvent) => void) | null = null;
  onerror: (() => void) | null = null;
  addEventListener() {}
  close() {}
}

describe('drawer with an imported bundle', () => {
  beforeEach(() => {
    vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = new URL(String(input), 'http://velo.test');
      const method = init?.method ?? 'GET';
      const path = url.pathname;
      if (path === '/api/auth/status') return json(200, { has_users: true, user: me });
      if (path === '/api/projects') return json(200, [project]);
      if (path === '/api/users') return json(200, [me]);
      if (path === '/api/filters' && method === 'GET') return json(200, []);
      if (path === '/api/projects/IMP') return json(200, { project, states: [todo], labels: [], cycles: [] });
      if (path === '/api/search') return json(200, []);
      if (path === '/api/issues' && method === 'GET') return json(200, [alpha]);
      if (path === '/api/issues/IMP-1') return json(200, { issue: alpha, comments: imported, activities: [] });
      return json(404, { error: `fake API: no ${method} ${path}` });
    }));
    vi.stubGlobal('EventSource', FakeEventSource);
  });

  it('lists the comments in order, dated, none marked edited', async () => {
    render(<App />);
    await screen.findByText('Alpha');
    await userEvent.keyboard('j{Enter}');
    await screen.findByText('imported nano');
    const bodies = screen.getAllByText(/^imported /).map((el) => el.textContent);
    expect(bodies).toEqual(['imported nano', 'imported year zero', 'imported far future', 'imported fraction']);
    expect(screen.queryByText('(edited)')).toBeNull();
    expect(screen.queryByText(/Invalid Date/)).toBeNull();
    expect(screen.getByText('Comments (4)')).toBeTruthy();
  });
});
