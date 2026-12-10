// Timeline helpers: rows (sub-issues under their parent), spans and date moves.
import { describe, expect, it } from 'vitest';
import { addDays, moveDates, span, timelineRows } from './timeline';
import type { Issue } from './api';

const iss = (n: number, extra: Partial<Issue> = {}) =>
  ({ id: `i${n}`, identifier: `DEV-${n}`, title: `t${n}`, ...extra }) as Issue;

describe('addDays', () => {
  it('crosses months and years', () => {
    expect(addDays('2026-12-31', 1)).toBe('2027-01-01');
    expect(addDays('2026-03-01', -1)).toBe('2026-02-28');
  });
});

describe('timelineRows', () => {
  it('lists dated issues by start, each followed by its sub-issues, and leaves undated ones out', () => {
    const rows = timelineRows([
      iss(1, { start_date: '2026-05-10', due_date: '2026-05-20' }),
      iss(2, { due_date: '2026-05-01' }),
      iss(3, { parent_id: 'i1', start_date: '2026-05-12', due_date: '2026-05-13' }),
      iss(4, {}),
      iss(5, { parent_id: 'i4', due_date: '2026-05-05' }), // parent undated: on its own
      iss(6, { parent_id: 'i3', start_date: '2026-05-12' }),
    ]);
    expect(rows.map((r) => [r.issue.identifier, r.depth])).toEqual([
      ['DEV-2', 0],
      ['DEV-5', 0],
      ['DEV-1', 0],
      ['DEV-3', 1],
      ['DEV-6', 2],
    ]);
  });
});

describe('span', () => {
  it('is a bar from start to due, or a point when one date is missing', () => {
    expect(span(iss(1, { start_date: '2026-05-10', due_date: '2026-05-12' }))).toEqual({ from: '2026-05-10', to: '2026-05-12', point: false });
    expect(span(iss(2, { due_date: '2026-05-12' }))).toEqual({ from: '2026-05-12', to: '2026-05-12', point: true });
    expect(span(iss(3, { start_date: '2026-05-10' }))).toEqual({ from: '2026-05-10', to: '2026-05-10', point: true });
  });
});

describe('moveDates', () => {
  const bar = iss(1, { start_date: '2026-05-10', due_date: '2026-05-12' });
  it('moves one end, never past the other', () => {
    expect(moveDates(bar, 'end', 2)).toEqual({ due_date: '2026-05-14' });
    expect(moveDates(bar, 'start', -3)).toEqual({ start_date: '2026-05-07' });
    expect(moveDates(bar, 'start', 2)).toEqual({ start_date: '2026-05-12' });
    expect(moveDates(bar, 'start', 3)).toBeNull();
    expect(moveDates(bar, 'end', -3)).toBeNull();
    expect(moveDates(bar, 'end', 0)).toBeNull();
  });
  it('moves the one date of a point, and gives a due-only point a start', () => {
    const due = iss(2, { due_date: '2026-05-12' });
    expect(moveDates(due, 'end', 1)).toEqual({ due_date: '2026-05-13' });
    expect(moveDates(due, 'start', -2)).toEqual({ start_date: '2026-05-10' });
    expect(moveDates(due, 'start', 1)).toBeNull();
    const start = iss(3, { start_date: '2026-05-10' });
    expect(moveDates(start, 'end', 1)).toEqual({ start_date: '2026-05-11' });
    expect(moveDates(start, 'start', -1)).toEqual({ start_date: '2026-05-09' });
  });
});
