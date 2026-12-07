import React, { useEffect, useState } from 'react';
import { Check, Copy, Trash2 } from 'lucide-react';
import { api, Project, Webhook } from '../api';

// Outgoing webhooks (#8), for admins in Settings. The secret is shown once,
// right after the webhook is added.
export function WebhooksSection({ projects }: { projects: Project[] }) {
  const [hooks, setHooks] = useState<Webhook[]>([]);
  const [url, setUrl] = useState('');
  const [project, setProject] = useState('');
  const [secret, setSecret] = useState('');
  const [copied, setCopied] = useState(false);
  const [msg, setMsg] = useState('');
  const [msgOk, setMsgOk] = useState(false); // msg reports a success, not an error

  useEffect(() => {
    void api.listWebhooks().then(setHooks, (err) => setMsg(String(err instanceof Error ? err.message : err)));
  }, []);

  // Run an action; show a server error (e.g. a bad URL) instead of failing silently.
  const act = async (fn: () => Promise<void>) => {
    setMsg('');
    setMsgOk(false);
    try {
      await fn();
    } catch (err) {
      setMsgOk(false);
      setMsg(err instanceof Error ? err.message : String(err));
    }
  };

  const handleAdd = (e: React.FormEvent) => {
    e.preventDefault();
    void act(async () => {
      const created = await api.createWebhook(url.trim(), project);
      setSecret(created.secret ?? '');
      setHooks((prev) => [...prev, { ...created, secret: undefined }]);
      setUrl('');
    });
  };

  const replace = (w: Webhook) => setHooks((prev) => prev.map((x) => (x.id === w.id ? w : x)));

  const lastDelivery = (w: Webhook) => {
    if (!w.last_delivery_at) return 'Never sent';
    const when = new Date(w.last_delivery_at).toLocaleString();
    if (w.last_error) return `Failed ${when}: ${w.last_error}`;
    return `Delivered ${when} (HTTP ${w.last_status})`;
  };

  return (
    <div>
      <h3 className="font-semibold text-zinc-900 dark:text-zinc-100 mb-1">Outgoing Webhooks</h3>
      <p className="text-xs text-zinc-500 mb-3">
        Velo POSTs every issue and comment event to these URLs, signed with the webhook's secret in{' '}
        <code className="font-mono">X-Velo-Signature</code> (HMAC-SHA256).
      </p>
      <form onSubmit={handleAdd} className="flex gap-2 mb-3">
        <input
          type="url"
          required
          value={url}
          onChange={(e) => setUrl(e.target.value)}
          placeholder="https://example.com/velo-hook"
          className="flex-1 px-3 py-1.5 rounded-lg text-xs border border-zinc-300 dark:border-zinc-700 bg-transparent"
        />
        <select
          aria-label="Webhook project"
          value={project}
          onChange={(e) => setProject(e.target.value)}
          className="px-2 py-1.5 rounded-lg text-xs border border-zinc-300 dark:border-zinc-700 bg-transparent"
        >
          <option value="">All projects</option>
          {projects.map((p) => (
            <option key={p.id} value={p.key}>
              {p.key}
            </option>
          ))}
        </select>
        <button
          type="submit"
          className="px-3.5 py-1.5 rounded-lg bg-indigo-600 hover:bg-indigo-500 text-white text-xs font-medium cursor-pointer"
        >
          Add Webhook
        </button>
      </form>

      {msg && <div className={`mb-3 text-xs ${msgOk ? 'text-emerald-600 dark:text-emerald-400' : 'text-rose-500'}`}>{msg}</div>}

      {secret && (
        <div className="p-3 rounded-xl bg-emerald-500/10 border border-emerald-500/30 mb-3">
          <div className="flex items-center justify-between text-xs text-emerald-600 dark:text-emerald-400 font-medium mb-1">
            <span>Copy the signing secret now (shown only once):</span>
            <button
              onClick={() => {
                void navigator.clipboard.writeText(secret);
                setCopied(true);
                setTimeout(() => setCopied(false), 1800);
              }}
              className="flex items-center gap-1 underline cursor-pointer"
            >
              {copied ? <Check className="w-3.5 h-3.5" /> : <Copy className="w-3.5 h-3.5" />}
              {copied ? 'Copied' : 'Copy'}
            </button>
          </div>
          <code className="block text-xs font-mono break-all text-zinc-900 dark:text-zinc-100">{secret}</code>
        </div>
      )}

      <div className="divide-y divide-zinc-200 dark:divide-zinc-800 border border-zinc-200 dark:border-zinc-800 rounded-xl">
        {hooks.length === 0 ? (
          <div className="p-3 text-xs text-zinc-400">No webhooks yet.</div>
        ) : (
          hooks.map((w) => (
            <div key={w.id} className="px-3 py-2 text-xs space-y-1">
              <div className="flex items-center justify-between gap-2">
                <span className="font-mono text-zinc-800 dark:text-zinc-200 break-all">{w.url}</span>
                <div className="flex items-center gap-3 shrink-0">
                  <span className="px-1.5 py-0.5 rounded bg-zinc-100 dark:bg-zinc-800 text-zinc-500">
                    {w.project_key || 'All projects'}
                  </span>
                  <label className="flex items-center gap-1 cursor-pointer text-zinc-500">
                    <input
                      type="checkbox"
                      checked={w.enabled}
                      onChange={(e) => void act(async () => replace(await api.updateWebhook(w.id, { enabled: e.target.checked })))}
                    />
                    Enabled
                  </label>
                  <button
                    onClick={() =>
                      void act(async () => {
                        const res = await api.testWebhook(w.id);
                        setMsg(res.error ? `Test failed: ${res.error}` : `Test delivered: HTTP ${res.status}`);
                        setMsgOk(!res.error);
                        const fresh = await api.listWebhooks().catch(() => null);
                        if (fresh) setHooks(fresh);
                      })
                    }
                    className="text-indigo-500 hover:underline cursor-pointer"
                  >
                    Send test
                  </button>
                  <button
                    aria-label="Delete webhook"
                    onClick={() => {
                      if (!window.confirm(`Delete the webhook to ${w.url}?`)) return;
                      void act(async () => {
                        await api.deleteWebhook(w.id);
                        setHooks((prev) => prev.filter((x) => x.id !== w.id));
                      });
                    }}
                    className="text-zinc-400 hover:text-rose-500 cursor-pointer"
                  >
                    <Trash2 className="w-3.5 h-3.5" />
                  </button>
                </div>
              </div>
              <div className={w.last_error ? 'text-rose-500' : 'text-zinc-400'}>{lastDelivery(w)}</div>
            </div>
          ))
        )}
      </div>
    </div>
  );
}
