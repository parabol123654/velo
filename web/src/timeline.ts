// Timeline helpers: dates as YYYY-MM-DD strings, counted in whole days (UTC).
import type { Issue } from './api';

export type Scale = 'day' | 'week';

// DAY_WIDTH is how many pixels one day takes at each scale.
export const DAY_WIDTH: Record<Scale, number> = { day: 32, week: 10 };

const MS_PER_DAY = 86_400_000;

// dayNumber counts days since 1970-01-01; dayString turns it back.
export function dayNumber(d: string): number {
  const [y, m, day] = d.slice(0, 10).split('-').map(Number);
  return Math.round(Date.UTC(y, m - 1, day) / MS_PER_DAY);
}

export function dayString(n: number): string {
  return new Date(n * MS_PER_DAY).toISOString().slice(0, 10);
}

export function addDays(d: string, n: number): string {
  return dayString(dayNumber(d) + n);
}

// span is where an issue sits: a bar from its start to its due date, or a
// point when it has only one of them.
export function span(it: Issue): { from: string; to: string; point: boolean } | null {
  const from = it.start_date || it.due_date;
  const to = it.due_date || it.start_date;
  if (!from || !to) return null;
  return { from, to, point: !it.start_date || !it.due_date };
}

export interface Row {
  issue: Issue;
  depth: number; // 0 for a top-level row, 1 for a sub-issue under it, ...
}

// timelineRows lists the issues that have a date, earliest first, each one
// followed by its sub-issues. A sub-issue whose parent is not on the
// timeline (no dates, or filtered out) is a row of its own.
export function timelineRows(issues: Issue[]): Row[] {
  const dated = issues.filter((it) => span(it));
  const ids = new Set(dated.map((it) => it.id));
  const byStart = (a: Issue, b: Issue) =>
    span(a)!.from.localeCompare(span(b)!.from) || a.identifier.localeCompare(b.identifier, undefined, { numeric: true });
  const children = new Map<string, Issue[]>();
  for (const it of dated) {
    if (it.parent_id && ids.has(it.parent_id)) {
      children.set(it.parent_id, [...(children.get(it.parent_id) ?? []), it]);
    }
  }
  const rows: Row[] = [];
  const seen = new Set<string>();
  const add = (it: Issue, depth: number) => {
    if (seen.has(it.id)) return; // a parent loop cannot recurse forever
    seen.add(it.id);
    rows.push({ issue: it, depth });
    for (const child of (children.get(it.id) ?? []).sort(byStart)) add(child, depth + 1);
  };
  for (const it of dated.filter((d) => !d.parent_id || !ids.has(d.parent_id)).sort(byStart)) add(it, 0);
  // Issues in a parent loop (older data may hold one) have no root: each
  // loop starts at its earliest issue, so none goes missing.
  for (const it of dated.filter((d) => !seen.has(d.id)).sort(byStart)) add(it, 0);
  return rows;
}

export type Edge = 'start' | 'end';

// moveDates is the change that moves one end of an issue's bar by delta
// days, or null when there is nothing to change or the start would pass
// the due date. A point with only a due date gets a start date when its
// start moves (earlier only); one with only a start date moves that.
export function moveDates(it: Issue, edge: Edge, delta: number): Partial<Pick<Issue, 'start_date' | 'due_date'>> | null {
  if (delta === 0) return null;
  const start = it.start_date || '';
  const due = it.due_date || '';
  if (!due) return start ? { start_date: addDays(start, delta) } : null;
  if (edge === 'end') {
    const next = addDays(due, delta);
    return start && next < start ? null : { due_date: next };
  }
  const next = addDays(start || due, delta);
  return next > due ? null : { start_date: next };
}
