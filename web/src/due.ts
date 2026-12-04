// Due dates (#5) are calendar dates, YYYY-MM-DD, with no time zone.
import type { Issue } from './api';

// localToday is the browser's local date, the day a person reads as "today".
export function localToday(now: Date = new Date()): string {
  const p = (n: number) => String(n).padStart(2, '0');
  return `${now.getFullYear()}-${p(now.getMonth() + 1)}-${p(now.getDate())}`;
}

// An issue is overdue when its due date is before today and it is not done.
// YYYY-MM-DD strings compare in date order.
export function isOverdue(
  it: Pick<Issue, 'due_date' | 'state_category'>,
  today: string = localToday()
): boolean {
  return !!it.due_date && it.due_date < today && it.state_category !== 'completed' && it.state_category !== 'canceled';
}
