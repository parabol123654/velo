import { CalendarDays } from 'lucide-react';
import type { Issue } from '../api';
import { isOverdue } from '../due';

// DueBadge shows an issue's due date, in red when it is overdue (#5).
export function DueBadge({ issue }: { issue: Pick<Issue, 'due_date' | 'state_category'> }) {
  if (!issue.due_date) return null;
  const overdue = isOverdue(issue);
  return (
    <span
      aria-label={`Due ${issue.due_date}${overdue ? ', overdue' : ''}`}
      title={overdue ? 'Overdue' : 'Due date'}
      className={`inline-flex items-center gap-0.5 text-[10px] ${overdue ? 'text-rose-500 font-medium' : 'text-zinc-400'}`}
    >
      <CalendarDays className="w-3 h-3" />
      {issue.due_date}
    </span>
  );
}
