import React, { useRef } from 'react';
import { ErrorLine } from './ErrorLine';
import { useDialog } from './useDialog';
import { useEscape } from './useEscape';
import { assignableUsers, Cycle, PRIORITIES, User } from '../api';
import { MarkdownEditor } from './Markdown';

// The new issue modal. Its drafts live in App, so Cancel keeps them.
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
  error,
  busy,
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
  error: string; // why the server refused the last try
  busy: boolean; // a try is on its way
  setNewIssueOpen: (open: boolean) => void;
}) {
  const dialog = useRef<HTMLFormElement>(null);
  useEscape(() => setNewIssueOpen(false), { ref: dialog });
  useDialog(dialog);
  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-bg/70 p-4" onClick={() => setNewIssueOpen(false)}>
      <form
        onSubmit={handleCreateIssue}
        onClick={(e) => e.stopPropagation()}
        ref={dialog}
        role="dialog"
        aria-modal="true"
        tabIndex={-1}
        aria-labelledby="new-issue-title"
        className="w-full max-w-xl rounded-lg bg-surface p-6 space-y-4 outline-none"
      >
        <div className="flex items-baseline justify-between gap-4">
          <h3 id="new-issue-title" className="t-section">
            New issue
          </h3>
          <span className="t-meta">
            In {activeKey} · Ctrl+Enter to save
          </span>
        </div>
        <input
          autoFocus
          required
          aria-label="Issue title"
          value={issTitle}
          onChange={(e) => setIssTitle(e.target.value)}
          placeholder="Issue title..."
          className="input w-full px-3 py-2 t-body"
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
          <div className="flex flex-wrap items-center gap-2">
            <select
              aria-label="Priority"
              value={issPrio}
              onChange={(e) => setIssPrio(Number(e.target.value))}
              className="input t-table px-2 py-1.5"
            >
              {PRIORITIES.map((p) => (
                <option key={p.value} value={p.value}>
                  {p.label}
                </option>
              ))}
            </select>
            <select
              aria-label="Assignee"
              value={issAssignee}
              onChange={(e) => setIssAssignee(e.target.value)}
              className="input t-table px-2 py-1.5"
            >
              <option value="">Unassigned</option>
              {assignableUsers(users, issAssignee).map((u) => (
                <option key={u.id} value={u.id}>
                  {u.name}
                </option>
              ))}
            </select>
            <select
              aria-label="Cycle"
              value={issCycle}
              onChange={(e) => setIssCycle(e.target.value)}
              className="input t-table px-2 py-1.5"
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
              className="input t-table px-2 py-1"
            />
          </div>

          <div className="flex items-center gap-2">
            <button type="button" onClick={() => setNewIssueOpen(false)} className="btn px-3 py-1.5 t-table cursor-pointer">
              Cancel
            </button>
            <button type="submit" disabled={busy} className="btn-primary px-4 py-1.5 t-table font-medium cursor-pointer disabled:cursor-default">
              Create issue
            </button>
          </div>
        </div>
        {error && <ErrorLine text={error} />}
      </form>
    </div>
  );
}
