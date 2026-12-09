import { memo } from 'react';
import { GitBranch, MessageSquare } from 'lucide-react';
import { getPriorityMeta, type Issue } from '../api';
import { DueBadge } from './DueBadge';
import { Glyph, isFaded, issueGlyph } from './Glyph';

// Cards carry their identifier under this type, so text dragged in from
// elsewhere is not taken for an issue.
export const ISSUE_DRAG_TYPE = 'application/x-velo-issue';

// What a card does, as one object that keeps its identity across renders, so
// a live event re-renders only the cards whose issue changed (gap 31).
export interface BoardCardActions {
  open: (identifier: string) => void;
  focus: (id: string) => void;
  keys: (e: React.KeyboardEvent, iss: Issue) => void;
  drop: (dragged: string, stateId: string, targetIdent: string) => void;
}

interface Props {
  iss: Issue;
  stateId: string;
  focused: boolean;
  today: string; // the local date, so the card re-renders when the day turns over
  actions: BoardCardActions;
}

export const BoardCard = memo(function BoardCard({ iss, stateId, focused, today, actions }: Props) {
  const prio = getPriorityMeta(iss.priority);
  const faded = isFaded(iss);
  return (
    <div
      data-issue-id={iss.id}
      role="button"
      tabIndex={0}
      aria-label={`${iss.identifier} ${iss.title}`}
      aria-keyshortcuts="Enter Space Shift+ArrowLeft Shift+ArrowRight"
      onFocus={() => actions.focus(iss.id)}
      onKeyDown={(e) => actions.keys(e, iss)}
      draggable
      onDragStart={(e) => {
        e.dataTransfer.setData(ISSUE_DRAG_TYPE, iss.identifier);
        e.dataTransfer.setData('text/plain', iss.identifier); // for drops outside Velo
      }}
      onDragOver={(e) => e.preventDefault()}
      onDrop={(e) => {
        e.preventDefault();
        e.stopPropagation();
        const ident = e.dataTransfer.getData(ISSUE_DRAG_TYPE);
        if (ident && ident !== iss.identifier) actions.drop(ident, stateId, iss.identifier);
      }}
      onClick={() => actions.open(iss.identifier)}
      className={`group p-3 rounded-lg cursor-pointer hover:bg-raised ${focused ? 'bg-raised' : 'bg-surface'}`}
    >
      <div className="t-meta mb-1">{iss.identifier}</div>
      <div className={`t-body mb-2 ${faded ? 'text-dim' : 'text-fg'}`}>{iss.title}</div>
      <div className="flex items-center gap-x-3 gap-y-1 flex-wrap t-meta">
        {issueGlyph(iss) === 'blocked' ? (
          <span title="Blocked by an unfinished issue" className="inline-flex items-center gap-1">
            <Glyph kind="blocked" />
            Blocked
          </span>
        ) : (
          <span className="inline-flex items-center gap-1">
            <Glyph kind={issueGlyph(iss)} />
            {iss.state_name}
          </span>
        )}
        {iss.priority > 0 && <span>{prio.short}</span>}
        {iss.labels.map((lb) => (
          <span
            key={lb.id}
            className={`px-1.5 rounded text-fg ${focused ? 'bg-surface' : 'bg-raised group-hover:bg-surface'}`}
          >
            {lb.name}
          </span>
        ))}
        {iss.sub_issue_count > 0 && (
          <span className="inline-flex items-center gap-1">
            <GitBranch className="w-3 h-3" />
            {iss.sub_issue_done_count}/{iss.sub_issue_count}
          </span>
        )}
        {iss.comment_count > 0 && (
          <span className="inline-flex items-center gap-1">
            <MessageSquare className="w-3 h-3" />
            {iss.comment_count}
          </span>
        )}
        <DueBadge issue={iss} today={today} />
        {iss.assignee_name && <span className="ml-auto">{iss.assignee_name}</span>}
      </div>
    </div>
  );
});
