// @vitest-environment jsdom
// QA for the Timeline view: refusals while other changes are in flight,
// SSE updates, a project switch mid-change, week-scale math, focus after a
// re-sort, cycle bands cut by the window, the drawer's Start date field, and
// the monochrome rule. The whole app runs against a fake API, as in
// timeline.view.test.tsx.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { App } from './App';
import type { Issue } from './api';
import { DAY_WIDTH, addDays, timelineRows } from './timeline';

const me = { id: 'u1', email: 'me@velo.dev', name: 'Me', role: 'admin', created_at: '' };
const project = { id: 'p1', key: 'DEV', name: 'Dev', description: '', issue_seq: 4, issue_count: 4, open_issue_count: 4, created_at: '' };
const ops = { id: 'p2', key: 'OPS', name: 'Ops', description: '', issue_seq: 0, issue_count: 0, open_issue_count: 0, created_at: '' };
const todo = { id: 's1', project_id: 'p1', name: 'Todo', category: 'unstarted', color: '#888', position: 1 };
const TODAY = '2026-05-15';
let cycles: unknown[];

const issue = (n: number, extra: Partial<Issue> = {}): Issue =>
  ({
    id: `i${n}`, project_id: 'p1', project_key: 'DEV', number: n, identifier: `DEV-${n}`, title: `Task ${n}`, description: '',
    state_id: 's1', state_name: 'Todo', state_category: 'unstarted', state_color: '#888', priority: 0,
    creator_id: 'u1', creator_name: 'Me', position: n * 1000, labels: [], sub_issue_count: 0, sub_issue_done_count: 0,
    comment_count: 0, blocked_by_count: 0, created_at: '', updated_at: '', ...extra,
  }) as Issue;

let issues: Issue[];
let patches: { ref: string; body: Record<string, unknown> }[];
let refuse = '';
// held: PATCH replies wait here until a test sends them, in any order.
let held: (() => void)[] | null = null;
let es: FakeEventSource | null = null;

const json = (status: number, body: unknown) =>
  new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });

async function fakeFetch(input: RequestInfo | URL, init?: RequestInit): Promise<Response> {
  const url = new URL(String(input), 'http://velo.test');
  const method = init?.method ?? 'GET';
  const path = url.pathname;
  if (path === '/api/auth/status') return json(200, { has_users: true, user: me });
  if (path === '/api/projects') return json(200, [project, ops]);
  if (path === '/api/users') return json(200, [me]);
  if (path === '/api/projects/DEV') return json(200, { project, states: [todo], labels: [], cycles });
  if (path === '/api/projects/OPS') return json(200, { project: ops, states: [], labels: [], cycles: [] });
  if (path === '/api/notifications') return json(200, { notifications: [], unread_count: 0 });
  if (path === '/api/issues' && method === 'GET') {
    if (url.searchParams.get('project') === 'OPS') return json(200, []);
    return json(200, issues);
  }
  const m = path.match(/^\/api\/issues\/(DEV-\d+)$/);
  if (m && method === 'PATCH') {
    const body = JSON.parse(String(init?.body));
    patches.push({ ref: m[1], body });
    let reply: Response;
    if (refuse) reply = json(400, { error: refuse });
    else {
      const cur = issues.find((i) => i.identifier === m[1])!;
      Object.assign(cur, body);
      reply = json(200, { ...cur });
    }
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
  constructor() {
    es = this; // eslint-disable-line @typescript-eslint/no-this-alias
  }
  addEventListener() {}
  close() {}
}

class FakePointerEvent extends MouseEvent {
  pointerId: number;
  constructor(type: string, init: PointerEventInit = {}) {
    super(type, init);
    this.pointerId = init.pointerId ?? 0;
  }
}

beforeEach(() => {
  vi.useFakeTimers({ toFake: ['Date'] });
  vi.setSystemTime(new Date(`${TODAY}T12:00:00`));
  vi.stubGlobal('PointerEvent', FakePointerEvent);
  cycles = [];
  issues = [
    issue(1, { start_date: '2026-05-10', due_date: '2026-05-12' }),
    issue(2, { parent_id: 'i1', due_date: '2026-05-11' }),
    issue(3, { start_date: '2026-05-15', due_date: '2026-05-18' }),
    issue(4),
  ];
  patches = [];
  refuse = '';
  held = null;
  es = null;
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
const bar = (ref: string) => screen.getByRole('button', { name: new RegExp(`^${ref} .*, `) });
const label = (ref: string) => bar(ref).getAttribute('aria-label');
const sse = (type: string, payload: unknown) =>
  act(() => es!.onmessage!({ data: JSON.stringify({ type, payload }) } as MessageEvent));
const settle = () => act(() => new Promise((r) => setTimeout(r, 30)));

describe('Timeline QA: replies and refusals', () => {
  it('two refused key presses put the bar back where the server has it', async () => {
    await openTimeline();
    held = [];
    refuse = 'service unavailable';
    bar('DEV-1').focus();
    await userEvent.keyboard('{ArrowRight}{ArrowRight}');
    await waitFor(() => expect(held).toHaveLength(2));
    expect(label('DEV-1')).toBe('DEV-1 Task 1, 2026-05-10 to 2026-05-14');
    held![0]();
    await settle();
    held![1]();
    await settle();
    // Neither change was saved: the server still has 2026-05-12.
    expect(label('DEV-1')).toBe('DEV-1 Task 1, 2026-05-10 to 2026-05-12');
  });

  it('two refused key presses, replies in reverse order, also put the bar back', async () => {
    await openTimeline();
    held = [];
    refuse = 'service unavailable';
    bar('DEV-1').focus();
    await userEvent.keyboard('{ArrowRight}{ArrowRight}');
    await waitFor(() => expect(held).toHaveLength(2));
    held![1]();
    await settle();
    held![0]();
    await settle();
    expect(label('DEV-1')).toBe('DEV-1 Task 1, 2026-05-10 to 2026-05-12');
  });

  it('an earlier change saved, the newer refused: the bar shows the saved one', async () => {
    await openTimeline();
    held = [];
    bar('DEV-1').focus();
    await userEvent.keyboard('{ArrowRight}');
    await waitFor(() => expect(held).toHaveLength(1));
    refuse = 'validation error: nope';
    await userEvent.keyboard('{ArrowRight}');
    await waitFor(() => expect(held).toHaveLength(2));
    held![0]();
    await settle();
    held![1]();
    expect((await screen.findByRole('alert')).textContent).toContain('nope');
    expect(label('DEV-1')).toBe('DEV-1 Task 1, 2026-05-10 to 2026-05-13');
  });

  it('an SSE update from another client while a change is in flight is not undone by a refusal', async () => {
    await openTimeline();
    held = [];
    refuse = 'validation error: nope';
    bar('DEV-1').focus();
    await userEvent.keyboard('{ArrowRight}');
    await waitFor(() => expect(held).toHaveLength(1));
    await sse('issue.updated', { ...issues[0], start_date: '2026-05-01', due_date: '2026-05-20' });
    expect(label('DEV-1')).toBe('DEV-1 Task 1, 2026-05-01 to 2026-05-20');
    held![0]();
    await screen.findByRole('alert');
    expect(label('DEV-1')).toBe('DEV-1 Task 1, 2026-05-01 to 2026-05-20');
  });

  it('an SSE update during a drag: the drop moves from the new dates', async () => {
    await openTimeline();
    const end = bar('DEV-1').querySelector('[data-edge="end"]')!;
    fireEvent.pointerDown(end, { clientX: 100, pointerId: 1, button: 0 });
    fireEvent.pointerMove(end, { clientX: 100 + DAY_WIDTH.day, pointerId: 1 });
    await sse('issue.updated', { ...issues[0], due_date: '2026-05-20' });
    const end2 = bar('DEV-1').querySelector('[data-edge="end"]')!;
    fireEvent.pointerUp(end2, { clientX: 100 + DAY_WIDTH.day, pointerId: 1 });
    await waitFor(() => expect(patches).toEqual([{ ref: 'DEV-1', body: { due_date: '2026-05-21' } }]));
  });

  it('a change still in flight when the user switches project is not read out in the new project', async () => {
    await openTimeline();
    held = [];
    bar('DEV-1').focus();
    await userEvent.keyboard('{ArrowRight}');
    await waitFor(() => expect(held).toHaveLength(1));
    await userEvent.click(screen.getByRole('button', { name: /OPS/ }));
    await waitFor(() => expect(screen.queryByRole('button', { name: /^DEV-1 .*, / })).toBeNull());
    held![0]();
    await settle();
    // Card moves do not announce after a project switch (App.tsx moveCard); nor should dates.
    expect(screen.queryByText(/DEV-1 now/)).toBeNull();
  });

  it('a refusal after a project switch shows no error in the new project', async () => {
    await openTimeline();
    held = [];
    refuse = 'validation error: nope';
    bar('DEV-1').focus();
    await userEvent.keyboard('{ArrowRight}');
    await waitFor(() => expect(held).toHaveLength(1));
    await userEvent.click(screen.getByRole('button', { name: /OPS/ }));
    await waitFor(() => expect(screen.queryByRole('button', { name: /^DEV-1 .*, / })).toBeNull());
    held![0]();
    await settle();
    expect(screen.queryByText(/nope/)).toBeNull();
  });
});

describe('Timeline QA: layout', () => {
  it('week scale starts on a Monday and draws a day as DAY_WIDTH.week pixels', async () => {
    const tl = await openTimeline();
    await userEvent.click(within(tl).getByRole('button', { name: 'Week' }));
    // Days drawn: 2026-05-10 - 3 = 05-07 (Thursday), back to Monday 05-04.
    const ticks = Array.from(tl.querySelectorAll('span.absolute.top-1\\.5')) as HTMLElement[];
    expect(ticks[0].textContent).toBe('May 4');
    expect(ticks[0].style.left).toBe('2px');
    expect(ticks.map((t) => t.textContent)).toEqual(['May 4', 'May 11', 'May 18']);
    const b = bar('DEV-1');
    expect(b.style.left).toBe(`${6 * DAY_WIDTH.week}px`); // 05-10 is 6 days after 05-04
    expect(b.style.width).toBe(`${3 * DAY_WIDTH.week}px`);
  });

  it('keeps keyboard focus on the bar when a start-date change re-sorts the rows', async () => {
    issues = [
      issue(1, { start_date: '2026-05-10', due_date: '2026-05-20' }),
      issue(3, { start_date: '2026-05-11', due_date: '2026-05-18' }),
      issue(5, { start_date: '2026-05-12', due_date: '2026-05-13' }),
    ];
    const tl = await openTimeline();
    const order = () =>
      within(tl).getAllByRole('button', { name: /^DEV-\d .*, / }).map((b) => b.getAttribute('aria-label')!.split(' ')[0]);
    expect(order()).toEqual(['DEV-1', 'DEV-3', 'DEV-5']);
    bar('DEV-1').focus();
    await userEvent.keyboard('{Shift>}{ArrowRight}{ArrowRight}{ArrowRight}{/Shift}');
    await waitFor(() => expect(patches).toHaveLength(3));
    await waitFor(() => expect(label('DEV-1')).toBe('DEV-1 Task 1, 2026-05-13 to 2026-05-20'));
    expect(order()).toEqual(['DEV-3', 'DEV-5', 'DEV-1']);
    expect(document.activeElement).toBe(bar('DEV-1'));
  });

  it('a cycle that started long ago still shows its band and name inside the chart', async () => {
    cycles = [
      {
        id: 'c1', project_id: 'p1', name: 'Long cycle', description: '', start_date: addDays(TODAY, -1000), end_date: addDays(TODAY, 10),
        status: 'active', issue_count: 0, completed_count: 0, created_at: '',
      },
    ];
    const tl = await openTimeline();
    const name = within(tl).getByText('Long cycle') as HTMLElement;
    expect(parseFloat(name.style.left)).toBeGreaterThanOrEqual(0);
    const band = tl.querySelector('[aria-hidden] .bg-raised') as HTMLElement;
    expect(parseFloat(band.style.left)).toBeGreaterThanOrEqual(0);
  });

  it('a cycle that is wholly outside the window draws no band', async () => {
    cycles = [
      {
        id: 'c2', project_id: 'p1', name: 'Ancient', description: '', start_date: '2000-01-01', end_date: '2000-01-14',
        status: 'completed', issue_count: 0, completed_count: 0, created_at: '',
      },
    ];
    const tl = await openTimeline();
    expect(within(tl).queryByText('Ancient')).toBeNull();
  });

  it('deeply nested sub-issues are indented under each other', async () => {
    issues = [
      issue(1, { due_date: '2026-05-20' }),
      issue(2, { parent_id: 'i1', due_date: '2026-05-10' }),
      issue(3, { parent_id: 'i2', due_date: '2026-05-11' }),
      issue(4, { parent_id: 'i3', due_date: '2026-05-01' }),
      issue(5, { due_date: '2026-05-15' }),
    ];
    const rows = timelineRows(issues);
    expect(rows.map((r) => [r.issue.identifier, r.depth])).toEqual([
      ['DEV-5', 0],
      ['DEV-1', 0],
      ['DEV-2', 1],
      ['DEV-3', 2],
      ['DEV-4', 3],
    ]);
  });

  it('a parent loop in the data still lists every dated issue once', () => {
    const rows = timelineRows([
      issue(1, { parent_id: 'i2', due_date: '2026-05-10' }),
      issue(2, { parent_id: 'i1', due_date: '2026-05-11' }),
      issue(3, { due_date: '2026-05-12' }),
    ]);
    expect(rows.map((r) => r.issue.identifier).sort()).toEqual(['DEV-1', 'DEV-2', 'DEV-3']);
  });

  it('a sub-issue whose parent is filtered out is a top-level row', () => {
    const rows = timelineRows([issue(2, { parent_id: 'i1', due_date: '2026-05-11' }), issue(3, { due_date: '2026-05-12' })]);
    expect(rows.map((r) => [r.issue.identifier, r.depth])).toEqual([
      ['DEV-2', 0],
      ['DEV-3', 0],
    ]);
  });
});

describe('Timeline QA: drawer Start date field', () => {
  it('a refused start date is shown, and the typed date stays in the field', async () => {
    await openTimeline();
    bar('DEV-1').focus();
    await userEvent.keyboard('{Enter}');
    const dlg = await screen.findByRole('dialog');
    const start = (await within(dlg).findByLabelText('Start date')) as HTMLInputElement;
    expect(start.value).toBe('2026-05-10');
    expect(start.max).toBe('2026-05-12');
    refuse = 'validation error: start_date 2026-05-13 is after due_date 2026-05-12';
    fireEvent.change(start, { target: { value: '2026-05-13' } });
    fireEvent.blur(start);
    expect((await screen.findByRole('alert')).textContent).toContain('is after due_date');
    expect(start.value).toBe('2026-05-13');
    expect(patches).toEqual([{ ref: 'DEV-1', body: { start_date: '2026-05-13' } }]);
  });

  it('a saved start date moves the bar on the timeline', async () => {
    await openTimeline();
    await userEvent.click(bar('DEV-3'));
    const dlg = await screen.findByRole('dialog');
    const start = (await within(dlg).findByLabelText('Start date')) as HTMLInputElement;
    fireEvent.change(start, { target: { value: '2026-05-14' } });
    fireEvent.keyDown(start, { key: 'Enter' });
    await waitFor(() => expect(patches).toEqual([{ ref: 'DEV-3', body: { start_date: '2026-05-14' } }]));
    // The drawer leaves the board to SSE, as the server sends after a PATCH.
    await sse('issue.updated', { ...issues[2] });
    await waitFor(() => expect(label('DEV-3')).toBe('DEV-3 Task 3, 2026-05-14 to 2026-05-18'));
  });
});

// --- monochrome rule (same scan as App.monochrome.qa.test.tsx) ------------
const HUE = /\b(zinc|slate|gray|grey|neutral|stone|indigo|violet|purple|rose|red|emerald|green|amber|yellow|orange|sky|blue|cyan|teal|pink|lime|fuchsia)-\d{2,3}\b/;
const ARBITRARY_COLOR = /\b(bg|text|border|ring|fill|stroke|from|via|to|outline|decoration|accent|caret|divide|shadow)-\[(#|rgb|hsl|oklch|color)/;
const OTHER = /\bdark:(bg|text|border|ring|fill|stroke|divide)-|\bfont-(mono|semibold|bold|extrabold|black)\b|\buppercase\b|\btracking-(wide|wider|widest|tight|tighter)\b|\bshadow(-(sm|md|lg|xl|2xl|inner))?\b(?!-none)|\bbg-gradient-|\bbg-linear-/;
function styleViolations(root: Element): string[] {
  const out: string[] = [];
  for (const el of [root, ...Array.from(root.querySelectorAll('*'))]) {
    const cls = el.getAttribute('class') ?? '';
    for (const re of [HUE, ARBITRARY_COLOR, OTHER]) {
      const m = cls.match(re);
      if (m) out.push(`<${el.tagName.toLowerCase()} class="${cls}">: ${m[0]}`);
    }
    const style = el.getAttribute('style') ?? '';
    if (/color|background|fill|stroke|shadow|gradient|filter|opacity/i.test(style)) out.push(`style="${style}"`);
  }
  return out;
}

describe('Timeline QA: monochrome', () => {
  it('has no hue, and at most one primary action', async () => {
    cycles = [
      {
        id: 'c1', project_id: 'p1', name: 'Sprint 1', description: '', start_date: '2026-05-08', end_date: '2026-05-21',
        status: 'active', issue_count: 0, completed_count: 0, created_at: '',
      },
    ];
    issues.push(issue(5, { start_date: '2026-05-01', due_date: '2026-05-02', state_category: 'completed', state_color: '#00ff00' }));
    issues.push(issue(6, { due_date: '9999-12-31' }));
    const tl = await openTimeline();
    expect(styleViolations(document.body)).toEqual([]);
    await userEvent.click(within(tl).getByRole('button', { name: 'Week' }));
    expect(styleViolations(document.body)).toEqual([]);
    expect(document.body.innerHTML).not.toMatch(/#00ff00|#888/);
    expect(document.querySelectorAll('.btn-primary, .bg-invert').length).toBeLessThanOrEqual(1);
  });
});
