import React from 'react';
import { Trash2 } from 'lucide-react';
import { api, Cycle } from '../api';
import { ErrorLine } from './ErrorLine';
import { Glyph, GlyphKind } from './Glyph';

const STATUS: Record<Cycle['status'], { glyph: GlyphKind; label: string }> = {
  active: { glyph: 'progress', label: 'Active' },
  upcoming: { glyph: 'ready', label: 'Upcoming' },
  completed: { glyph: 'done', label: 'Completed' },
};

// The Cycles view. Its drafts live in App, so they survive switching views.
export function CyclesView({
  cycles,
  cycleName,
  setCycleName,
  cycleStart,
  setCycleStart,
  cycleEnd,
  setCycleEnd,
  handleCreateCycle,
  createError,
  filterCycle,
  setFilterCycle,
  onOpenBoard,
}: {
  cycles: Cycle[];
  cycleName: string;
  setCycleName: (v: string) => void;
  cycleStart: string;
  setCycleStart: (v: string) => void;
  cycleEnd: string;
  setCycleEnd: (v: string) => void;
  handleCreateCycle: (e: React.FormEvent) => void;
  createError: string;
  filterCycle: string;
  setFilterCycle: (v: string) => void;
  onOpenBoard: () => void;
}) {
  return (
    <div className="flex-1 overflow-y-auto p-6 max-w-4xl space-y-8">
      <form onSubmit={handleCreateCycle} className="p-4 rounded-lg bg-surface flex flex-wrap items-end gap-3">
        <div className="flex-1 min-w-48">
          <label htmlFor="cycle-name" className="block t-meta mb-1">
            Cycle name
          </label>
          <input
            id="cycle-name"
            type="text"
            required
            value={cycleName}
            onChange={(e) => setCycleName(e.target.value)}
            placeholder="Sprint 1 — Core MVP"
            className="input w-full px-3 py-1.5 t-table"
          />
        </div>
        <div>
          <label htmlFor="cycle-start" className="block t-meta mb-1">
            Start date
          </label>
          <input
            id="cycle-start"
            type="date"
            value={cycleStart}
            onChange={(e) => setCycleStart(e.target.value)}
            className="input px-3 py-1.5 t-table"
          />
        </div>
        <div>
          <label htmlFor="cycle-end" className="block t-meta mb-1">
            End date
          </label>
          <input
            id="cycle-end"
            type="date"
            value={cycleEnd}
            onChange={(e) => setCycleEnd(e.target.value)}
            className="input px-3 py-1.5 t-table"
          />
        </div>
        <button type="submit" className="btn-secondary px-4 py-1.5 t-table font-medium cursor-pointer">
          Create cycle
        </button>
        {createError && (
          <div className="basis-full">
            <ErrorLine text={createError} />
          </div>
        )}
      </form>

      <div className="space-y-4">
        {cycles.length === 0 ? (
          <p className="t-meta">No cycles created yet.</p>
        ) : (
          cycles.map((c) => {
            const pct = c.issue_count > 0 ? Math.round((c.completed_count / c.issue_count) * 100) : 0;
            const st = STATUS[c.status] ?? STATUS.upcoming;
            return (
              <section key={c.id} aria-label={c.name} className="p-4 rounded-lg bg-surface space-y-3">
                <div className="flex items-center justify-between gap-4">
                  <h3 className="t-section truncate min-w-0">{c.name}</h3>
                  <div className="flex items-center gap-1 shrink-0">
                    <button
                      onClick={() => {
                        setFilterCycle(c.id);
                        onOpenBoard();
                      }}
                      className="btn px-3 py-1.5 t-table cursor-pointer"
                    >
                      Open board
                    </button>
                    <button
                      title="Delete cycle (its issues stay)"
                      aria-label={`Delete cycle ${c.name}`}
                      onClick={() => {
                        if (!confirm(`Delete cycle ${c.name}? Its issues stay, without a cycle.`)) return;
                        if (filterCycle === c.id) setFilterCycle('');
                        void api.deleteCycle(c.id);
                      }}
                      className="btn p-2 text-muted cursor-pointer"
                    >
                      <Trash2 className="w-3.5 h-3.5" aria-hidden />
                    </button>
                  </div>
                </div>
                <div className="flex items-end justify-between gap-4">
                  <div className="space-y-1 min-w-0">
                    <p className="flex items-center gap-2 t-table text-fg">
                      <Glyph kind={st.glyph} />
                      <span>{st.label}</span>
                    </p>
                    <p className="t-meta">
                      {c.start_date || '—'} → {c.end_date || '—'}
                    </p>
                  </div>
                  <div className="text-right shrink-0">
                    <p className="t-number">{pct}%</p>
                    <p className="t-meta">
                      {c.completed_count} of {c.issue_count} done
                    </p>
                  </div>
                </div>
                <div className="w-full h-1 rounded bg-raised overflow-hidden" aria-hidden>
                  <div className="h-full bg-fg" style={{ width: `${pct}%` }} />
                </div>
              </section>
            );
          })
        )}
      </div>
    </div>
  );
}
