import { useEffect, useRef, useState } from 'react';
import { X, Trash2, Plus, Edit2, Bell, BellOff } from 'lucide-react';
import {
  api,
  assignableUsers,
  describeActivity,
  Activity,
  Comment,
  Cycle,
  Issue,
  Label,
  LinkKind,
  PRIORITIES,
  User,
  WorkflowState,
} from '../api';
import { LiveEvent, touchesIssue } from '../live';
import { MarkdownEditor, MarkdownView, type ChecklistTarget } from './Markdown';
import { isOverdue } from '../due';
import { Glyph, stateGlyph } from './Glyph';
import { ErrorLine } from './ErrorLine';
import { useDialog } from './useDialog';
import { useEscape } from './useEscape';

export function IssueDrawer({
  issueRef,
  projectId,
  states,
  labels,
  cycles,
  users,
  onClose,
  onSelectIssueRef,
  currentUser,
  lastEvent,
}: {
  issueRef: string | null;
  projectId: string; // the project whose states, labels and cycles are given
  states: WorkflowState[];
  labels: Label[];
  cycles: Cycle[];
  users: User[];
  onClose: () => void;
  onSelectIssueRef: (ref: string) => void;
  currentUser: User;
  lastEvent: LiveEvent | null;
}) {
  const [issue, setIssue] = useState<Issue | null>(null);
  const panel = useRef<HTMLDivElement>(null);
  useEscape(onClose, { ignoreFields: true, enabled: !!issueRef, ref: panel });
  useDialog(panel, !!issueRef && !!issue);
  const [comments, setComments] = useState<Comment[]>([]);
  const [activities, setActivities] = useState<Activity[]>([]);
  const [watching, setWatching] = useState(false);
  const [editingTitle, setEditingTitle] = useState(false);
  // When title editing ends, the input goes away and focus falls to the page:
  // give it to the title button, so a keyboard user is not dropped at the top.
  // Focus the user moved elsewhere while the title saved stays there.
  const titleButton = useRef<HTMLButtonElement>(null);
  const wasEditingTitle = useRef(false);
  useEffect(() => {
    // The dialog may already have caught the dropped focus on its own frame.
    const at = document.activeElement;
    const lost = !at || at === document.body || at === panel.current;
    if (wasEditingTitle.current && !editingTitle && lost) titleButton.current?.focus();
    wasEditingTitle.current = editingTitle;
  }, [editingTitle]);
  const [titleDraft, setTitleDraft] = useState('');
  const [editingDesc, setEditingDesc] = useState(false);
  const [descDraft, setDescDraft] = useState('');
  // The due date being typed, saved on blur or Enter; null when not editing.
  // A date input fires a change per digit of the year (0002-, 0020-, ...),
  // so each change must not go to the server.
  const [dueDraft, setDueDraft] = useState<string | null>(null);
  const dueSending = useRef<string | null>(null); // the date a save is sending now
  const [startDraft, setStartDraft] = useState<string | null>(null);
  const startSending = useRef<string | null>(null);
  const [subTitle, setSubTitle] = useState('');
  const [commentBody, setCommentBody] = useState('');
  const [editingComment, setEditingComment] = useState<string | null>(null);
  const [linkKind, setLinkKind] = useState<LinkKind>('blocks');
  const [linkTarget, setLinkTarget] = useState('');
  const [linkError, setLinkError] = useState('');
  const [checklistError, setChecklistError] = useState('');
  const openRef = useRef(issueRef); // the issue open now, for replies that arrive late
  openRef.current = issueRef;
  const linkSeq = useRef(0); // the latest link request; an older reply is ignored
  // Why the last change made here was refused, shown as an alert at the top.
  const [writeError, setWriteError] = useState('');
  // A Save, Post, Add or Delete on its way: its button is disabled and a second
  // press does nothing, so it is never sent twice.
  const [sending, setSending] = useState(false);
  const sendingRef = useRef(false);
  const editingDescRef = useRef(editingDesc); // read by replies that arrive late
  editingDescRef.current = editingDesc;
  const [commentDraft, setCommentDraft] = useState('');
  // An issue from another project (opened from the palette or a link) is shown
  // with that project's states, labels and cycles, loaded here.
  type Meta = { projectId: string; states: WorkflowState[]; labels: Label[]; cycles: Cycle[] };
  const [other, setOther] = useState<Meta | null>(null);
  const otherKey = issue && projectId && issue.project_id !== projectId ? issue.project_key : '';
  // Loaded again for each issue opened, and when a project's states, labels
  // or cycles change (as App does for the current project).
  const [metaVersion, setMetaVersion] = useState(0);
  const [metaError, setMetaError] = useState(''); // why they could not be loaded
  const refreshSeq = useRef(0); // the latest live refresh; an older reply is ignored
  useEffect(() => {
    if (otherKey && lastEvent && /^(project|state|label|cycle)\./.test(lastEvent.type)) setMetaVersion((v) => v + 1);
  }, [lastEvent]); // only a new event should trigger a reload
  useEffect(() => {
    if (!otherKey) return;
    let current = true;
    api.getProjectBundle(otherKey).then(
      (b) => {
        if (!current) return;
        setOther({ projectId: b.project.id, states: b.states, labels: b.labels, cycles: b.cycles });
        setMetaError('');
      },
      (err) => current && setMetaError(`Could not load ${otherKey}'s states and labels: ${err instanceof Error ? err.message : String(err)}`)
    );
    return () => {
      current = false;
    };
  }, [otherKey, issueRef, metaVersion]);

  const loadDetail = async (ref: string) => {
    const open = openRef.current;
    const d = await api.getIssueDetail(ref);
    if (openRef.current !== open) return; // another issue was opened meanwhile
    setIssue(d.issue);
    setComments(d.comments);
    setActivities(d.activities);
    setWatching(d.watching ?? false);
    setTitleDraft(d.issue.title);
    if (!editingDescRef.current) setDescDraft(d.issue.description);
  };

  useEffect(() => {
    if (!issueRef) {
      setIssue(null);
      return;
    }
    setEditingTitle(false);
    setEditingDesc(false);
    setDueDraft(null);
    dueSending.current = null;
    setStartDraft(null);
    startSending.current = null;
    setChecklistError('');
    setLinkError(''); // an alert: it would be read out again on the next issue
    setMetaError('');
    setWriteError('');
    setLinkTarget('');
    void loadDetail(issueRef);
  }, [issueRef]);

  // Someone else changed this issue: refresh, but keep any text being edited here.
  useEffect(() => {
    if (!lastEvent || !issue || !touchesIssue(lastEvent, issue)) return;
    // The drawer still shows the previous issue while the next one loads.
    if (issue.identifier.toLowerCase() !== (issueRef ?? '').toLowerCase()) return;
    if (lastEvent.type === 'issue.deleted' && (lastEvent.payload as { id: string }).id === issue.id) {
      onClose();
      return;
    }
    const open = openRef.current;
    const seq = ++refreshSeq.current;
    void api.getIssueDetail(issue.identifier).then((d) => {
      if (openRef.current !== open) return; // another issue was opened meanwhile
      if (refreshSeq.current !== seq) return; // a newer refresh is on its way or done
      setIssue(d.issue);
      setComments(d.comments);
      setActivities(d.activities);
      setWatching(d.watching ?? false);
      if (!editingTitle) setTitleDraft(d.issue.title);
      if (!editingDescRef.current) setDescDraft(d.issue.description);
    }, () => {}); // a failed refresh keeps what is shown; the next event tries again
  }, [lastEvent]); // only a new event should trigger a refresh

  if (!issueRef || !issue) return null;

  // Until another project's lists arrive, show only what the issue itself says.
  const meta: Omit<Meta, 'projectId'> = !otherKey
    ? { states, labels, cycles }
    : other?.projectId === issue.project_id
      ? other
      : {
          states: [
            { id: issue.state_id, project_id: issue.project_id, name: issue.state_name, category: issue.state_category, color: issue.state_color, position: 0 },
          ],
          labels: issue.labels,
          cycles: issue.cycle_id ? [{ id: issue.cycle_id, name: issue.cycle_name ?? '' } as Cycle] : [],
        };

  // The draft stays in the field until the save is done, and stays there if
  // it fails, so the date typed is neither replaced by the old one meanwhile
  // nor lost.
  const saveDate = async (key: 'start_date' | 'due_date') => {
    const [d, setDraft, sending] =
      key === 'due_date' ? [dueDraft, setDueDraft, dueSending] : [startDraft, setStartDraft, startSending];
    if (d === null) return;
    if (d === (issue[key] ?? '')) {
      setDraft(null);
      return;
    }
    if (sending.current === d) return; // Enter, then blur: already on its way
    const ref = openRef.current;
    sending.current = d;
    setWriteError(''); // cleared first, so the same refusal again is announced again
    try {
      await patchField({ [key]: d });
    } catch (err) {
      if (openRef.current === ref) setWriteError(err instanceof Error ? err.message : String(err));
      return;
    } finally {
      if (sending.current === d) sending.current = null;
    }
    if (openRef.current === ref) setDraft((cur) => (cur === d ? null : cur));
  };
  const saveDue = () => saveDate('due_date');
  const saveStart = () => saveDate('start_date');

  // report runs a change and shows why the server refused it, unless another
  // issue was opened meanwhile. It says whether the change went through.
  const report = async (send: () => Promise<unknown>) => {
    const ref = openRef.current;
    setWriteError('');
    try {
      await send();
      return true;
    } catch (err) {
      if (openRef.current === ref) setWriteError(err instanceof Error ? err.message : String(err));
      return false;
    }
  };
  // submitOnce is report for a submit: one at a time.
  const submitOnce = async (send: () => Promise<unknown>) => {
    if (sendingRef.current) return false;
    sendingRef.current = true;
    setSending(true);
    try {
      return await report(send);
    } finally {
      sendingRef.current = false;
      setSending(false);
    }
  };

  // A reply for an issue that is no longer open is dropped: a blur-save of
  // the due date can answer after another issue was opened (as in checkItem).
  const patchField = async (patch: Record<string, unknown>) => {
    const ref = openRef.current;
    const updated = await api.updateIssue(issue.identifier, patch);
    if (openRef.current !== ref) return;
    setIssue(updated);
    const d = await api.getIssueDetail(updated.identifier);
    if (openRef.current !== ref) return;
    setActivities(d.activities);
    setWatching(d.watching ?? false); // assigning yourself makes you watch
  };

  // The server flips the item on its own copy, so a concurrent edit is kept.
  // The item may be gone or changed on the server by now: then show why and
  // reload, so the boxes match the server again. A reply for an issue that is
  // no longer open is ignored.
  const checkItem = async (target: ChecklistTarget) => {
    const ref = issueRef;
    setChecklistError('');
    try {
      const updated = await api.checkItem(issue.identifier, target);
      if (openRef.current !== ref) return;
      setIssue(updated);
      if (!editingDescRef.current) setDescDraft(updated.description); // keep what is being typed
      const d = await api.getIssueDetail(updated.identifier);
      if (openRef.current === ref) setActivities(d.activities);
    } catch (err) {
      if (openRef.current !== ref) return;
      setChecklistError(err instanceof Error ? err.message : String(err));
      void loadDetail(issue.identifier);
    }
  };

  const toggleLabel = async (labelId: string) => {
    const current = issue.labels.map((l) => l.id);
    const next = current.includes(labelId)
      ? current.filter((id) => id !== labelId)
      : [...current, labelId];
    await report(() => patchField({ label_ids: next }));
  };

  const handleAddSubIssue = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!subTitle.trim()) return;
    await submitOnce(async () => {
      const ref = openRef.current;
      await api.createIssue({
        project_ref: issue.project_key,
        parent_ref: issue.identifier,
        title: subTitle.trim(),
      });
      if (openRef.current === ref) setSubTitle('');
      await loadDetail(issue.identifier);
    });
  };

  const handleAddComment = async () => {
    if (!commentBody.trim()) return;
    await submitOnce(async () => {
      const ref = openRef.current;
      await api.addComment(issue.identifier, commentBody);
      if (openRef.current === ref) setCommentBody(''); // not a draft typed on the next issue
      await loadDetail(issue.identifier);
    });
  };

  const handleLink = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!linkTarget.trim()) return;
    const ref = issueRef;
    const seq = ++linkSeq.current;
    // A reply for an issue no longer open, or for a link request since
    // replaced by a newer one, is ignored: its alert would be read out wrongly.
    const current = () => openRef.current === ref && linkSeq.current === seq;
    setLinkError('');
    try {
      const updated = await api.linkIssues(issue.identifier, linkKind, linkTarget.trim().toUpperCase());
      if (!current()) return;
      setIssue(updated);
      setLinkTarget('');
    } catch (err) {
      if (!current()) return;
      setLinkError(err instanceof Error ? err.message : String(err));
    }
  };

  const handleUnlink = async (target: string) => {
    await report(async () => setIssue(await api.unlinkIssues(issue.identifier, target)));
  };

  const saveComment = async (id: string) => {
    await submitOnce(async () => {
      const updated = await api.updateComment(id, commentDraft);
      setComments((prev) => prev.map((c) => (c.id === id ? updated : c)));
      setEditingComment(null);
    });
  };

  const removeComment = async (id: string) => {
    if (!confirm('Delete this comment?')) return;
    await report(async () => {
      await api.deleteComment(id);
      setComments((prev) => prev.filter((c) => c.id !== id));
    });
  };

  const handleDelete = async () => {
    if (!confirm(`Delete ${issue.identifier}?`)) return;
    const ref = openRef.current;
    // A delete that goes through after another issue was opened must not close that one.
    if ((await submitOnce(() => api.deleteIssue(issue.identifier))) && openRef.current === ref) onClose();
  };

  const field = 'input w-full px-2 py-1 t-table';
  const sectionTitle = 'text-[14px] leading-[22px] font-medium text-strong';
  const overdue = isOverdue(issue);

  return (
    <div className="fixed inset-0 z-40 flex justify-end bg-bg/70" onClick={onClose}>
      <div
        ref={panel}
        role="dialog"
        aria-modal="true"
        aria-label={`${issue.identifier} ${issue.title}`}
        tabIndex={-1}
        className="w-full max-w-3xl m-2 rounded-lg bg-surface flex flex-col overflow-hidden outline-none"
        onClick={(e) => e.stopPropagation()}
      >
        {/* Header */}
        <div className="flex items-center justify-between gap-4 px-6 py-3 border-b border-line">
          <div className="flex items-center gap-3 t-meta">
            <span>{issue.identifier}</span>
            {issue.parent_identifier && (
              <button
                onClick={() => onSelectIssueRef(issue.parent_identifier!)}
                className="btn px-1 underline underline-offset-2 cursor-pointer"
              >
                Parent: {issue.parent_identifier}
              </button>
            )}
          </div>
          <div className="flex items-center gap-2">
            <button
              onClick={() => void report(async () => setWatching((await api.setWatching(issue.identifier, !watching)).watching))}
              aria-label={watching ? 'Unwatch' : 'Watch'}
              title={watching ? 'Stop notifications about this issue' : 'Get notified of comments, state and assignee changes'}
              className="btn flex items-center gap-1 px-2 py-1 t-table text-muted cursor-pointer"
            >
              {watching ? <BellOff className="w-3.5 h-3.5" aria-hidden /> : <Bell className="w-3.5 h-3.5" aria-hidden />}
              {watching ? 'Unwatch' : 'Watch'}
            </button>
            <button onClick={handleDelete} disabled={sending} className="btn px-2 py-1 t-table cursor-pointer disabled:cursor-default">
              Delete issue
            </button>
            <button onClick={onClose} aria-label="Close" title="Close" className="btn p-1 text-muted cursor-pointer">
              <X className="w-4 h-4" />
            </button>
          </div>
        </div>

        {/* Body */}
        {(writeError || metaError) && (
          <div className="px-6">
            {writeError && <ErrorLine text={writeError} />}
            {metaError && <ErrorLine text={metaError} />}
          </div>
        )}
        <div className="flex-1 overflow-y-auto px-6 py-6 space-y-8">
          {/* Title */}
          <div>
            {editingTitle ? (
              <div className="flex items-center gap-2">
                <input
                  autoFocus
                  aria-label="Title"
                  value={titleDraft}
                  onChange={(e) => setTitleDraft(e.target.value)}
                  onKeyDown={(e) => {
                    if (e.key === 'Enter') {
                      void submitOnce(() => patchField({ title: titleDraft })).then((ok) => ok && setEditingTitle(false));
                    } else if (e.key === 'Escape') {
                      setTitleDraft(issue.title);
                      setEditingTitle(false);
                    }
                  }}
                  className="input flex-1 px-2 py-1 t-section"
                />
                <button
                  onClick={() => void submitOnce(() => patchField({ title: titleDraft })).then((ok) => ok && setEditingTitle(false))}
                  disabled={sending}
                  className="btn-primary px-3 py-2 t-table cursor-pointer disabled:cursor-default"
                >
                  Save title
                </button>
              </div>
            ) : (
              <h2 className="t-section">
                <button
                  ref={titleButton}
                  onClick={() => setEditingTitle(true)}
                  aria-label={`Edit title: ${issue.title}`}
                  className="w-full text-left cursor-pointer rounded hover:bg-raised flex items-center gap-2 group"
                >
                  <span>{issue.title}</span>
                  <Edit2 aria-hidden="true" className="w-3.5 h-3.5 text-muted opacity-0 group-hover:opacity-100 group-focus-visible:opacity-100" />
                </button>
              </h2>
            )}
          </div>

          {/* Fields */}
          <div className="grid grid-cols-[96px_1fr] sm:grid-cols-[96px_1fr_96px_1fr] gap-x-4 gap-y-2 items-center text-[13px]">
            <span className="t-meta">Status</span>
            <div className="flex items-center gap-2">
              <Glyph kind={stateGlyph(issue.state_category, issue.state_name)} />
              <select
                aria-label="Status"
                value={issue.state_id}
                onChange={(e) => void report(() => patchField({ state_id: e.target.value }))}
                className={field}
              >
                {meta.states.map((s) => (
                  <option key={s.id} value={s.id}>
                    {s.name}
                  </option>
                ))}
              </select>
            </div>

            <span className="t-meta">Priority</span>
            <select
              aria-label="Priority"
              value={issue.priority}
              onChange={(e) => void report(() => patchField({ priority: Number(e.target.value) }))}
              className={field}
            >
              {PRIORITIES.map((p) => (
                <option key={p.value} value={p.value}>
                  {p.label}
                </option>
              ))}
            </select>

            <span className="t-meta">Assignee</span>
            <select
              aria-label="Assignee"
              value={issue.assignee_id ?? ''}
              onChange={(e) => void report(() => patchField({ assignee_id: e.target.value }))}
              className={field}
            >
              <option value="">Unassigned</option>
              {assignableUsers(users, issue.assignee_id).map((u) => (
                <option key={u.id} value={u.id}>
                  {u.name}
                </option>
              ))}
            </select>

            <span className="t-meta">Cycle</span>
            <select
              aria-label="Cycle"
              value={issue.cycle_id ?? ''}
              onChange={(e) => void report(() => patchField({ cycle_id: e.target.value }))}
              className={field}
            >
              <option value="">No cycle</option>
              {meta.cycles.map((c) => (
                <option key={c.id} value={c.id}>
                  {c.name}
                </option>
              ))}
            </select>

            <label htmlFor="issue-start-date" className="t-meta">
              Start date
            </label>
            <input
              id="issue-start-date"
              type="date"
              value={startDraft ?? issue.start_date ?? ''}
              max={issue.due_date || undefined}
              onChange={(e) => setStartDraft(e.target.value)}
              onBlur={() => void saveStart()}
              onKeyDown={(e) => {
                if (e.key === 'Enter') {
                  e.preventDefault();
                  void saveStart();
                }
              }}
              className={field}
            />

            <label htmlFor="issue-due-date" className="t-meta">
              Due date
            </label>
            <div className="flex items-center gap-2">
              <input
                id="issue-due-date"
                type="date"
                value={dueDraft ?? issue.due_date ?? ''}
                min={issue.start_date || undefined}
                onChange={(e) => setDueDraft(e.target.value)}
                onBlur={() => void saveDue()}
                onKeyDown={(e) => {
                  if (e.key === 'Enter') {
                    e.preventDefault();
                    void saveDue();
                  }
                }}
                aria-describedby={overdue ? 'issue-due-overdue' : undefined}
                className={field}
              />
              {overdue && (
                <span id="issue-due-overdue" className="flex items-center gap-1 shrink-0 text-fg">
                  <Glyph kind="waiting" />
                  Overdue
                </span>
              )}
            </div>
          </div>

          {/* Labels */}
          <div className="flex flex-wrap items-center gap-2">
            <span className="t-meta mr-2">Labels</span>
            {meta.labels.map((lb) => {
              const active = issue.labels.some((x) => x.id === lb.id);
              return (
                <button
                  key={lb.id}
                  aria-pressed={active}
                  onClick={() => void toggleLabel(lb.id)}
                  className={`flex items-center gap-1 px-2 rounded t-table cursor-pointer ${
                    active ? 'bg-raised text-fg' : 'text-muted hover:bg-raised'
                  }`}
                >
                  {active && <Glyph kind="done" />}
                  {lb.name}
                </button>
              );
            })}
          </div>

          {/* Description */}
          <div>
            <div className="flex items-center justify-between mb-2">
              <span className={sectionTitle}>Description</span>
              {!editingDesc && (
                <button
                  onClick={() => {
                    setChecklistError(''); // about the text being edited now; it would come back after Save
                    setEditingDesc(true);
                  }}
                  className="btn px-2 py-1 t-table cursor-pointer"
                >
                  Edit Markdown
                </button>
              )}
            </div>
            {editingDesc ? (
              <div className="space-y-2">
                <MarkdownEditor
                  value={descDraft}
                  onChange={setDescDraft}
                  rows={7}
                  issueId={issue.id}
                  onSubmitShortcut={() => {
                    void submitOnce(() => patchField({ description: descDraft })).then((ok) => ok && setEditingDesc(false));
                  }}
                />
                <div className="flex justify-end gap-2">
                  <button
                    onClick={() => {
                      setDescDraft(issue.description);
                      setEditingDesc(false);
                    }}
                    className="btn px-3 py-1 t-table cursor-pointer"
                  >
                    Cancel
                  </button>
                  <button
                    onClick={() =>
                      void submitOnce(() => patchField({ description: descDraft })).then((ok) => ok && setEditingDesc(false))
                    }
                    disabled={sending}
                    className="btn-primary px-3 py-1 t-table cursor-pointer disabled:cursor-default"
                  >
                    Save description
                  </button>
                </div>
              </div>
            ) : (
              <div>
                <MarkdownView
                  content={issue.description}
                  onToggleChecklist={(_, target) => void checkItem(target)}
                />
                {checklistError && <ErrorLine text={checklistError} />}
              </div>
            )}
          </div>

          {/* Sub-issues */}
          <div>
            <div className="mb-2">
              <span className={sectionTitle}>
                Sub-issues ({issue.sub_issue_done_count}/{issue.sub_issue_count})
              </span>
            </div>
            {issue.sub_issues && issue.sub_issues.length > 0 && (
              <div className="mb-2 divide-y divide-line">
                {issue.sub_issues.map((sub) => {
                  const done = sub.state_category === 'completed' || sub.state_category === 'canceled';
                  return (
                    <button
                      key={sub.id}
                      onClick={() => onSelectIssueRef(sub.identifier)}
                      className={`w-full flex items-center justify-between gap-2 px-2 py-2 text-left t-table hover:bg-raised cursor-pointer ${
                        done ? 'text-dim' : 'text-fg'
                      }`}
                    >
                      <div className="flex items-center gap-2 min-w-0">
                        <Glyph kind={stateGlyph(sub.state_category, sub.state_name)} />
                        <span className="t-meta shrink-0">{sub.identifier}</span>
                        <span className={done ? 'line-through truncate' : 'truncate'}>{sub.title}</span>
                      </div>
                      <span className="t-meta shrink-0">{sub.state_name}</span>
                    </button>
                  );
                })}
              </div>
            )}
            <form onSubmit={handleAddSubIssue} className="flex items-center gap-2">
              <input
                type="text"
                value={subTitle}
                onChange={(e) => setSubTitle(e.target.value)}
                placeholder="Add a sub-issue..."
                className="input flex-1 px-3 py-1 t-table"
              />
              <button type="submit" disabled={sending} className="btn flex items-center gap-1 px-2 py-1 t-table cursor-pointer disabled:cursor-default">
                <Plus className="w-3.5 h-3.5" /> Add
              </button>
            </form>
          </div>

          {/* Links */}
          <div>
            <div className="flex items-center gap-3 mb-2">
              <span className={sectionTitle}>Links</span>
              {issue.blocked_by_count > 0 && (
                <span className="flex items-center gap-1 t-meta">
                  <Glyph kind="blocked" />
                  blocked
                </span>
              )}
            </div>
            {issue.links && issue.links.length > 0 && (
              <div className="mb-2 divide-y divide-line">
                {issue.links.map((l) => (
                  <div key={l.kind + l.issue.id} className="flex items-center justify-between gap-2 px-2 py-2 t-table">
                    <button
                      onClick={() => onSelectIssueRef(l.issue.identifier)}
                      className="flex items-center gap-2 min-w-0 text-left hover:underline cursor-pointer"
                    >
                      <span className="t-meta shrink-0">{LINK_LABELS[l.kind]}</span>
                      <span className="t-meta shrink-0">{l.issue.identifier}</span>
                      <span className={`truncate ${l.issue.state_category === 'completed' || l.issue.state_category === 'canceled' ? 'text-dim' : 'text-fg'}`}>{l.issue.title}</span>
                      <span className="t-meta shrink-0 inline-flex items-center gap-1">
                        <Glyph kind={stateGlyph(l.issue.state_category, l.issue.state_name)} />
                        {l.issue.state_name}
                      </span>
                    </button>
                    <button
                      title="Remove link"
                      aria-label="Remove link"
                      onClick={() => void handleUnlink(l.issue.identifier)}
                      className="btn p-1 text-muted shrink-0 cursor-pointer"
                    >
                      <X className="w-3.5 h-3.5" />
                    </button>
                  </div>
                ))}
              </div>
            )}
            <form onSubmit={handleLink} className="flex items-center gap-2">
              <select
                aria-label="Link kind"
                value={linkKind}
                onChange={(e) => setLinkKind(e.target.value as LinkKind)}
                className="input px-2 py-1 t-table"
              >
                {(Object.keys(LINK_LABELS) as LinkKind[]).map((k) => (
                  <option key={k} value={k}>
                    {LINK_LABELS[k]}
                  </option>
                ))}
              </select>
              <input
                type="text"
                value={linkTarget}
                onChange={(e) => setLinkTarget(e.target.value)}
                placeholder={`${issue.project_key}-…`}
                className="input w-28 px-3 py-1 t-table"
              />
              <button type="submit" className="btn flex items-center gap-1 px-2 py-1 t-table cursor-pointer">
                <Plus className="w-3.5 h-3.5" /> Link
              </button>
            </form>
            {linkError && <ErrorLine text={linkError} />}
          </div>

          {/* Activity */}
          {activities.length > 0 && (
            <div>
              <div className={`${sectionTitle} mb-2`}>Activity</div>
              <div className="space-y-1 t-meta">
                {activities.map((ac) => (
                  <div key={ac.id} className="flex items-center justify-between gap-2">
                    <span>
                      <span className="text-fg">{ac.actor_name}</span>
                      {ac.via && <ViaBadge via={ac.via} />} {describeActivity(ac)}
                    </span>
                    <span className="shrink-0">{new Date(ac.created_at).toLocaleString()}</span>
                  </div>
                ))}
              </div>
            </div>
          )}

          {/* Comments */}
          <div>
            <div className={`${sectionTitle} mb-3`}>Comments ({comments.length})</div>
            <div className="mb-6 divide-y divide-line">
              {comments.map((cm) => (
                // rounded-xl: no visual effect without a background; tests find a comment by it.
                <div key={cm.id} className="rounded-xl py-4 first:pt-0">
                  <div className="flex items-center justify-between gap-2 mb-1">
                    <span className="flex items-center gap-2">
                      <span className="text-[13px] leading-5 font-medium text-fg">
                        {cm.author_name}
                        {cm.via && <ViaBadge via={cm.via} />}
                      </span>
                      <span className="t-meta">
                        {new Date(cm.created_at).toLocaleString()}
                        {cm.updated_at !== cm.created_at && (
                          <>
                            {' '}
                            <span title={new Date(cm.updated_at).toLocaleString()}>(edited)</span>
                          </>
                        )}
                      </span>
                    </span>
                    {(cm.author_id === currentUser.id || currentUser.role === 'admin') && editingComment !== cm.id && (
                      <span className="flex items-center gap-1 text-muted">
                        <button
                          title="Edit comment"
                          aria-label="Edit comment"
                          onClick={() => {
                            setEditingComment(cm.id);
                            setCommentDraft(cm.body);
                          }}
                          className="btn p-1 cursor-pointer"
                        >
                          <Edit2 className="w-3 h-3" />
                        </button>
                        <button
                          title="Delete comment"
                          aria-label="Delete comment"
                          onClick={() => void removeComment(cm.id)}
                          className="btn p-1 cursor-pointer"
                        >
                          <Trash2 className="w-3 h-3" />
                        </button>
                      </span>
                    )}
                  </div>
                  {editingComment === cm.id ? (
                    <div className="space-y-2">
                      <MarkdownEditor
                        value={commentDraft}
                        onChange={setCommentDraft}
                        rows={3}
                        issueId={issue.id}
                        onSubmitShortcut={() => void saveComment(cm.id)}
                      />
                      <div className="flex justify-end gap-2">
                        <button onClick={() => setEditingComment(null)} className="btn px-3 py-1 t-table cursor-pointer">
                          Cancel
                        </button>
                        <button
                          onClick={() => void saveComment(cm.id)}
                          disabled={!commentDraft.trim() || sending}
                          className="btn-primary px-3 py-1 t-table cursor-pointer disabled:cursor-default"
                        >
                          Save
                        </button>
                      </div>
                    </div>
                  ) : (
                    <MarkdownView content={cm.body} />
                  )}
                </div>
              ))}
            </div>

            <div className="space-y-2">
              <MarkdownEditor
                value={commentBody}
                onChange={setCommentBody}
                rows={3}
                issueId={issue.id}
                placeholder="Leave a comment... (Ctrl+Enter to post, Ctrl+V to paste image)"
                onSubmitShortcut={() => void handleAddComment()}
              />
              <div className="flex justify-end">
                <button
                  onClick={() => void handleAddComment()}
                  disabled={!commentBody.trim() || sending}
                  className="btn-primary px-3 py-1 t-table cursor-pointer disabled:cursor-default"
                >
                  Post comment
                </button>
              </div>
            </div>
          </div>
        </div>
      </div>
    </div>
  );
}

// ViaBadge marks a comment or change made through an API token, such as a coding agent.
function ViaBadge({ via }: { via: string }) {
  return (
    <span title={`Made through the API token "${via}"`} className="ml-2 px-1 rounded bg-raised t-meta font-normal">
      via {via}
    </span>
  );
}

const LINK_LABELS: Record<LinkKind, string> = {
  blocks: 'blocks',
  blocked_by: 'blocked by',
  relates: 'relates to',
  duplicates: 'duplicates',
  duplicated_by: 'duplicated by',
};
