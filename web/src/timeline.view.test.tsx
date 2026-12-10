// @vitest-environment jsdom
// The Timeline view (SPEC Next): dated issues as bars over days or weeks,
// sub-issues under their parent, cycles as bands, the board's filter, and
// date changes by dragging a bar's ends or by keyboard, through the API.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { App } from './App';
import type { Issue } from './api';
import { DAY_WIDTH } from './timeline';

const me = { id: 'u1', email: 'me@velo.dev', name: 'Me', role: 'admin', created_at: '' };
const project = { id: 'p1', key: 'DEV', name: 'Dev', description: '', issue_seq: 4, issue_count: 4, open_issue_count: 4, created_at: '' };
const todo = { id: 's1', project_id: 'p1', name: 'Todo', category: 'unstarted', color: '#888', position: 1 };
const cycle = {
  id: 'c1', project_id: 'p1', name: 'Sprint 1', description: '', start_date: '2026-05-08', end_date: '2026-05-21',
  status: 'active', issue_count: 0, completed_count: 0, created_at: '',
};

const issue = (n: number, extra: Partial<Issue> = {}): Issue => ({
  id: `i${n}`, project_id: 'p1', project_key: 'DEV', number: n, identifier: `DEV-${n}`, title: `Task ${n}`, description: '',
  state_id: 's1', state_name: 'Todo', state_category: 'unstarted', state_color: '#888', priority: 0,
  creator_id: 'u1', creator_name: 'Me', position: n * 1000, labels: [], sub_issue_count: 0, sub_issue_done_count: 0,
  comment_count: 0, blocked_by_count: 0, created_at: '', updated_at: '', ...extra,
} as Issue);

let issues: Issue[];
let patches: { ref: string; body: Record<string, unknown> }[];
let refuse = '';
// held: PATCH replies wait here until a test sends them, in any order.
let held: (() => void)[] | null = null;

const json = (status: number, body: unknown) =>
  new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });

async function fakeFetch(input: RequestInfo | URL, init?: RequestInit): Promise<Response> {
  const url = new URL(String(input), 'http://velo.test');
  const method = init?.method ?? 'GET';
  const path = url.pathname;
  if (path === '/api/auth/status') return json(200, { has_users: true, user: me });
  if (path === '/api/projects') return json(200, [project]);
  if (path === '/api/users') return json(200, [me]);
  if (path === '/api/projects/DEV') return json(200, { project, states: [todo], labels: [], cycles: [cycle] });
  if (path === '/api/notifications') return json(200, { notifications: [], unread_count: 0 });
  if (path === '/api/issues' && method === 'GET') return json(200, issues);
  const m = path.match(/^\/api\/issues\/(DEV-\d+)$/);
  if (m && method === 'PATCH') {
    const body = JSON.parse(String(init?.body));
    patches.push({ ref: m[1], body });
    if (refuse) return json(400, { error: refuse });
    const cur = issues.find((i) => i.identifier === m[1])!;
    Object.assign(cur, body);
    const reply = json(200, { ...cur });
    if (held) return new Promise((done) => held!.push(() => done(reply)));
    return reply;
  }
  if (m) {
    const cur = issues.find((i) => i.identifier === m[1])!;
    return json(200, { issue: cur, comments: [], activities: [] });
  }
  if (method === 'GET') return json(200, []);
  return json(404, { error: `fake API: no ${method} ${path}` });
}

class FakeEventSource {
  onmessage: ((e: MessageEvent) => void) | null = null;
  onerror: (() => void) | null = null;
  addEventListener() {}
  close() {}
}

// jsdom has no PointerEvent; a MouseEvent with a pointerId stands in for it.
class FakePointerEvent extends MouseEvent {
  pointerId: number;
  constructor(type: string, init: PointerEventInit = {}) {
    super(type, init);
    this.pointerId = init.pointerId ?? 0;
  }
}

beforeEach(() => {
  // Only Date: the test dates stay near "today" whenever the tests run.
  vi.useFakeTimers({ toFake: ['Date'] });
  vi.setSystemTime(new Date('2026-05-15T12:00:00'));
  vi.stubGlobal('PointerEvent', FakePointerEvent);
  issues = [
    issue(1, { start_date: '2026-05-10', due_date: '2026-05-12', assignee_id: 'u1', assignee_name: 'Me' }),
    issue(2, { parent_id: 'i1', due_date: '2026-05-11' }),
    issue(3, { start_date: '2026-05-15', due_date: '2026-05-18' }),
    issue(4),
  ];
  patches = [];
  refuse = '';
  held = null;
  vi.stubGlobal('fetch', vi.fn(fakeFetch));
  vi.stubGlobal('EventSource', FakeEventSource);
});
afterEach(() => {
  vi.useRealTimers();
  cleanup();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

async function openTimeline() {
  render(<App />);
  await userEvent.click(await screen.findByRole('button', { name: 'Timeline' }));
  return screen.findByRole('region', { name: 'Timeline' });
}
// A bar's name is the issue and its dates; the row's title button has no dates.
const bar = (ref: string) => screen.getByRole('button', { name: new RegExp(`^${ref} .*, `) });

describe('Timeline view', () => {
  it('shows dated issues as bars and points, sub-issues under their parent, and cycles as bands', async () => {
    const tl = await openTimeline();
    expect(bar('DEV-1').getAttribute('aria-label')).toBe('DEV-1 Task 1, 2026-05-10 to 2026-05-12');
    expect(bar('DEV-2').getAttribute('aria-label')).toBe('DEV-2 Task 2, due 2026-05-11');
    const order = within(tl).getAllByRole('button', { name: /^DEV-\d .*, / }).map((b) => b.getAttribute('aria-label')!.split(' ')[0]);
    expect(order).toEqual(['DEV-1', 'DEV-2', 'DEV-3']);
    expect(within(tl).queryByRole('button', { name: /^DEV-4 / })).toBeNull();
    expect(within(tl).getByText(/1 issue in this view has no dates/)).toBeTruthy();
    expect(within(tl).getByText('Sprint 1')).toBeTruthy();
  });

  it('applies the board filter', async () => {
    await openTimeline();
    await userEvent.selectOptions(screen.getByLabelText('Assignee filter'), 'u1');
    await waitFor(() => expect(screen.queryByRole('button', { name: /^DEV-3 .*, / })).toBeNull());
    expect(bar('DEV-1')).toBeTruthy();
  });

  it('switches between a day and a week scale', async () => {
    const tl = await openTimeline();
    const day = within(tl).getByRole('button', { name: 'Day' });
    const week = within(tl).getByRole('button', { name: 'Week' });
    expect(day.getAttribute('aria-pressed')).toBe('true');
    const wide = bar('DEV-1').style.width;
    await userEvent.click(week);
    expect(week.getAttribute('aria-pressed')).toBe('true');
    expect(bar('DEV-1').style.width).not.toBe(wide);
  });

  it('changes dates from the keyboard and opens the issue with Enter', async () => {
    await openTimeline();
    bar('DEV-1').focus();
    await userEvent.keyboard('{ArrowRight}');
    await waitFor(() => expect(patches).toEqual([{ ref: 'DEV-1', body: { due_date: '2026-05-13' } }]));
    await waitFor(() => expect(bar('DEV-1').getAttribute('aria-label')).toBe('DEV-1 Task 1, 2026-05-10 to 2026-05-13'));
    await userEvent.keyboard('{Shift>}{ArrowLeft}{/Shift}');
    await waitFor(() => expect(patches[1]).toEqual({ ref: 'DEV-1', body: { start_date: '2026-05-09' } }));
    expect(document.activeElement).toBe(bar('DEV-1'));
    await userEvent.keyboard('{Enter}');
    expect(await screen.findByRole('dialog')).toBeTruthy();
  });

  it('changes a date by dragging an end of the bar', async () => {
    await openTimeline();
    const end = screen.getByRole('button', { name: 'DEV-1 Task 1, 2026-05-10 to 2026-05-12' }).querySelector('[data-edge="end"]')!;
    fireEvent.pointerDown(end, { clientX: 100, pointerId: 1, button: 0 });
    fireEvent.pointerMove(end, { clientX: 100 + 2 * DAY_WIDTH.day + 3, pointerId: 1 });
    fireEvent.pointerUp(end, { clientX: 100 + 2 * DAY_WIDTH.day + 3, pointerId: 1 });
    await waitFor(() => expect(patches).toEqual([{ ref: 'DEV-1', body: { due_date: '2026-05-14' } }]));
    const start = bar('DEV-3').querySelector('[data-edge="start"]')!;
    fireEvent.pointerDown(start, { clientX: 300, pointerId: 2, button: 0 });
    fireEvent.pointerUp(start, { clientX: 300 - DAY_WIDTH.day, pointerId: 2 });
    await waitFor(() => expect(patches[1]).toEqual({ ref: 'DEV-3', body: { start_date: '2026-05-14' } }));
  });

  it('shows a refused change and puts the bar back', async () => {
    refuse = 'validation error: start_date 2026-05-13 is after due_date 2026-05-12';
    await openTimeline();
    bar('DEV-1').focus();
    await userEvent.keyboard('{ArrowRight}');
    expect((await screen.findByRole('alert')).textContent).toContain(refuse);
    expect(bar('DEV-1').getAttribute('aria-label')).toBe('DEV-1 Task 1, 2026-05-10 to 2026-05-12');
  });

  it('keeps the latest change when replies come back out of order, and reads it out', async () => {
    await openTimeline();
    held = [];
    bar('DEV-1').focus();
    await userEvent.keyboard('{ArrowRight}{ArrowRight}');
    await waitFor(() => expect(held).toHaveLength(2));
    const [first, second] = held!;
    second();
    await waitFor(() => expect(screen.getByText('DEV-1 now 2026-05-10 to 2026-05-14.')).toBeTruthy());
    first(); // the reply to the first press, 2026-05-13, arrives last
    await new Promise((r) => setTimeout(r, 20));
    expect(bar('DEV-1').getAttribute('aria-label')).toBe('DEV-1 Task 1, 2026-05-10 to 2026-05-14');
  });

  it('says why a key does nothing', async () => {
    issues[0] = issue(1, { start_date: '2026-05-12', due_date: '2026-05-12' });
    await openTimeline();
    bar('DEV-1').focus();
    await userEvent.keyboard('{ArrowLeft}');
    expect(await screen.findByText('DEV-1: the start date cannot pass the due date.')).toBeTruthy();
    expect(patches).toEqual([]);
  });

  it('lists issues dated far from today instead of drawing years of days', async () => {
    issues.push(issue(5, { due_date: '9999-12-31' }));
    const tl = await openTimeline();
    expect(within(tl).queryByRole('button', { name: /^DEV-5 .*, / })).toBeNull();
    expect(within(tl).getByText(/not drawn:/).textContent).toContain('DEV-5 (9999-12-31)');
    expect(tl.querySelectorAll('span.absolute').length).toBeLessThan(2000);
  });

  it('opens an issue with a click on its point or bar, but not at the end of a drag', async () => {
    await openTimeline();
    await userEvent.click(bar('DEV-2').querySelector('[data-edge]')!);
    expect(await screen.findByRole('dialog')).toBeTruthy();
  });

  it('does not open the issue at the end of a drag', async () => {
    await openTimeline();
    const end = bar('DEV-1').querySelector('[data-edge="end"]')!;
    fireEvent.pointerDown(end, { clientX: 100, pointerId: 1, button: 0 });
    fireEvent.pointerUp(end, { clientX: 100 + DAY_WIDTH.day, pointerId: 1 });
    fireEvent.click(end);
    await waitFor(() => expect(patches).toHaveLength(1));
    expect(screen.queryByRole('dialog')).toBeNull();
  });

  it('shows an earlier change saved after the latest one was refused, with no live update', async () => {
    await openTimeline();
    held = [];
    bar('DEV-1').focus();
    await userEvent.keyboard('{ArrowRight}');
    await waitFor(() => expect(held).toHaveLength(1));
    refuse = 'validation error: no';
    await userEvent.keyboard('{ArrowRight}');
    expect((await screen.findByRole('alert')).textContent).toContain('no');
    expect(bar('DEV-1').getAttribute('aria-label')).toBe('DEV-1 Task 1, 2026-05-10 to 2026-05-12');
    held![0](); // the first press was saved: 2026-05-13
    await waitFor(() => expect(bar('DEV-1').getAttribute('aria-label')).toBe('DEV-1 Task 1, 2026-05-10 to 2026-05-13'));
  });
});
