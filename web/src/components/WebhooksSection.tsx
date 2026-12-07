import React, { useEffect, useState } from 'react';
import { api, Project, Webhook } from '../api';
import { Glyph } from './Glyph';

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
    <section>
      <h3 className="t-section pb-2 mb-3 border-b border-line">Outgoing webhooks</h3>
      <p className="t-meta mb-4">
        Velo POSTs every issue and comment event to these URLs, signed with the webhook's secret in{' '}
        <code>X-Velo-Signature</code> (HMAC-SHA256).
      </p>
      <form onSubmit={handleAdd} className="flex gap-2 mb-4">
        <input
          type="url"
          required
          value={url}
          onChange={(e) => setUrl(e.target.value)}
          placeholder="https://example.com/velo-hook"
          className="input flex-1 px-3 py-1.5 t-table"
        />
        <select
          aria-label="Webhook project"
          value={project}
          onChange={(e) => setProject(e.target.value)}
          className="input px-2 py-1.5 t-table"
        >
          <option value="">All projects</option>
          {projects.map((p) => (
            <option key={p.id} value={p.key}>
              {p.key}
            </option>
          ))}
        </select>
        <button type="submit" className="btn-primary px-3 py-1.5 t-table font-medium cursor-pointer">
          Add webhook
        </button>
      </form>

      {msg && (
        <div className="mb-4 flex items-center gap-2 t-table text-fg">
          <Glyph kind={msgOk ? 'done' : 'stopped'} />
          <span>{msg}</span>
        </div>
      )}

      {secret && (
        <div className="p-3 rounded-lg bg-raised mb-4">
          <div className="flex items-center justify-between gap-2 t-table mb-1">
            <span>Copy the signing secret now (shown only once):</span>
            <button
              onClick={() => {
                void navigator.clipboard.writeText(secret);
                setCopied(true);
                setTimeout(() => setCopied(false), 1800);
              }}
              className="btn flex items-center gap-1 px-2 py-0.5 cursor-pointer"
            >
              {copied && <Glyph kind="done" />}
              {copied ? 'Copied' : 'Copy'}
            </button>
          </div>
          <code className="block t-table break-all text-strong">{secret}</code>
        </div>
      )}

      <div className="t-table divide-y divide-line">
        {hooks.length === 0 ? (
          <div className="py-2 text-muted">No webhooks yet.</div>
        ) : (
          hooks.map((w) => (
            <div key={w.id} className="py-2 space-y-1">
              <div className="flex items-center justify-between gap-2">
                <span className="text-strong break-all">{w.url}</span>
                <div className="flex items-center gap-3 shrink-0">
                  <span className="px-1.5 rounded bg-raised text-muted">{w.project_key || 'All projects'}</span>
                  <label className="flex items-center gap-1 cursor-pointer text-muted">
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
                    className="btn px-2 py-0.5 cursor-pointer"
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
                    className="btn px-2 py-0.5 cursor-pointer"
                  >
                    Delete
                  </button>
                </div>
              </div>
              <div className="flex items-center gap-2 text-muted">
                {w.last_delivery_at && <Glyph kind={w.last_error ? 'stopped' : 'done'} />}
                <span className={w.last_error ? 'text-fg' : ''}>{lastDelivery(w)}</span>
              </div>
            </div>
          ))
        )}
      </div>
    </section>
  );
}
