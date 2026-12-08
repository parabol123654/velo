import React, { useRef } from 'react';
import { ErrorLine } from './ErrorLine';
import { useDialog } from './useDialog';
import { useEscape } from './useEscape';

// The new project modal. Its drafts live in App, so Cancel keeps them.
export function NewProjectModal({
  projKey,
  setProjKey,
  projName,
  setProjName,
  projDesc,
  setProjDesc,
  handleCreateProject,
  error,
  busy,
  setNewProjectOpen,
}: {
  projKey: string;
  setProjKey: (v: string) => void;
  projName: string;
  setProjName: (v: string) => void;
  projDesc: string;
  setProjDesc: (v: string) => void;
  handleCreateProject: (e: React.FormEvent) => void;
  error: string; // why the server refused the last try
  busy: boolean; // a try is on its way
  setNewProjectOpen: (open: boolean) => void;
}) {
  const dialog = useRef<HTMLFormElement>(null);
  useEscape(() => setNewProjectOpen(false), { ref: dialog });
  useDialog(dialog);
  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-bg/70 p-4" onClick={() => setNewProjectOpen(false)}>
      <form
        onSubmit={handleCreateProject}
        onClick={(e) => e.stopPropagation()}
        ref={dialog}
        role="dialog"
        aria-modal="true"
        tabIndex={-1}
        aria-labelledby="new-project-title"
        className="w-full max-w-md rounded-lg bg-surface p-6 space-y-4 outline-none"
      >
        <h3 id="new-project-title" className="t-section">
          New project
        </h3>
        <div>
          <label htmlFor="project-key" className="block t-meta mb-1">
            Key prefix (2–10 characters, e.g. DEV)
          </label>
          <input
            id="project-key"
            autoFocus
            required
            maxLength={10}
            value={projKey}
            onChange={(e) => setProjKey(e.target.value.toUpperCase())}
            placeholder="DEV"
            className="input w-full px-3 py-2 t-body"
          />
        </div>
        <div>
          <label htmlFor="project-name" className="block t-meta mb-1">
            Project name
          </label>
          <input
            id="project-name"
            required
            value={projName}
            onChange={(e) => setProjName(e.target.value)}
            placeholder="Core Engineering"
            className="input w-full px-3 py-2 t-body"
          />
        </div>
        <div>
          <label htmlFor="project-desc" className="block t-meta mb-1">
            Description (optional)
          </label>
          <input
            id="project-desc"
            value={projDesc}
            onChange={(e) => setProjDesc(e.target.value)}
            placeholder="Issues, bugs & sprints"
            className="input w-full px-3 py-2 t-body"
          />
        </div>
        {error && <ErrorLine text={error} />}
        <div className="flex justify-end gap-2 pt-2">
          <button type="button" onClick={() => setNewProjectOpen(false)} className="btn px-3 py-1.5 t-table cursor-pointer">
            Cancel
          </button>
          <button type="submit" disabled={busy} className="btn-primary px-4 py-1.5 t-table font-medium cursor-pointer disabled:cursor-default">
            Create project
          </button>
        </div>
      </form>
    </div>
  );
}
