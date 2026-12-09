import type { Issue } from '../api';
import { isOverdue } from '../due';
import { Glyph } from './Glyph';

// DueBadge shows an issue's due date as text (#5). Overdue is said in words,
// with the "waiting" glyph (it waits on someone), never by color.
// today, when given, is the date to compare with (a memoized board card gets it
// as a prop, so it re-renders when the day turns over).
export function DueBadge({ issue, today }: { issue: Pick<Issue, 'due_date' | 'state_category'>; today?: string }) {
  if (!issue.due_date) return null;
  const overdue = isOverdue(issue, today);
  return (
    <span
      aria-label={`Due ${issue.due_date}${overdue ? ', overdue' : ''}`}
      title={overdue ? 'Overdue' : 'Due date'}
      className={`inline-flex items-center gap-1 t-meta ${overdue ? 'text-fg' : ''}`}
    >
      {overdue && (
        <>
          <Glyph kind="waiting" />
          <span>Overdue</span>
          <span aria-hidden="true">·</span>
        </>
      )}
      {issue.due_date}
    </span>
  );
}
