import { useMemo, useRef, useState, type KeyboardEvent, type MouseEvent, type PointerEvent } from 'react';
import type { Cycle, Issue } from '../api';
import { DAY_WIDTH, dayNumber, dayString, moveDates, span, timelineRows, type Edge, type Scale } from '../timeline';

const LABEL_WIDTH = 260;
const ROW_HEIGHT = 32;
const PAD_DAYS = 3;
// WINDOW_DAYS bounds the days drawn around today: a typo such as year 2206
// would otherwise draw hundreds of thousands of days.
const WINDOW_DAYS = 730;
const MONTHS = ['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec'];

type DatePatch = Partial<Pick<Issue, 'start_date' | 'due_date'>>;

interface Drag {
  id: string;
  edge: Edge;
  x0: number;
  delta: number;
}

// TimelineView shows the issues that have dates as bars from start to due
// date (a point when only one is set), sub-issues under their parent, and
// the project's cycles as bands behind them. Dragging an end of a bar, or
// the arrow keys on a focused bar, change the dates through onChangeDates.
export function TimelineView({
  issues,
  cycles,
  today,
  onOpen,
  onChangeDates,
  onNote,
}: {
  issues: Issue[];
  cycles: Cycle[];
  today: string; // YYYY-MM-DD
  onOpen: (iss: Issue) => void;
  onChangeDates: (iss: Issue, patch: DatePatch) => void;
  onNote: (text: string) => void; // read out by screen readers
}) {
  const [scale, setScale] = useState<Scale>('day');
  const [drag, setDrag] = useState<Drag | null>(null);
  const moved = useRef(false); // the last pointer press dragged: its click is no click
  const dw = DAY_WIDTH[scale];
  const minDay = dayNumber(today) - WINDOW_DAYS;
  const maxDay = dayNumber(today) + WINDOW_DAYS;
  // far: dated issues wholly outside the window, listed instead of drawn.
  const { rows, far, bands } = useMemo(() => {
    const overlaps = (from: string, to: string) => dayNumber(to) >= minDay && dayNumber(from) <= maxDay;
    const far = issues.filter((it) => {
      const s = span(it);
      return s && !overlaps(s.from, s.to);
    });
    return {
      rows: timelineRows(issues.filter((it) => !far.includes(it))),
      far,
      bands: cycles.filter((c) => c.start_date && c.end_date && c.start_date <= c.end_date && overlaps(c.start_date, c.end_date)),
    };
  }, [issues, cycles, minDay, maxDay]);
  const undated = issues.length - issues.filter((it) => span(it)).length;

  // The days shown: every bar, band and today, with a few days around them;
  // on the week scale from a Monday.
  const [first, last] = useMemo(() => {
    const days = [dayNumber(today)];
    for (const r of rows) {
      const s = span(r.issue)!;
      days.push(dayNumber(s.from), dayNumber(s.to));
    }
    for (const c of bands) days.push(dayNumber(c.start_date), dayNumber(c.end_date));
    let lo = Math.max(Math.min(...days), minDay) - PAD_DAYS;
    const hi = Math.min(Math.max(...days), maxDay) + PAD_DAYS;
    if (scale === 'week') lo -= (new Date(lo * 86_400_000).getUTCDay() + 6) % 7; // back to Monday
    return [lo, hi];
  }, [rows, bands, today, scale]);
  const width = (last - first + 1) * dw;
  const x = (d: string) => (dayNumber(d) - first) * dw;
  // A band starting before the drawn days starts at the edge.
  const bandLeft = (c: Cycle) => (Math.max(dayNumber(c.start_date), first) - first) * dw;

  const shown = (it: Issue): Issue => {
    if (!drag || drag.id !== it.id) return it;
    return { ...it, ...(moveDates(it, drag.edge, drag.delta) ?? {}) };
  };

  const change = (it: Issue, edge: Edge, delta: number) => {
    const patch = moveDates(it, edge, delta);
    if (patch) onChangeDates(it, patch);
    else if (delta !== 0)
      onNote(
        it.start_date && it.due_date
          ? `${it.identifier}: the start date cannot pass the due date.`
          : `${it.identifier}: a start date must be before the due date.`
      );
  };

  const onKey = (e: KeyboardEvent, it: Issue) => {
    if (e.key === 'Enter' || e.key === ' ') {
      e.preventDefault();
      onOpen(it);
    } else if (e.key === 'ArrowLeft' || e.key === 'ArrowRight') {
      e.preventDefault();
      e.stopPropagation();
      change(it, e.shiftKey ? 'start' : 'end', e.key === 'ArrowRight' ? 1 : -1);
    }
  };

  const grab = (e: PointerEvent, it: Issue, edge: Edge) => {
    if (e.button !== 0) return;
    e.stopPropagation();
    e.preventDefault();
    (e.currentTarget as Element).setPointerCapture?.(e.pointerId);
    setDrag({ id: it.id, edge, x0: e.clientX, delta: 0 });
  };
  const deltaAt = (e: PointerEvent) => (drag ? Math.round((e.clientX - drag.x0) / dw) : 0);
  const handleProps = (it: Issue, edge: Edge) => ({
    'data-edge': edge,
    onPointerDown: (e: PointerEvent) => grab(e, it, edge),
    onPointerMove: (e: PointerEvent) => {
      if (drag?.id === it.id) setDrag({ ...drag, delta: deltaAt(e) });
    },
    onPointerUp: (e: PointerEvent) => {
      if (drag?.id !== it.id) return;
      const delta = deltaAt(e);
      moved.current = delta !== 0;
      setDrag(null);
      change(it, drag.edge, delta);
    },
    onPointerCancel: () => setDrag(null),
    onClick: (e: MouseEvent) => {
      if (moved.current) e.stopPropagation(); // the end of a drag opens nothing; a plain click opens the issue
      moved.current = false;
    },
  });

  const ticks: { day: number; label: string; strong: boolean }[] = [];
  for (let d = first; d <= last; d++) {
    const s = dayString(d);
    const [, m, dd] = s.split('-').map(Number);
    if (scale === 'day') ticks.push({ day: d, label: dd === 1 || d === first ? `${MONTHS[m - 1]} ${dd}` : String(dd), strong: dd === 1 });
    else if ((new Date(d * 86_400_000).getUTCDay() + 6) % 7 === 0) ticks.push({ day: d, label: `${MONTHS[m - 1]} ${dd}`, strong: dd <= 7 });
  }

  return (
    <section aria-label="Timeline" className="flex-1 flex flex-col min-h-0">
      <div className="px-6 py-2 flex items-center gap-3 border-b border-line t-meta text-muted">
        <div role="group" aria-label="Scale" className="flex gap-1">
          {(['day', 'week'] as const).map((s) => (
            <button
              key={s}
              aria-pressed={scale === s}
              onClick={() => setScale(s)}
              className={`btn px-2 py-0.5 cursor-pointer ${scale === s ? 'bg-raised text-strong' : ''}`}
            >
              {s === 'day' ? 'Day' : 'Week'}
            </button>
          ))}
        </div>
        <span>Drag a bar's ends to change its dates. On a bar: ←/→ move the due date, Shift+←/→ the start date, Enter opens it.</span>
      </div>

      {rows.length === 0 && far.length === 0 ? (
        <div className="py-16 text-center t-body text-muted">No issues in this view have a start or due date.</div>
      ) : (
        <div className="flex-1 overflow-auto">
          <div className="relative" style={{ width: LABEL_WIDTH + width }}>
            {/* Header: days or weeks */}
            <div className="sticky top-0 z-20 flex bg-surface border-b border-line" style={{ height: 28 }}>
              <div className="sticky left-0 z-10 shrink-0 bg-surface border-r border-line" style={{ width: LABEL_WIDTH }} />
              <div className="relative" style={{ width }}>
                {ticks.map((t) => (
                  <span
                    key={t.day}
                    className={`absolute top-1.5 t-meta whitespace-nowrap ${t.strong ? 'text-fg' : 'text-muted'}`}
                    style={{ left: (t.day - first) * dw + 2 }}
                  >
                    {t.label}
                  </span>
                ))}
              </div>
            </div>

            {/* Body: bands and the today line behind the rows */}
            <div className="relative">
              <div aria-hidden className="absolute inset-y-0 pointer-events-none" style={{ left: LABEL_WIDTH, width }}>
                {bands.map((c) => (
                  <div
                    key={c.id}
                    className="absolute inset-y-0 bg-raised border-x border-line"
                    style={{
                      left: bandLeft(c),
                      width: (Math.min(dayNumber(c.end_date), last) - Math.max(dayNumber(c.start_date), first) + 1) * dw,
                    }}
                  />
                ))}
                <div className="absolute inset-y-0 border-l border-line-strong" style={{ left: x(today) + dw / 2 }} />
              </div>
              {bands.length > 0 && (
                <div className="relative flex" style={{ height: 20 }}>
                  <div className="sticky left-0 shrink-0 bg-surface border-r border-line" style={{ width: LABEL_WIDTH }} />
                  <div className="relative" style={{ width }}>
                    {bands.map((c) => (
                      <span key={c.id} className="absolute top-0.5 t-meta text-muted whitespace-nowrap" style={{ left: bandLeft(c) + 4 }}>
                        {c.name}
                      </span>
                    ))}
                  </div>
                </div>
              )}

              {rows.map(({ issue, depth }) => {
                const it = shown(issue);
                const s = span(it)!;
                const done = it.state_category === 'completed' || it.state_category === 'canceled';
                const label = s.point
                  ? `${it.identifier} ${it.title}, ${it.due_date ? `due ${it.due_date}` : `starts ${it.start_date}`}`
                  : `${it.identifier} ${it.title}, ${s.from} to ${s.to}`;
                // A bar running past the drawn days is cut at the edge.
                const fromDay = Math.max(dayNumber(s.from), first);
                const toDay = Math.min(dayNumber(s.to), last);
                const left = (fromDay - first) * dw;
                const barWidth = (toDay - fromDay + 1) * dw;
                const handle = Math.min(8, Math.floor(barWidth / 3)); // a one-day bar at the week scale is 10 px
                return (
                  <div key={issue.id} className="relative flex" style={{ height: ROW_HEIGHT }}>
                    <button
                      onClick={() => onOpen(issue)}
                      tabIndex={-1}
                      className="sticky left-0 z-10 shrink-0 flex items-center gap-2 pr-2 bg-surface border-r border-line t-table text-left cursor-pointer hover:bg-raised"
                      style={{ width: LABEL_WIDTH, paddingLeft: 24 + depth * 16 }}
                    >
                      <span className="shrink-0 text-muted">{issue.identifier}</span>
                      <span className={`truncate ${done ? 'text-dim' : 'text-fg'}`}>{issue.title}</span>
                    </button>
                    <div className="relative" style={{ width }}>
                      <div
                        role="button"
                        tabIndex={0}
                        aria-label={label}
                        title={label}
                        onKeyDown={(e) => onKey(e, issue)}
                        onClick={() => onOpen(issue)}
                        className={`absolute top-1.5 flex items-stretch cursor-pointer focus:outline focus:outline-2 focus:outline-offset-2 focus:outline-fg ${
                          s.point ? 'rotate-45' : 'rounded'
                        } ${done ? 'bg-dim' : 'bg-fg'}`}
                        style={
                          s.point
                            ? { left: left + dw / 2 - 7, width: 14, height: 14, marginTop: 3 }
                            : { left, width: barWidth, height: ROW_HEIGHT - 12 }
                        }
                      >
                        {s.point ? (
                          <span {...handleProps(issue, it.due_date ? 'end' : 'start')} className="flex-1 cursor-ew-resize" />
                        ) : (
                          <>
                            <span {...handleProps(issue, 'start')} className="shrink-0 cursor-ew-resize" style={{ width: handle }} />
                            <span className="flex-1" />
                            <span {...handleProps(issue, 'end')} className="shrink-0 cursor-ew-resize" style={{ width: handle }} />
                          </>
                        )}
                      </div>
                    </div>
                  </div>
                );
              })}
            </div>
          </div>
          {far.length > 0 && (
            <p className="px-6 pt-3 t-meta text-muted">
              Dated more than two years from today, so not drawn:{' '}
              {far.map((it, i) => {
                const s = span(it)!;
                return (
                  <span key={it.id}>
                    {i > 0 && ', '}
                    <button onClick={() => onOpen(it)} className="underline cursor-pointer">
                      {it.identifier}
                    </button>{' '}
                    ({s.from === s.to ? s.from : `${s.from} to ${s.to}`})
                  </span>
                );
              })}
              .
            </p>
          )}
          {undated > 0 && (
            <p className="px-6 py-3 t-meta text-muted">
              {undated === 1
                ? '1 issue in this view has no dates; give it a start or due date to place it here.'
                : `${undated} issues in this view have no dates; give them a start or due date to place them here.`}
            </p>
          )}
        </div>
      )}
    </section>
  );
}
