import React from 'react';
import { assignableUsers, Cycle, PRIORITIES, User } from '../api';
import { MarkdownEditor } from './Markdown';

// The Create Issue modal. Its drafts live in App, so Cancel keeps them.
export function NewIssueModal({
  activeKey,
  users,
  cycles,
  issTitle,
  setIssTitle,
  issDesc,
  setIssDesc,
  issPrio,
  setIssPrio,
  issAssignee,
  setIssAssignee,
  issCycle,
  setIssCycle,
  issDue,
  setIssDue,
  handleCreateIssue,
  setNewIssueOpen,
}: {
  activeKey: string;
  users: User[];
  cycles: Cycle[];
  issTitle: string;
  setIssTitle: (v: string) => void;
  issDesc: string;
  setIssDesc: (v: string) => void;
  issPrio: number;
  setIssPrio: (v: number) => void;
  issAssignee: string;
  setIssAssignee: (v: string) => void;
  issCycle: string;
  setIssCycle: (v: string) => void;
  issDue: string;
  setIssDue: (v: string) => void;
  handleCreateIssue: (e: React.FormEvent) => Promise<void>;
  setNewIssueOpen: (open: boolean) => void;
}) {
  return (
    <div
      className="fixed inset-0 z-50 flex items-center justify-center bg-black/50 backdrop-blur-xs p-4"
      onClick={() => setNewIssueOpen(false)}
    >
      <form
        onSubmit={handleCreateIssue}
        onClick={(e) => e.stopPropagation()}
        className="w-full max-w-xl rounded-2xl border border-zinc-200 dark:border-zinc-800 bg-white dark:bg-zinc-900 p-6 shadow-2xl space-y-4"
      >
        <div className="flex items-center justify-between">
          <span className="text-xs font-mono px-2 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 text-zinc-500">
            {activeKey} • New Issue
          </span>
          <span className="text-[11px] text-zinc-400">Ctrl+Enter to save</span>
        </div>
        <input
          autoFocus
          required
          value={issTitle}
          onChange={(e) => setIssTitle(e.target.value)}
          placeholder="Issue title..."
          className="w-full text-base font-medium bg-transparent border-b border-zinc-200 dark:border-zinc-800 pb-2 focus:outline-none focus:border-indigo-500"
        />
        <MarkdownEditor
          value={issDesc}
          onChange={setIssDesc}
          rows={4}
          onSubmitShortcut={() => {
            if (issTitle.trim()) {
              void handleCreateIssue({ preventDefault: () => {} } as React.FormEvent);
            }
          }}
        />
        <div className="flex flex-wrap items-center justify-between gap-2 pt-1">
          <div className="flex items-center gap-2">
            <select
              value={issPrio}
              onChange={(e) => setIssPrio(Number(e.target.value))}
              className="text-xs px-2.5 py-1.5 rounded-lg border border-zinc-200 dark:border-zinc-700 bg-white dark:bg-zinc-900"
            >
              {PRIORITIES.map((p) => (
                <option key={p.value} value={p.value}>
                  {p.label}
                </option>
              ))}
            </select>
            <select
              value={issAssignee}
              onChange={(e) => setIssAssignee(e.target.value)}
              className="text-xs px-2.5 py-1.5 rounded-lg border border-zinc-200 dark:border-zinc-700 bg-white dark:bg-zinc-900"
            >
              <option value="">Unassigned</option>
              {assignableUsers(users, issAssignee).map((u) => (
                <option key={u.id} value={u.id}>
                  {u.name}
                </option>
              ))}
            </select>
            <select
              value={issCycle}
              onChange={(e) => setIssCycle(e.target.value)}
              className="text-xs px-2.5 py-1.5 rounded-lg border border-zinc-200 dark:border-zinc-700 bg-white dark:bg-zinc-900"
            >
              <option value="">No cycle</option>
              {cycles.map((c) => (
                <option key={c.id} value={c.id}>
                  {c.name}
                </option>
              ))}
            </select>
            <input
              type="date"
              aria-label="Due date"
              title="Due date"
              value={issDue}
              onChange={(e) => setIssDue(e.target.value)}
              className="text-xs px-2.5 py-1 rounded-lg border border-zinc-200 dark:border-zinc-700 bg-white dark:bg-zinc-900"
            />
          </div>

          <div className="flex items-center gap-2">
            <button
              type="button"
              onClick={() => setNewIssueOpen(false)}
              className="px-3 py-1.5 rounded-lg text-xs text-zinc-500 cursor-pointer"
            >
              Cancel
            </button>
            <button
              type="submit"
              className="px-4 py-1.5 rounded-lg bg-indigo-600 hover:bg-indigo-500 text-white text-xs font-medium cursor-pointer"
            >
              Create Issue
            </button>
          </div>
        </div>
      </form>
    </div>
  );
}
