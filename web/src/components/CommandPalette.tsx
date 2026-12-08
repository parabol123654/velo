import { useEffect, useRef, useState } from 'react';
import { Search, Plus, LayoutGrid, List, Settings, SunMoon } from 'lucide-react';
import { api, Issue } from '../api';
import { Glyph, isFaded, issueGlyph } from './Glyph';
import { useDialog } from './useDialog';
import { useEscape } from './useEscape';

export function CommandPalette({
  open,
  onClose,
  onSelectIssue,
  onNewIssue,
  onChangeView,
  onToggleTheme,
  onOpenSettings,
}: {
  open: boolean;
  onClose: () => void;
  onSelectIssue: (issue: Issue) => void;
  onNewIssue: () => void;
  onChangeView: (v: 'board' | 'list' | 'backlog' | 'cycles') => void;
  onToggleTheme: () => void;
  onOpenSettings: () => void;
}) {
  const dialog = useRef<HTMLDivElement>(null);
  useDialog(dialog, open);
  // Escape anywhere in the palette (a result button too) closes it, not a
  // dialog under it.
  useEscape(onClose, { enabled: open, ref: dialog });
  const [query, setQuery] = useState('');
  const [results, setResults] = useState<Issue[]>([]);
  // A query syntax error from the server (e.g. an unknown filter key), shown instead of "no results".
  const [searchError, setSearchError] = useState('');
  const [selectedIdx, setSelectedIdx] = useState(0);

  useEffect(() => {
    if (!open) {
      setQuery('');
      setResults([]);
      setSelectedIdx(0);
      return;
    }
  }, [open]);

  useEffect(() => {
    if (!open) return;
    const q = query.trim();
    if (!q) {
      setResults([]);
      setSearchError('');
      setSelectedIdx(0);
      return;
    }
    // A reply to an earlier query, arriving after a newer one was typed, is dropped.
    let current = true;
    const timer = setTimeout(() => {
      api
        .searchIssues(q)
        .then((res) => {
          if (!current) return;
          setResults(res);
          setSearchError('');
          setSelectedIdx(0);
        })
        .catch((e: Error) => {
          if (!current) return;
          setResults([]);
          setSearchError(e.message.replace(/^validation error: /, ''));
        });
    }, 80);
    return () => {
      current = false;
      clearTimeout(timer);
    };
  }, [query, open]);

  if (!open) return null;

  const quickActions = [
    {
      label: 'Create new issue',
      shortcut: 'C',
      icon: Plus,
      run: () => {
        onClose();
        onNewIssue();
      },
    },
    {
      label: 'Switch to kanban board',
      icon: LayoutGrid,
      run: () => {
        onClose();
        onChangeView('board');
      },
    },
    {
      label: 'Switch to issue list',
      icon: List,
      run: () => {
        onClose();
        onChangeView('list');
      },
    },
    {
      label: 'Settings, API tokens & MCP config',
      icon: Settings,
      run: () => {
        onClose();
        onOpenSettings();
      },
    },
    {
      label: 'Next theme (system → light → dark)',
      icon: SunMoon,
      run: () => {
        onClose();
        onToggleTheme();
      },
    },
  ];

  const showingIssues = query.trim().length > 0;
  const totalItems = showingIssues ? results.length : quickActions.length;

  const rowClass = (selected: boolean) =>
    `w-full flex items-center justify-between gap-3 px-3 py-2 rounded text-left t-table cursor-pointer ${
      selected ? 'bg-raised text-strong' : 'text-fg hover:bg-raised'
    }`;

  return (
    <div className="fixed inset-0 z-50 flex items-start justify-center pt-20 bg-bg/70 p-4" onClick={onClose}>
      <div
        ref={dialog}
        role="dialog"
        aria-modal="true"
        aria-label="Command palette"
        tabIndex={-1}
        className="w-full max-w-xl rounded-lg bg-surface overflow-hidden outline-none"
        onClick={(e) => e.stopPropagation()}
      >
        <div className="flex items-center gap-3 px-4 py-3 border-b border-line">
          <Search className="w-4 h-4 text-muted shrink-0" aria-hidden />
          <input
            autoFocus
            type="text"
            aria-label="Search issues or run a command"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === 'Escape') {
                e.preventDefault(); // the palette closes, not the dialog under it
                onClose();
              } else if (e.key === 'ArrowDown' && totalItems > 0) {
                e.preventDefault();
                setSelectedIdx((i) => (i + 1) % totalItems);
              } else if (e.key === 'ArrowUp' && totalItems > 0) {
                e.preventDefault();
                setSelectedIdx((i) => (i - 1 + totalItems) % totalItems);
              } else if (e.key === 'Enter' && totalItems > 0) {
                e.preventDefault();
                if (showingIssues) {
                  const chosen = results[selectedIdx];
                  if (chosen) {
                    onClose();
                    onSelectIssue(chosen);
                  }
                } else {
                  quickActions[selectedIdx]?.run();
                }
              }
            }}
            placeholder="Search issues (e.g. DEV-1, bug) or run a command"
            className="input w-full px-3 py-2 text-[14px] leading-[22px]"
          />
          <span className="t-meta shrink-0">Esc to close</span>
        </div>

        {/* Always present, so a screen reader reads a search error when it
            appears; the visible copy below is hidden from it, not read twice. */}
        <div role="status" className="sr-only">
          {showingIssues ? searchError : ''}
        </div>
        <div className="max-h-80 overflow-y-auto p-2">
          {showingIssues ? (
            searchError ? (
              <div aria-hidden className="py-6 px-4 flex items-center justify-center gap-2 t-table text-fg">
                <Glyph kind="stopped" />
                <span>{searchError}</span>
              </div>
            ) : results.length === 0 ? (
              <div className="py-8 text-center t-meta">No matching issues found.</div>
            ) : (
              results.map((iss, idx) => (
                <button
                  key={iss.id}
                  onClick={() => {
                    onClose();
                    onSelectIssue(iss);
                  }}
                  className={rowClass(idx === selectedIdx)}
                >
                  <div className={`flex items-center gap-2 min-w-0 ${isFaded(iss) ? 'text-dim' : ''}`}>
                    <span className="t-meta shrink-0">{iss.identifier}</span>
                    <span className="truncate">{iss.title}</span>
                  </div>
                  <div className={`flex items-center gap-2 shrink-0 t-meta ${isFaded(iss) ? 'text-dim' : ''}`}>
                    <Glyph kind={issueGlyph(iss)} />
                    <span>{iss.state_name}</span>
                  </div>
                </button>
              ))
            )
          ) : (
            quickActions.map((act, idx) => {
              const Icon = act.icon;
              return (
                <button key={act.label} onClick={act.run} className={rowClass(idx === selectedIdx)}>
                  <div className="flex items-center gap-2">
                    <Icon className="w-4 h-4 text-muted" aria-hidden />
                    <span>{act.label}</span>
                  </div>
                  {act.shortcut && <span className="t-meta">{act.shortcut}</span>}
                </button>
              );
            })
          )}
        </div>
      </div>
    </div>
  );
}
