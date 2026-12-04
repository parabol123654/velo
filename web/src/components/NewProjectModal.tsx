import React from 'react';

// The Create Project modal. Its drafts live in App, so Cancel keeps them.
export function NewProjectModal({
  projKey,
  setProjKey,
  projName,
  setProjName,
  projDesc,
  setProjDesc,
  handleCreateProject,
  setNewProjectOpen,
}: {
  projKey: string;
  setProjKey: (v: string) => void;
  projName: string;
  setProjName: (v: string) => void;
  projDesc: string;
  setProjDesc: (v: string) => void;
  handleCreateProject: (e: React.FormEvent) => void;
  setNewProjectOpen: (open: boolean) => void;
}) {
  return (
    <div
      className="fixed inset-0 z-50 flex items-center justify-center bg-black/50 backdrop-blur-xs p-4"
      onClick={() => setNewProjectOpen(false)}
    >
      <form
        onSubmit={handleCreateProject}
        onClick={(e) => e.stopPropagation()}
        className="w-full max-w-md rounded-2xl border border-zinc-200 dark:border-zinc-800 bg-white dark:bg-zinc-900 p-6 shadow-2xl space-y-4"
      >
        <h3 className="text-base font-semibold">Create Project</h3>
        <div>
          <label className="block text-xs text-zinc-400 mb-1">Key Prefix (2–10 chars, e.g. DEV)</label>
          <input
            autoFocus
            required
            maxLength={10}
            value={projKey}
            onChange={(e) => setProjKey(e.target.value.toUpperCase())}
            placeholder="DEV"
            className="w-full px-3 py-2 rounded-lg text-sm font-mono border border-zinc-300 dark:border-zinc-700 bg-transparent"
          />
        </div>
        <div>
          <label className="block text-xs text-zinc-400 mb-1">Project Name</label>
          <input
            required
            value={projName}
            onChange={(e) => setProjName(e.target.value)}
            placeholder="Core Engineering"
            className="w-full px-3 py-2 rounded-lg text-sm border border-zinc-300 dark:border-zinc-700 bg-transparent"
          />
        </div>
        <div>
          <label className="block text-xs text-zinc-400 mb-1">Description (optional)</label>
          <input
            value={projDesc}
            onChange={(e) => setProjDesc(e.target.value)}
            placeholder="Issues, bugs & sprints"
            className="w-full px-3 py-2 rounded-lg text-sm border border-zinc-300 dark:border-zinc-700 bg-transparent"
          />
        </div>
        <div className="flex justify-end gap-2 pt-2">
          <button
            type="button"
            onClick={() => setNewProjectOpen(false)}
            className="px-3 py-1.5 rounded-lg text-xs text-zinc-500 cursor-pointer"
          >
            Cancel
          </button>
          <button
            type="submit"
            className="px-4 py-1.5 rounded-lg bg-indigo-600 hover:bg-indigo-500 text-white text-xs font-medium cursor-pointer"
          >
            Create Project
          </button>
        </div>
      </form>
    </div>
  );
}
