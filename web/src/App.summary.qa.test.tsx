// @vitest-environment jsdom
// QA gap 9: the board lists issues with ?summary=1, so every description it
// holds is "". Nothing may send such a description back: edits in the drawer
// must work on the full issue (?detail=1), and only the fields changed go in
// a PATCH. The fake server answers a summary list with empty descriptions, as
// the real one does.
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { App } from './App';
import type { Issue } from './api';

const me = { id: 'u1', email: 'me@velo.dev', name: 'Me', role: 'admin', created_at: '' };
const project = { id: 'p1', key: 'DEV', name: 'Dev', description: '', issue_seq: 2, issue_count: 2, open_issue_count: 2, created_at: '' };
const ops = { id: 'p2', key: 'OPS', name: 'Ops', description: '', issue_seq: 0, issue_count: 0, open_issue_count: 0, created_at: '' };
const todo = { id: 's1', project_id: 'p1', name: 'Todo', category: 'unstarted', color: '#888', position: 1 };
const done = { id: 's2', project_id: 'p1', name: 'Done', category: 'completed', color: '#0a0', position: 2 };
const mk = (n: number, title: string, description: string): Issue =>
  ({
    id: `i${n}`, project_id: 'p1', project_key: 'DEV', number: n, identifier: `DEV-${n}`, title, description,
    state_id: 's1', state_name: 'Todo', state_category: 'unstarted', state_color: '#888', priority: 0,
    creator_id: 'u1', creator_name: 'Me', position: n * 1000, labels: [], sub_issue_count: 0, sub_issue_done_count: 0,
    comment_count: 0, blocked_by_count: 0, created_at: '', updated_at: '',
  }) as unknown as Issue;

let issues: Issue[];
let calls: { method: string; url: string; body?: Record<string, unknown> }[];

const json = (status: number, body: unknown) =>
  new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });

async function fakeFetch(input: RequestInfo | URL, init?: RequestInit): Promise<Response> {
  const url = new URL(String(input), 'http://velo.test');
  const method = init?.method ?? 'GET';
  const body = init?.body ? JSON.parse(String(init.body)) : undefined;
  calls.push({ method, url: url.pathname + url.search, body });
  const path = url.pathname;
  if (path === '/api/auth/status') return json(200, { has_users: true, user: me });
  if (path === '/api/projects') return json(200, [project, ops]);
  if (path === '/api/users') return json(200, [me]);
  if (path === '/api/filters' && method === 'GET') return json(200, []);
  if (path === '/api/projects/DEV') return json(200, { project, states: [todo, done], labels: [], cycles: [] });
  if (path === '/api/projects/OPS') return json(200, { project: ops, states: [], labels: [], cycles: [] });
  if (path === '/api/search') return json(200, []);
  if (path === '/api/issues' && method === 'GET') {
    if (url.searchParams.get('project') === 'OPS') return json(200, []);
    const q = url.searchParams.get('q');
    let list = issues;
    if (q === 'Bravo') list = issues.filter((i) => i.title === 'Bravo');
    else if (q) list = [];
    const summary = url.searchParams.get('summary') === '1';
    return json(200, summary ? list.map((i) => ({ ...i, description: '' })) : list);
  }
  const m = path.match(/^\/api\/issues\/(DEV-\d+)$/);
  if (m && method === 'PATCH') {
    const idx = issues.findIndex((i) => i.identifier === m[1]);
    issues[idx] = { ...issues[idx], ...(body as object) } as Issue;
    return json(200, issues[idx]);
  }
  if (m && method === 'GET') {
    const cur = issues.find((i) => i.identifier === m[1])!;
    if (url.searchParams.get('detail')) return json(200, { issue: cur, comments: [], activities: [] });
    return json(200, cur);
  }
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
  issues = [mk(1, 'Alpha', 'Alpha body'), mk(2, 'Bravo', 'Bravo **secret** body\n\n- [ ] keep me')];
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

const patches = () => calls.filter((c) => c.method === 'PATCH');
const listLoads = () => calls.filter((c) => c.method === 'GET' && c.url.startsWith('/api/issues?'));
const drawer = () => screen.getByText('Description').closest('div.flex-1') as HTMLElement;

async function openBravo() {
  render(<App />);
  await screen.findByText('Bravo');
  await userEvent.keyboard('jj{Enter}');
  await screen.findByText('secret'); // the full description, from ?detail=1
}

// The description editor (rows=7), not the comment box below it.
function descBox(): HTMLTextAreaElement {
  const box = document.querySelector('textarea[rows="7"]');
  if (!box) throw new Error('no description editor');
  return box as HTMLTextAreaElement;
}

function prioritySelect(): HTMLSelectElement {
  const sel = screen.getAllByRole('combobox').find((s) => within(s).queryByText('Urgent'));
  if (!sel) throw new Error('no priority select');
  return sel as HTMLSelectElement;
}

describe('board lists without descriptions (QA)', () => {
  it('every issue list the app asks for is a summary', async () => {
    render(<App />);
    await screen.findByText('Bravo');
    await userEvent.type(screen.getByLabelText('Filter issues'), 'Bravo{Enter}');
    await waitFor(() => expect(screen.queryByText('Alpha')).toBeNull());
    await userEvent.click(screen.getByRole('button', { name: /OPS/ }));
    await waitFor(() => expect(screen.queryByText('Bravo')).toBeNull());
    expect(listLoads().length).toBeGreaterThan(1);
    for (const c of listLoads()) expect(new URL(c.url, 'http://x').searchParams.get('summary'), c.url).toBe('1');
  });

  it('editing title, priority and state in the drawer PATCHes only that field', async () => {
    await openBravo();
    await userEvent.click(within(drawer()).getByText('Bravo'));
    const input = within(drawer()).getByDisplayValue('Bravo');
    await userEvent.clear(input);
    await userEvent.type(input, 'Bravo 2{Enter}');
    await waitFor(() => expect(patches().length).toBe(1));
    fireEvent.change(prioritySelect(), { target: { value: '3' } });
    await waitFor(() => expect(patches().length).toBe(2));
    const status = screen.getAllByRole('combobox').find((s) => within(s).queryByText('Done'))!;
    fireEvent.change(status, { target: { value: 's2' } });
    await waitFor(() => expect(patches().length).toBe(3));
    expect(patches().map((p) => p.body)).toEqual([{ title: 'Bravo 2' }, { priority: 3 }, { state_id: 's2' }]);
    expect(issues[1].description).toContain('secret');
  });

  it('dragging a card PATCHes state and position, never the empty list description', async () => {
    render(<App />);
    await screen.findByText('Bravo');
    const data: Record<string, string> = {};
    const dt = { setData: (k: string, v: string) => (data[k] = v), getData: (k: string) => data[k] ?? '' };
    fireEvent.dragStart(screen.getByText('Bravo').closest('[draggable]')!, { dataTransfer: dt });
    fireEvent.drop(screen.getByRole('region', { name: 'Done column' }), { dataTransfer: dt });
    await waitFor(() => expect(patches().length).toBe(1));
    expect(Object.keys(patches()[0].body!).sort()).toEqual(['position', 'state_id']);
    expect(issues[1].description).toContain('secret');
  });

  it('Edit Markdown starts from the full description, and saving sends it with the change', async () => {
    await openBravo();
    await userEvent.click(screen.getByText('Edit Markdown'));
    const box = descBox();
    expect(box.value).toBe('Bravo **secret** body\n\n- [ ] keep me');
    await userEvent.type(box, '\nmore');
    await userEvent.click(screen.getByText('Save description'));
    await waitFor(() => expect(patches().length).toBe(1));
    expect(patches()[0].body).toEqual({ description: 'Bravo **secret** body\n\n- [ ] keep me\nmore' });
  });

  it('after a live update and a reload, the drawer still shows and edits the full description', async () => {
    await openBravo();
    await waitFor(() => expect(es).not.toBeNull());
    // Someone else changed it; the event carries the full issue.
    issues[1] = { ...issues[1], title: 'Bravo live', description: 'Live **body**' } as Issue;
    act(() => es!.onmessage?.({ data: JSON.stringify({ type: 'issue.updated', payload: issues[1] }) } as MessageEvent));
    await waitFor(() => expect(screen.getAllByText('Bravo live').length).toBeGreaterThan(1));
    expect(await screen.findByText('body')).toBeTruthy();
    // Reload the workspace: close the drawer, go away and back, which lists DEV with summary=1 again.
    fireEvent.click(document.querySelector('div.fixed.inset-0.z-40')!); // the backdrop closes the drawer
    await waitFor(() => expect(screen.getAllByText('Bravo live').length).toBe(1));
    await userEvent.click(screen.getByRole('button', { name: /OPS/ }));
    await waitFor(() => expect(screen.queryByText('Bravo live')).toBeNull());
    await userEvent.click(screen.getByRole('button', { name: /DEV/ }));
    await userEvent.click(await screen.findByText('Bravo live'));
    await userEvent.click(await screen.findByText('Edit Markdown'));
    const box = descBox();
    expect(box.value).toBe('Live **body**');
    fireEvent.change(prioritySelect(), { target: { value: '1' } });
    await waitFor(() => expect(patches().length).toBe(1));
    expect(patches()[0].body).toEqual({ priority: 1 });
    expect(issues[1].description).toBe('Live **body**');
  });
});
