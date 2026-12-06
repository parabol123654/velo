import { CheckCheck } from 'lucide-react';
import type { Notification } from '../api';

const verbs: Record<string, string> = {
  comment: 'commented on',
  state: 'changed the state of',
  assigned: 'changed the assignee of',
};

// The Inbox (#7): your notifications, newest first. Opening one opens its
// issue and marks it read.
export function InboxView({
  notifications,
  unreadCount,
  onOpen,
  onMarkAllRead,
}: {
  notifications: Notification[];
  unreadCount: number;
  onOpen: (n: Notification) => void | Promise<void>;
  onMarkAllRead: () => void;
}) {
  return (
    <div className="flex-1 flex flex-col min-h-0">
      <header className="h-13 shrink-0 px-6 border-b border-zinc-200 dark:border-zinc-800/80 flex items-center justify-between gap-4">
        <h1 className="font-semibold text-sm">Inbox</h1>
        <button
          onClick={onMarkAllRead}
          disabled={unreadCount === 0}
          className="flex items-center gap-1.5 px-2.5 py-1.5 rounded-lg text-xs border border-zinc-200 dark:border-zinc-700 text-zinc-600 dark:text-zinc-300 hover:bg-zinc-100 dark:hover:bg-zinc-800 disabled:opacity-40 cursor-pointer disabled:cursor-default"
        >
          <CheckCheck className="w-3.5 h-3.5" /> Mark all read
        </button>
      </header>
      <div className="flex-1 overflow-y-auto">
        {notifications.length === 0 ? (
          <p className="p-8 text-center text-xs text-zinc-500">
            Nothing yet. You hear here when someone comments on, moves or reassigns an issue you watch.
          </p>
        ) : (
          <ul aria-label="Notifications" className="divide-y divide-zinc-200 dark:divide-zinc-800/80">
            {notifications.map((n) => (
              <li key={n.id}>
                <button
                  onClick={() => void onOpen(n)}
                  className={`w-full flex items-center gap-3 px-6 py-2.5 text-left text-xs hover:bg-zinc-100 dark:hover:bg-zinc-900 cursor-pointer ${
                    n.read_at ? 'text-zinc-500' : 'font-medium text-zinc-900 dark:text-zinc-100'
                  }`}
                >
                  <span
                    aria-label={n.read_at ? undefined : 'unread'}
                    className={`w-2 h-2 rounded-full shrink-0 ${n.read_at ? '' : 'bg-indigo-500'}`}
                  />
                  <span className="shrink-0">
                    {n.actor_name} {verbs[n.kind] ?? n.kind}
                  </span>
                  <span className="font-mono shrink-0">{n.identifier}</span>
                  <span className="truncate flex-1">{n.title}</span>
                  <time dateTime={n.created_at} className="shrink-0 text-[11px] text-zinc-400">
                    {new Date(n.created_at).toLocaleString()}
                  </time>
                </button>
              </li>
            ))}
          </ul>
        )}
      </div>
    </div>
  );
}
