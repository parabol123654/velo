import React from 'react';
import { Trash2 } from 'lucide-react';
import { api, Cycle } from '../api';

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
  filterCycle: string;
  setFilterCycle: (v: string) => void;
  onOpenBoard: () => void;
}) {
  return (
    <div className="flex-1 overflow-y-auto p-6 max-w-4xl space-y-6">
      <form
        onSubmit={handleCreateCycle}
        className="p-4 rounded-xl border border-zinc-200 dark:border-zinc-800 bg-white dark:bg-zinc-900/60 flex flex-wrap items-end gap-3"
      >
        <div className="flex-1 min-w-48">
          <label className="block text-xs text-zinc-400 mb-1">Sprint / Cycle Name</label>
          <input
            type="text"
            required
            value={cycleName}
            onChange={(e) => setCycleName(e.target.value)}
            placeholder="Sprint 1 — Core MVP"
            className="w-full px-3 py-1.5 rounded-lg text-xs border border-zinc-300 dark:border-zinc-700 bg-transparent"
          />
        </div>
        <div>
          <label className="block text-xs text-zinc-400 mb-1">Start Date</label>
          <input
            type="date"
            value={cycleStart}
            onChange={(e) => setCycleStart(e.target.value)}
            className="px-3 py-1.5 rounded-lg text-xs border border-zinc-300 dark:border-zinc-700 bg-transparent"
          />
        </div>
        <div>
          <label className="block text-xs text-zinc-400 mb-1">End Date</label>
          <input
            type="date"
            value={cycleEnd}
            onChange={(e) => setCycleEnd(e.target.value)}
            className="px-3 py-1.5 rounded-lg text-xs border border-zinc-300 dark:border-zinc-700 bg-transparent"
          />
        </div>
        <button
          type="submit"
          className="px-4 py-1.5 rounded-lg bg-indigo-600 hover:bg-indigo-500 text-white text-xs font-medium cursor-pointer"
        >
          + Create Cycle
        </button>
      </form>

      <div className="grid gap-3">
        {cycles.length === 0 ? (
          <p className="text-xs text-zinc-400">No cycles created yet.</p>
        ) : (
          cycles.map((c) => {
            const pct = c.issue_count > 0 ? Math.round((c.completed_count / c.issue_count) * 100) : 0;
            return (
              <div
                key={c.id}
                className="p-4 rounded-xl border border-zinc-200 dark:border-zinc-800 bg-white dark:bg-zinc-900/60 flex items-center justify-between gap-4"
              >
                <div className="space-y-1 min-w-0 flex-1">
                  <div className="flex items-center gap-2">
                    <span className="font-semibold text-sm">{c.name}</span>
                    <span className="text-[11px] px-2 py-0.5 rounded bg-indigo-500/10 text-indigo-500 capitalize">
                      {c.status}
                    </span>
                  </div>
                  <p className="text-xs text-zinc-400">
                    {c.start_date || '—'} → {c.end_date || '—'} • {c.completed_count}/{c.issue_count} completed ({pct}%)
                  </p>
                  <div className="w-full max-w-xs h-1.5 rounded-full bg-zinc-200 dark:bg-zinc-800 overflow-hidden">
                    <div className="h-full bg-emerald-500" style={{ width: `${pct}%` }} />
                  </div>
                </div>
                <button
                  onClick={() => {
                    setFilterCycle(c.id);
                    onOpenBoard();
                  }}
                  className="px-3 py-1.5 rounded-lg border border-zinc-200 dark:border-zinc-700 text-xs hover:bg-zinc-100 dark:hover:bg-zinc-800 cursor-pointer"
                >
                  Open Board →
                </button>
                <button
                  title="Delete cycle (its issues stay)"
                  onClick={() => {
                    if (!confirm(`Delete cycle ${c.name}? Its issues stay, without a cycle.`)) return;
                    if (filterCycle === c.id) setFilterCycle('');
                    void api.deleteCycle(c.id);
                  }}
                  className="p-1.5 text-zinc-400 hover:text-rose-500 cursor-pointer"
                >
                  <Trash2 className="w-3.5 h-3.5" />
                </button>
              </div>
            );
          })
        )}
      </div>
    </div>
  );
}
