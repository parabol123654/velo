// @vitest-environment jsdom
// QA for #78 part 3: the Cycles view and the Create Project / Create Issue
// modals moved out of App.tsx. These tests pin the behavior the move must keep:
// drafts that survive closing and reopening, what a submit resets, autofocus,
// Ctrl+Enter, the global shortcuts around the modals, "Open Board →", and the
// exact API requests each create sends.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { App } from './App';
import type { Cycle, Issue, Project } from './api';

const me = { id: 'u1', email: 'me@velo.dev', name: 'Me', role: 'admin', created_at: '' };
const bob = { id: 'u2', email: 'bob@velo.dev', name: 'Bob', role: 'member', created_at: '' };
const mkProject = (id: string, key: string, name: string): Project =>
  ({ id, key, name, description: '', issue_seq: 0, issue_count: 0, open_issue_count: 0, created_at: '' }) as Project;
const todo = { id: 's1', project_id: 'p1', name: 'Todo', category: 'unstarted', color: '#888', position: 1 };
const mkCycle = (id: string, name: string, extra: Partial<Cycle> = {}): Cycle => ({
  id, project_id: 'p1', name, description: '', start_date: '', end_date: '', status: 'active',
  issue_count: 0, completed_count: 0, created_at: '', ...extra,
});
const mkIssue = (n: number, title: string, extra: Partial<Issue> = {}): Issue =>
  ({
    id: `i${n}`, project_id: 'p1', project_key: 'DEV', number: n, identifier: `DEV-${n}`, title, description: '',
    state_id: 's1', state_name: 'Todo', state_category: 'unstarted', state_color: '#888', priority: 0,
    creator_id: 'u1', creator_name: 'Me', position: n * 1000, labels: [], sub_issue_count: 0, sub_issue_done_count: 0,
    comment_count: 0, blocked_by_count: 0, created_at: '', updated_at: '', ...extra,
  }) as Issue;

let projects: Project[];
let cycles: Cycle[];
let issues: Issue[];
let calls: { method: string; url: string; body?: unknown }[];
let seq: number;

const json = (status: number, body: unknown) =>
  new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });

async function fakeFetch(input: RequestInfo | URL, init?: RequestInit): Promise<Response> {
  const url = new URL(String(input), 'http://velo.test');
  const method = init?.method ?? 'GET';
  const body = init?.body ? JSON.parse(String(init.body)) : undefined;
  calls.push({ method, url: url.pathname + url.search, body });
  const path = url.pathname;
  if (path === '/api/auth/status') return json(200, { has_users: true, user: me });
  if (path === '/api/projects' && method === 'GET') return json(200, projects);
  if (path === '/api/projects' && method === 'POST') {
    const p = mkProject(`p${projects.length + 1}`, body.key, body.name);
    projects = [...projects, p];
    return json(201, p);
  }
  if (path === '/api/users') return json(200, [me, bob]);
  if (path === '/api/filters' && method === 'GET') return json(200, []);
  if (path === '/api/search') return json(200, []);
  const pm = path.match(/^\/api\/projects\/([A-Z]+)$/);
  if (pm && method === 'GET') {
    const p = projects.find((x) => x.key === pm[1]);
    if (!p) return json(404, { error: 'not found' });
    return json(200, { project: p, states: p.key === 'DEV' ? [todo] : [], labels: [], cycles: p.key === 'DEV' ? cycles : [] });
  }
  if (path === '/api/projects/DEV/cycles' && method === 'POST') {
    const c = mkCycle(`c${cycles.length + 1}`, body.name, body);
    cycles = [...cycles, c];
    return json(201, c);
  }
  const dm = path.match(/^\/api\/cycles\/(\w+)$/);
  if (dm && method === 'DELETE') {
    cycles = cycles.filter((c) => c.id !== dm[1]);
    return json(200, { ok: true });
  }
  if (path === '/api/issues' && method === 'GET') {
    if (url.searchParams.get('project') !== 'DEV') return json(200, []);
    return json(200, issues);
  }
  if (path === '/api/issues' && method === 'POST') {
    const n = ++seq;
    const created = mkIssue(n, body.title, {
      description: body.description ?? '',
      priority: body.priority ?? 0,
      assignee_id: body.assignee_id,
      cycle_id: body.cycle_id,
    });
    return json(201, created);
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
  projects = [mkProject('p1', 'DEV', 'Dev')];
  cycles = [
    mkCycle('c1', 'Sprint A', { start_date: '2026-01-01', end_date: '2026-01-14', issue_count: 4, completed_count: 1 }),
    mkCycle('c2', 'Sprint B'),
  ];
  issues = [mkIssue(1, 'Alpha', { cycle_id: 'c1' }), mkIssue(2, 'Bravo', { cycle_id: 'c2' }), mkIssue(3, 'Charlie')];
  calls = [];
  seq = 3;
  vi.stubGlobal('fetch', vi.fn(fakeFetch));
  vi.stubGlobal('EventSource', FakeEventSource);
});
afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

async function renderBoard() {
  render(<App />);
  await screen.findByText('Charlie');
}

const posts = (url: string) => calls.filter((c) => c.method === 'POST' && c.url === url);
const titleInput = () => screen.queryByPlaceholderText('Issue title...') as HTMLInputElement | null;
const issueForm = () => titleInput()!.closest('form') as HTMLFormElement;
const issueSelects = () => Array.from(issueForm().querySelectorAll('select')) as HTMLSelectElement[];
const issueTextarea = () => issueForm().querySelector('textarea') as HTMLTextAreaElement;
const backdropOf = (el: HTMLElement) => el.closest('form')!.parentElement as HTMLElement;

async function openIssueModal() {
  await userEvent.click(screen.getByRole('button', { name: /^New issue$/ }));
  return await screen.findByPlaceholderText('Issue title...');
}

async function openProjectModal() {
  await userEvent.click(screen.getByTitle('Create project'));
  return await screen.findByPlaceholderText('DEV');
}

describe('Create Issue modal (QA #78)', () => {
  it('focuses the title on open', async () => {
    await renderBoard();
    const title = await openIssueModal();
    expect(document.activeElement).toBe(title);
  });

  it('keeps every draft after Cancel and after a backdrop click', async () => {
    await renderBoard();
    await openIssueModal();
    await userEvent.type(titleInput()!, 'Draft title');
    await userEvent.type(issueTextarea(), 'Draft body');
    const [prio, assignee, cycle] = issueSelects();
    await userEvent.selectOptions(prio, '3');
    await userEvent.selectOptions(assignee, 'u2');
    await userEvent.selectOptions(cycle, 'c2');

    await userEvent.click(screen.getByRole('button', { name: 'Cancel' }));
    expect(titleInput()).toBeNull();
    await openIssueModal();
    expect(titleInput()!.value).toBe('Draft title');
    expect(issueTextarea().value).toBe('Draft body');
    expect(issueSelects().map((s) => s.value)).toEqual(['3', 'u2', 'c2']);

    // The backdrop closes it too; a click inside the form does not.
    await userEvent.click(issueForm());
    expect(titleInput()).not.toBeNull();
    await userEvent.click(backdropOf(titleInput()!));
    expect(titleInput()).toBeNull();
    await openIssueModal();
    expect(titleInput()!.value).toBe('Draft title');
    expect(issueTextarea().value).toBe('Draft body');
    expect(issueSelects().map((s) => s.value)).toEqual(['3', 'u2', 'c2']);
    expect(posts('/api/issues')).toHaveLength(0);
  });

  it('submit sends the same request, closes, resets title/description/priority and keeps assignee and cycle', async () => {
    await renderBoard();
    await openIssueModal();
    await userEvent.type(titleInput()!, '  New thing  ');
    await userEvent.type(issueTextarea(), 'Some **md**');
    const [prio, assignee, cycle] = issueSelects();
    await userEvent.selectOptions(prio, '4');
    await userEvent.selectOptions(assignee, 'u2');
    await userEvent.selectOptions(cycle, 'c1');
    await userEvent.click(screen.getByRole('button', { name: 'Create issue' }));

    await waitFor(() => expect(posts('/api/issues')).toHaveLength(1));
    expect(posts('/api/issues')[0].body).toEqual({
      project_ref: 'DEV',
      title: 'New thing',
      description: 'Some **md**',
      priority: 4,
      assignee_id: 'u2',
      cycle_id: 'c1',
    });
    await waitFor(() => expect(titleInput()).toBeNull());
    expect(await screen.findByText('New thing')).toBeTruthy(); // shown at once

    await openIssueModal();
    expect(titleInput()!.value).toBe('');
    expect(issueTextarea().value).toBe('');
    expect(issueSelects().map((s) => s.value)).toEqual(['0', 'u2', 'c1']);
  });

  it('an empty title does not post (whitespace only via Ctrl+Enter)', async () => {
    await renderBoard();
    await openIssueModal();
    await userEvent.type(titleInput()!, '   ');
    await userEvent.type(issueTextarea(), 'body');
    await userEvent.keyboard('{Control>}{Enter}{/Control}');
    // handleCreateIssue returns before any request when the title is blank.
    expect(posts('/api/issues')).toHaveLength(0);
    expect(titleInput()).not.toBeNull();
  });

  it('Ctrl+Enter in the description submits the issue', async () => {
    await renderBoard();
    await openIssueModal();
    await userEvent.type(titleInput()!, 'Via shortcut');
    await userEvent.type(issueTextarea(), 'desc');
    await userEvent.keyboard('{Control>}{Enter}{/Control}');
    await waitFor(() => expect(posts('/api/issues')).toHaveLength(1));
    expect(posts('/api/issues')[0].body).toEqual({
      project_ref: 'DEV',
      title: 'Via shortcut',
      description: 'desc',
      priority: 0,
    });
    await waitFor(() => expect(titleInput()).toBeNull());
  });

  it('uses the board cycle filter as the cycle when none is picked', async () => {
    await renderBoard();
    await userEvent.selectOptions(screen.getByDisplayValue('All cycles'), 'c2');
    await openIssueModal();
    await userEvent.type(titleInput()!, 'In B');
    await userEvent.click(screen.getByRole('button', { name: 'Create issue' }));
    await waitFor(() => expect(posts('/api/issues')).toHaveLength(1));
    expect(posts('/api/issues')[0].body).toMatchObject({ title: 'In B', cycle_id: 'c2' });
  });
});

describe('Create Project modal (QA #78)', () => {
  it('focuses the key on open and upper-cases it', async () => {
    await renderBoard();
    const key = await openProjectModal();
    expect(document.activeElement).toBe(key);
    await userEvent.type(key, 'ops');
    expect((key as HTMLInputElement).value).toBe('OPS');
  });

  it('keeps the drafts after Cancel and after a backdrop click', async () => {
    await renderBoard();
    await openProjectModal();
    await userEvent.type(screen.getByPlaceholderText('DEV'), 'ops');
    await userEvent.type(screen.getByPlaceholderText('Core Engineering'), 'Operations');
    await userEvent.type(screen.getByPlaceholderText('Issues, bugs & sprints'), 'Run things');

    await userEvent.click(screen.getByRole('button', { name: 'Cancel' }));
    expect(screen.queryByPlaceholderText('DEV')).toBeNull();
    await openProjectModal();
    expect((screen.getByPlaceholderText('DEV') as HTMLInputElement).value).toBe('OPS');
    expect((screen.getByPlaceholderText('Core Engineering') as HTMLInputElement).value).toBe('Operations');
    expect((screen.getByPlaceholderText('Issues, bugs & sprints') as HTMLInputElement).value).toBe('Run things');

    await userEvent.click(screen.getByText('New project', { selector: 'h3' }));
    expect(screen.queryByPlaceholderText('DEV')).not.toBeNull();
    await userEvent.click(backdropOf(screen.getByPlaceholderText('DEV')));
    expect(screen.queryByPlaceholderText('DEV')).toBeNull();
    await openProjectModal();
    expect((screen.getByPlaceholderText('DEV') as HTMLInputElement).value).toBe('OPS');
    expect(posts('/api/projects')).toHaveLength(0);
  });

  it('submit posts the project, resets the drafts and switches to it', async () => {
    await renderBoard();
    await openProjectModal();
    await userEvent.type(screen.getByPlaceholderText('DEV'), 'ops');
    await userEvent.type(screen.getByPlaceholderText('Core Engineering'), 'Operations');
    await userEvent.type(screen.getByPlaceholderText('Issues, bugs & sprints'), 'Run things');
    await userEvent.click(screen.getByRole('button', { name: 'Create project' }));

    await waitFor(() => expect(posts('/api/projects')).toHaveLength(1));
    expect(posts('/api/projects')[0].body).toEqual({ key: 'OPS', name: 'Operations', description: 'Run things' });
    await waitFor(() => expect(screen.queryByPlaceholderText('DEV')).toBeNull());
    await waitFor(() => expect(calls.some((c) => c.method === 'GET' && c.url === '/api/projects/OPS')).toBe(true));
    await waitFor(() => expect(screen.queryByText('Charlie')).toBeNull());

    await openProjectModal();
    expect((screen.getByPlaceholderText('DEV') as HTMLInputElement).value).toBe('');
    expect((screen.getByPlaceholderText('Core Engineering') as HTMLInputElement).value).toBe('');
    expect((screen.getByPlaceholderText('Issues, bugs & sprints') as HTMLInputElement).value).toBe('');
  });
});

async function openCycles() {
  await userEvent.click(screen.getByRole('button', { name: /^Cycles$/ }));
  return (await screen.findByPlaceholderText('Sprint 1 — Core MVP')) as HTMLInputElement;
}
const dateInputs = () => Array.from(document.querySelectorAll('input[type="date"]')) as HTMLInputElement[];

describe('Cycles view (QA #78)', () => {
  it('lists cycles with dates and progress', async () => {
    await renderBoard();
    await openCycles();
    expect(screen.getByText('Sprint A')).toBeTruthy();
    const a = within(screen.getByRole('region', { name: 'Sprint A' }));
    expect(a.getByText('2026-01-01 → 2026-01-14')).toBeTruthy();
    expect(a.getByText('1 of 4 done')).toBeTruthy();
    expect(a.getByText('25%')).toBeTruthy();
    const b = within(screen.getByRole('region', { name: 'Sprint B' }));
    expect(b.getByText('— → —')).toBeTruthy();
    expect(b.getByText('0 of 0 done')).toBeTruthy();
    expect(b.getByText('0%')).toBeTruthy();
  });

  it('keeps the cycle drafts when switching views and back', async () => {
    await renderBoard();
    const name = await openCycles();
    await userEvent.type(name, 'Sprint C');
    fireEvent.change(dateInputs()[0], { target: { value: '2026-02-01' } });
    fireEvent.change(dateInputs()[1], { target: { value: '2026-02-14' } });

    await userEvent.click(screen.getByRole('button', { name: /^Board$/ }));
    await screen.findByText('Charlie');
    expect(screen.queryByPlaceholderText('Sprint 1 — Core MVP')).toBeNull();
    const again = await openCycles();
    expect(again.value).toBe('Sprint C');
    expect(dateInputs().map((d) => d.value)).toEqual(['2026-02-01', '2026-02-14']);
  });

  it('creating a cycle sends the same request, resets the drafts and reloads', async () => {
    await renderBoard();
    const name = await openCycles();
    await userEvent.type(name, '  Sprint C  ');
    fireEvent.change(dateInputs()[0], { target: { value: '2026-02-01' } });
    fireEvent.change(dateInputs()[1], { target: { value: '2026-02-14' } });
    const bundleLoads = calls.filter((c) => c.url === '/api/projects/DEV').length;
    await userEvent.click(screen.getByRole('button', { name: 'Create cycle' }));

    await waitFor(() => expect(posts('/api/projects/DEV/cycles')).toHaveLength(1));
    expect(posts('/api/projects/DEV/cycles')[0].body).toEqual({
      name: 'Sprint C',
      description: '',
      start_date: '2026-02-01',
      end_date: '2026-02-14',
      status: 'active',
    });
    expect(await screen.findByText('Sprint C')).toBeTruthy();
    expect(calls.filter((c) => c.url === '/api/projects/DEV').length).toBeGreaterThan(bundleLoads);
    expect((screen.getByPlaceholderText('Sprint 1 — Core MVP') as HTMLInputElement).value).toBe('');
    expect(dateInputs().map((d) => d.value)).toEqual(['', '']);
  });

  it('"Open board" sets the cycle filter and switches to the board', async () => {
    await renderBoard();
    await openCycles();
    const buttons = screen.getAllByRole('button', { name: 'Open board' });
    await userEvent.click(buttons[1]); // Sprint B
    expect(await screen.findByText('Bravo')).toBeTruthy();
    expect(screen.queryByPlaceholderText('Sprint 1 — Core MVP')).toBeNull();
    expect(screen.queryByText('Alpha')).toBeNull();
    expect(screen.queryByText('Charlie')).toBeNull();
    expect((screen.getByDisplayValue('Cycle: Sprint B') as HTMLSelectElement).value).toBe('c2');
    expect(screen.getByRole('region', { name: 'Todo column' })).toBeTruthy();
  });

  it('deleting the filtered cycle clears the filter; cancelling the confirm sends nothing', async () => {
    await renderBoard();
    await userEvent.selectOptions(screen.getByDisplayValue('All cycles'), 'c1');
    await openCycles();
    const confirmSpy = vi.spyOn(window, 'confirm').mockReturnValueOnce(false).mockReturnValueOnce(true);
    const del = () => screen.getAllByTitle('Delete cycle (its issues stay)')[0];
    await userEvent.click(del());
    expect(confirmSpy).toHaveBeenCalledWith('Delete cycle Sprint A? Its issues stay, without a cycle.');
    expect(calls.filter((c) => c.method === 'DELETE')).toHaveLength(0);
    await userEvent.click(del());
    await waitFor(() => expect(calls.filter((c) => c.method === 'DELETE').map((c) => c.url)).toEqual(['/api/cycles/c1']));
    expect((screen.getByDisplayValue('All cycles') as HTMLSelectElement).value).toBe('');
  });
});

describe('shortcuts around the modals (QA #78)', () => {
  it('C opens the issue modal with its title focused; C typed there is text, not a shortcut', async () => {
    await renderBoard();
    await userEvent.keyboard('c');
    const title = await screen.findByPlaceholderText('Issue title...');
    expect(document.activeElement).toBe(title);
    await userEvent.keyboard('c');
    expect((title as HTMLInputElement).value).toBe('c');
  });

  it('with a modal open and focus outside inputs, C and / do nothing', async () => {
    await renderBoard();
    await openProjectModal();
    (document.activeElement as HTMLElement).blur();
    await userEvent.keyboard('c/');
    expect(titleInput()).toBeNull();
    expect(screen.queryByPlaceholderText(/Search issues/)).toBeNull();

    await userEvent.click(screen.getByRole('button', { name: 'Cancel' }));
    await openIssueModal();
    (document.activeElement as HTMLElement).blur();
    await userEvent.keyboard('/');
    expect(screen.queryByPlaceholderText(/Search issues/)).toBeNull();
  });

  it('Ctrl+K still opens the palette while the issue modal is open', async () => {
    await renderBoard();
    await openIssueModal();
    await userEvent.keyboard('{Control>}k{/Control}');
    expect(await screen.findByPlaceholderText(/Search issues/)).toBeTruthy();
  });

  it('after Cancel the shortcuts work again', async () => {
    await renderBoard();
    await openIssueModal();
    await userEvent.click(screen.getByRole('button', { name: 'Cancel' }));
    expect(titleInput()).toBeNull();
    await userEvent.keyboard('/');
    expect(await screen.findByPlaceholderText(/Search issues/)).toBeTruthy();
    await userEvent.keyboard('{Escape}');
    await waitFor(() => expect(screen.queryByPlaceholderText(/Search issues/)).toBeNull());
    (document.activeElement as HTMLElement)?.blur?.();
    await userEvent.keyboard('c');
    expect(await screen.findByPlaceholderText('Issue title...')).toBeTruthy();
  });
});
