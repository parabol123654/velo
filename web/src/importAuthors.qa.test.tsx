// @vitest-environment jsdom
// QA: comments of a JSON import as the server returns them (posted by the
// importing user, a first line naming the original author, the edited one
// with a later updated_at). The drawer shows the author line in bold, the
// text below it, "(edited)" only on the edited one, and an author name with
// HTML or a link as plain text. Whole app against a small fake API.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { cleanup, render, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { App } from './App';
import type { Comment, Issue } from './api';

const me = { id: 'u1', email: 'me@velo.dev', name: 'Me', role: 'admin', created_at: '' };
const project = { id: 'p1', key: 'CPY', name: 'Copy', description: '', issue_seq: 1, issue_count: 1, open_issue_count: 1, created_at: '' };
const todo = { id: 's1', project_id: 'p1', name: 'Todo', category: 'unstarted', color: '#888', position: 1 };
const alpha = {
  id: 'i1', project_id: 'p1', project_key: 'CPY', number: 1, identifier: 'CPY-1', title: 'Alpha', description: '',
  state_id: 's1', state_name: 'Todo', state_category: 'unstarted', state_color: '#888', priority: 0,
  creator_id: 'u1', creator_name: 'Me', position: 1000, labels: [], sub_issue_count: 0, sub_issue_done_count: 0,
  comment_count: 4, blocked_by_count: 0, created_at: '2019-05-06T05:08:09Z', updated_at: '2026-11-30T13:00:00Z',
} as unknown as Issue;
const comment = (id: string, body: string, created_at: string, updated_at = created_at): Comment => ({
  id, issue_id: 'i1', author_id: 'u1', author_name: 'Me', body, created_at, updated_at,
});
const comments = [
  comment('c1', '**Linh (Trần) 🌸** · 2024-03-02\n\nedited by Linh', '2024-03-02T10:00:00Z', '2024-03-02T11:00:00.000000001Z'),
  comment('c2', '**<img src=x onerror=alert(1)>** · 2024-03-02\n\nfrom html name', '2024-03-02T10:00:00Z'),
  comment('c3', '**(x)(https://evil.example)** · 2024-03-02\n\nfrom link name', '2024-03-02T10:00:00Z'),
  comment('c4', 'my own comment', '2024-03-02T10:00:00Z'),
];

const json = (status: number, body: unknown) =>
  new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });

class FakeEventSource {
  onmessage: ((e: MessageEvent) => void) | null = null;
  onerror: (() => void) | null = null;
  addEventListener() {}
  close() {}
}

beforeEach(() => {
  vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = new URL(String(input), 'http://velo.test');
    const method = init?.method ?? 'GET';
    const path = url.pathname;
    if (path === '/api/auth/status') return json(200, { has_users: true, user: me });
    if (path === '/api/projects') return json(200, [project]);
    if (path === '/api/users') return json(200, [me]);
    if (path === '/api/filters' && method === 'GET') return json(200, []);
    if (path === '/api/projects/CPY') return json(200, { project, states: [todo], labels: [], cycles: [] });
    if (path === '/api/search') return json(200, []);
    if (path === '/api/issues' && method === 'GET') return json(200, [alpha]);
    if (path === '/api/issues/CPY-1') return json(200, { issue: alpha, comments, activities: [] });
    return json(404, { error: `fake API: no ${method} ${path}` });
  }));
  vi.stubGlobal('EventSource', FakeEventSource);
});
afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

const card = (text: string) => screen.getByText(text).closest('div.rounded-xl') as HTMLElement;

describe('JSON-imported comments with author lines in the drawer', () => {
  it('shows the author in bold, the text, and "(edited)" only on the edited one', async () => {
    render(<App />);
    await screen.findByText('Alpha');
    await userEvent.keyboard('j{Enter}');
    await screen.findByText('edited by Linh');

    const linh = card('edited by Linh');
    const bold = within(linh).getByText('Linh (Trần) 🌸');
    expect(bold.tagName).toBe('STRONG');
    expect(linh.textContent).toContain('· 2024-03-02');
    expect(linh.textContent).not.toContain('**');
    expect(within(linh).getByText('(edited)')).toBeTruthy();
    expect(screen.getAllByText('(edited)')).toHaveLength(1);

    const html = card('from html name');
    expect(within(html).getByText('<img src=x onerror=alert(1)>').tagName).toBe('STRONG');
    expect(html.querySelector('img')).toBeNull();

    const link = card('from link name');
    expect(link.querySelector('a')).toBeNull();
    expect(within(link).getByText('(x)(https://evil.example)').tagName).toBe('STRONG');

    expect(card('my own comment').querySelector('strong')).toBeNull();
    expect(screen.getByText('Comments (4)')).toBeTruthy();
    expect(screen.queryByText(/Invalid Date/)).toBeNull();
  });
});
