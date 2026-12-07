import { CheckCheck } from 'lucide-react';
import type { Notification } from '../api';
import { Glyph } from './Glyph';

const verbs: Record<string, string> = {
  comment: 'commented on',
  state: 'changed the state of',
  assigned: 'changed the assignee of',
};

// The Inbox (#7): your notifications, newest first. Opening one opens its
// issue and marks it read. An unread one is waiting on you: the filled dot
// and the word "Unread"; read ones fade.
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
      <header className="h-13 shrink-0 px-6 bg-surface border-b border-line flex items-center justify-between gap-4">
        <h1 className="t-section">Inbox</h1>
        <button
          onClick={onMarkAllRead}
          disabled={unreadCount === 0}
          className="btn-secondary flex items-center gap-1.5 px-3 py-1.5 t-table cursor-pointer disabled:cursor-default"
        >
          <CheckCheck className="w-3.5 h-3.5" aria-hidden /> Mark all read
        </button>
      </header>
      <div className="flex-1 overflow-y-auto">
        {notifications.length === 0 ? (
          <p className="p-8 text-center t-table text-muted">
            Nothing yet. You hear here when someone comments on, moves or reassigns an issue you watch.
          </p>
        ) : (
          <ul aria-label="Notifications" className="divide-y divide-line">
            {notifications.map((n) => (
              <li key={n.id}>
                <button
                  onClick={() => void onOpen(n)}
                  className={`w-full flex items-center gap-3 px-6 py-2 text-left t-table hover:bg-raised cursor-pointer ${
                    n.read_at ? 'text-dim' : 'text-fg'
                  }`}
                >
                  <span className="w-16 shrink-0 t-meta">
                    {!n.read_at && (
                      <span aria-label="unread" className="inline-flex items-center gap-1 text-fg">
                        <Glyph kind="waiting" />
                        Unread
                      </span>
                    )}
                  </span>
                  <span className="shrink-0">
                    {n.actor_name} {verbs[n.kind] ?? n.kind}
                  </span>
                  <span className="shrink-0 t-meta">{n.identifier}</span>
                  <span className="truncate flex-1">{n.title}</span>
                  <time dateTime={n.created_at} className="shrink-0 t-meta">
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
