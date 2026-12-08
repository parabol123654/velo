import React, { useEffect, useRef, useState } from 'react';
import { useDialog } from './useDialog';
import { useEscape } from './useEscape';
import { X, Download, Upload } from 'lucide-react';
import { api, APIToken, Invite, Label, Project, tokenScopeLabel, unassignedNotice, User } from '../api';
import { Glyph } from './Glyph';
import { WebhooksSection } from './WebhooksSection';

export function SettingsModal({
  open,
  onClose,
  currentUser,
  currentProject,
  labels,
  onRefresh,
}: {
  open: boolean;
  onClose: () => void;
  currentUser: User;
  currentProject: Project | null;
  labels: Label[];
  onRefresh: () => void;
}) {
  const dialog = useRef<HTMLDivElement>(null);
  useEscape(onClose, { enabled: open, ref: dialog });
  useDialog(dialog, open);
  const [tab, setTab] = useState<'mcp' | 'team' | 'data' | 'webhooks'>('mcp');
  const [tokens, setTokens] = useState<APIToken[]>([]);
  const [tokenName, setTokenName] = useState('Coding Agent MCP');
  const [tokenAccess, setTokenAccess] = useState<'read' | 'write'>('write');
  const [tokenProjects, setTokenProjects] = useState<string[]>([]); // empty: all projects
  const [allProjects, setAllProjects] = useState<Project[]>([]);
  const [newRawToken, setNewRawToken] = useState('');
  const [copied, setCopied] = useState(''); // which copy button: 'token' or 'mcp'

  const [users, setUsers] = useState<User[]>([]);
  const [invites, setInvites] = useState<Invite[]>([]);
  const [newLabelName, setNewLabelName] = useState('');
  const [curPass, setCurPass] = useState('');
  const [newPass, setNewPass] = useState('');
  const [passMsg, setPassMsg] = useState('');
  const [projName, setProjName] = useState('');
  const [projDesc, setProjDesc] = useState('');

  useEffect(() => {
    setProjName(currentProject?.name ?? '');
    setProjDesc(currentProject?.description ?? '');
  }, [currentProject?.id, currentProject?.name, currentProject?.description]);

  useEffect(() => {
    if (!open) return;
    void api.listTokens().then(setTokens);
    void api.listProjects().then(setAllProjects);
    void api.listUsers().then(setUsers);
    if (currentUser.role === 'admin') {
      void api.listInvites().then(setInvites);
    }
  }, [open, currentUser.role]);

  if (!open) return null;

  const origin = window.location.origin;

  const handleGenerateToken = async (e: React.FormEvent) => {
    e.preventDefault();
    const res = await api.createToken(tokenName, tokenAccess, tokenProjects);
    setNewRawToken(res.token);
    setTokens((prev) => [res.token_meta, ...prev]);
  };

  const copyText = (txt: string, which: string) => {
    void navigator.clipboard.writeText(txt);
    setCopied(which);
    setTimeout(() => setCopied(''), 1800);
  };

  const handleCreateInvite = async () => {
    const inv = await api.createInvite('member');
    setInvites((prev) => [inv, ...prev]);
  };

  // Run an admin action on a user; show server errors (e.g. last admin) instead of failing silently.
  const userAction = async (fn: () => Promise<unknown>) => {
    try {
      await fn();
    } catch (err) {
      alert(err instanceof Error ? err.message : String(err));
    }
    setUsers(await api.listUsers());
  };

  const handleChangePassword = async (e: React.FormEvent) => {
    e.preventDefault();
    try {
      await api.changePassword(curPass, newPass);
      setCurPass('');
      setNewPass('');
      setPassMsg('Password changed. Other sessions were signed out.');
    } catch (err) {
      setPassMsg(err instanceof Error ? err.message : String(err));
    }
  };

  const handleAddLabel = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!currentProject || !newLabelName.trim()) return;
    // Labels render as plain chips; the API still takes a color, so send a fixed neutral one.
    await api.createLabel(currentProject.key, newLabelName.trim(), '#8a8c8d');
    setNewLabelName('');
    onRefresh();
  };

  const handleImportJSON = async (file: File) => {
    try {
      const text = await file.text();
      const parsed = JSON.parse(text);
      const res = await api.importProject(parsed);
      const notice = unassignedNotice(res.unassigned);
      if (notice) alert(notice);
      onRefresh();
      onClose();
    } catch (err) {
      alert(err instanceof Error ? err.message : 'Invalid JSON export file');
    }
  };

  const mcpSnippet = JSON.stringify(
    {
      mcpServers: {
        velo: {
          command: 'velo',
          args: ['mcp'],
          env: {
            VELO_URL: origin,
            VELO_TOKEN: newRawToken || 'velo_your_token_here',
          },
        },
      },
    },
    null,
    2
  );

  const tabs: { id: typeof tab; label: string }[] = [
    { id: 'mcp', label: 'API & MCP agent' },
    { id: 'team', label: 'Team & invites' },
    { id: 'data', label: 'Labels and data' },
    ...(currentUser.role === 'admin' ? [{ id: 'webhooks' as const, label: 'Webhooks' }] : []),
  ];
  const sectionTitle = 't-section pb-2 mb-3 border-b border-line';
  const inputClass = 'input px-3 py-1.5 t-table';
  const smallBtn = 'btn px-2 py-0.5 t-table cursor-pointer';

  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-bg/70 p-4" onClick={onClose}>
      <div
        ref={dialog}
        role="dialog"
        aria-modal="true"
        aria-label="Settings"
        tabIndex={-1}
        className="w-full max-w-2xl rounded-lg bg-surface overflow-hidden flex flex-col max-h-[85vh] outline-none"
        onClick={(e) => e.stopPropagation()}
      >
        <div className="flex items-center justify-between gap-2 px-6 py-3 border-b border-line">
          <div className="flex flex-wrap items-center gap-1">
            {tabs.map((t) => (
              <button
                key={t.id}
                onClick={() => setTab(t.id)}
                aria-pressed={tab === t.id}
                className={`px-3 py-1.5 rounded t-table cursor-pointer ${
                  tab === t.id ? 'bg-raised text-strong font-medium' : 'text-muted hover:bg-raised'
                }`}
              >
                {t.label}
              </button>
            ))}
          </div>
          <button onClick={onClose} aria-label="Close settings" className="btn p-1 text-muted cursor-pointer">
            <X className="w-4 h-4" />
          </button>
        </div>

        <div className="p-6 overflow-y-auto space-y-8 t-body">
          {tab === 'mcp' && (
            <>
              <section>
                <h3 className={sectionTitle}>Personal API tokens</h3>
                <p className="t-meta mb-4">
                  Connect Claude Code, Cursor, Antigravity, or the <code>velo</code> CLI directly to this instance.
                </p>
                <form onSubmit={handleGenerateToken} className="flex gap-2 mb-3">
                  <input
                    type="text"
                    value={tokenName}
                    onChange={(e) => setTokenName(e.target.value)}
                    placeholder="Token label"
                    aria-label="Token label"
                    className={`${inputClass} flex-1`}
                  />
                  <button type="submit" className="btn-primary px-3 py-1.5 t-table font-medium cursor-pointer">
                    Create token
                  </button>
                </form>
                <div className="flex flex-wrap items-center gap-x-4 gap-y-2 mb-4 t-table">
                  <label className="flex items-center gap-2">
                    <span className="t-meta">Access</span>
                    <select
                      value={tokenAccess}
                      onChange={(e) => setTokenAccess(e.target.value as 'read' | 'write')}
                      className="input px-2 py-0.5 t-table"
                    >
                      <option value="write">read & write</option>
                      <option value="read">read only</option>
                    </select>
                  </label>
                  <span className="t-meta">Projects:</span>
                  {allProjects.map((p) => (
                    <label key={p.id} className="flex items-center gap-1 cursor-pointer">
                      <input
                        type="checkbox"
                        checked={tokenProjects.includes(p.key)}
                        onChange={(e) =>
                          setTokenProjects((prev) =>
                            e.target.checked ? [...prev, p.key] : prev.filter((k) => k !== p.key)
                          )
                        }
                      />
                      {p.key}
                    </label>
                  ))}
                  <span className="t-meta">{tokenProjects.length === 0 ? '(none checked = all projects)' : ''}</span>
                </div>

                {newRawToken && (
                  <div className="p-3 rounded-lg bg-raised mb-4">
                    <div className="flex items-center justify-between gap-2 t-table mb-1">
                      <span>Copy your new API token now (shown only once):</span>
                      <button onClick={() => copyText(newRawToken, 'token')} className={`${smallBtn} flex items-center gap-1`}>
                        {copied === 'token' && <Glyph kind="done" />}
                        {copied === 'token' ? 'Copied' : 'Copy'}
                      </button>
                    </div>
                    <code className="block t-table break-all text-strong">{newRawToken}</code>
                  </div>
                )}

                <div className="t-table divide-y divide-line">
                  {tokens.length === 0 ? (
                    <div className="py-2 text-muted">No tokens created yet.</div>
                  ) : (
                    tokens.map((t) => (
                      <div key={t.id} className="flex items-center justify-between gap-2 py-2">
                        <div className="flex flex-wrap items-center gap-2">
                          <span className="font-medium text-strong">{t.name}</span>
                          <span className="text-muted">{t.token_prefix}...</span>
                          <span className="px-1.5 rounded bg-raised text-muted">{tokenScopeLabel(t)}</span>
                        </div>
                        <button
                          onClick={() =>
                            void api.deleteToken(t.id).then(() => setTokens((p) => p.filter((x) => x.id !== t.id)))
                          }
                          className={smallBtn}
                        >
                          Revoke
                        </button>
                      </div>
                    ))
                  )}
                </div>
              </section>

              <section>
                <div className="flex items-center justify-between pb-2 mb-3 border-b border-line">
                  <h3 className="t-section">MCP config (Claude / Cursor / Antigravity)</h3>
                  <button onClick={() => copyText(mcpSnippet, 'mcp')} className={`${smallBtn} flex items-center gap-1`}>
                    {copied === 'mcp' && <Glyph kind="done" />}
                    {copied === 'mcp' ? 'Copied' : 'Copy JSON'}
                  </button>
                </div>
                <pre className="p-3 rounded-lg bg-raised t-table overflow-x-auto">{mcpSnippet}</pre>
              </section>
            </>
          )}

          {tab === 'webhooks' && currentUser.role === 'admin' && <WebhooksSection projects={allProjects} />}

          {tab === 'team' && (
            <>
              <section>
                <h3 className={sectionTitle}>Workspace members ({users.length})</h3>
                <div className="t-table divide-y divide-line">
                  {users.map((u) => {
                    const manageable = currentUser.role === 'admin' && u.id !== currentUser.id;
                    return (
                      <div key={u.id} className="flex items-center justify-between gap-2 py-2">
                        <div className={`flex flex-wrap items-center gap-2 ${u.disabled_at ? 'text-dim' : ''}`}>
                          <span className={`font-medium ${u.disabled_at ? '' : 'text-strong'}`}>{u.name}</span>
                          <span className="text-muted">{u.email}</span>
                          {u.disabled_at && (
                            <span className="flex items-center gap-1 text-fg">
                              <Glyph kind="stopped" />
                              Disabled
                            </span>
                          )}
                        </div>
                        <div className="flex items-center gap-1 shrink-0">
                          {manageable && (
                            <>
                              <button
                                className={smallBtn}
                                onClick={() => {
                                  const pw = prompt(`New password for ${u.email} (6 characters to 72 bytes):`);
                                  if (pw) void userAction(() => api.resetPassword(u.id, pw));
                                }}
                              >
                                Reset password
                              </button>
                              <button
                                className={smallBtn}
                                onClick={() => void userAction(() => api.updateUser(u.id, { disabled: !u.disabled_at }))}
                              >
                                {u.disabled_at ? 'Enable' : 'Disable'}
                              </button>
                              <button
                                title="Delete (only users with no issues, comments or activity)"
                                className={smallBtn}
                                onClick={() => {
                                  if (confirm(`Delete ${u.email}? This cannot be undone.`)) {
                                    void userAction(() => api.deleteUser(u.id));
                                  }
                                }}
                              >
                                Delete user
                              </button>
                            </>
                          )}
                          {manageable ? (
                            <select
                              aria-label={`Role of ${u.email}`}
                              value={u.role}
                              onChange={(e) =>
                                void userAction(() =>
                                  api.updateUser(u.id, { role: e.target.value as 'admin' | 'member' })
                                )
                              }
                              className="input px-2 py-0.5 t-table cursor-pointer"
                            >
                              <option value="member">member</option>
                              <option value="admin">admin</option>
                            </select>
                          ) : (
                            <span className="px-1.5 rounded bg-raised text-muted">{u.role}</span>
                          )}
                        </div>
                      </div>
                    );
                  })}
                </div>
              </section>

              <section>
                <h3 className={sectionTitle}>Change your password</h3>
                <form onSubmit={handleChangePassword} className="flex gap-2">
                  <input
                    type="password"
                    value={curPass}
                    onChange={(e) => setCurPass(e.target.value)}
                    placeholder="Current password"
                    autoComplete="current-password"
                    className={`${inputClass} flex-1`}
                  />
                  <input
                    type="password"
                    value={newPass}
                    onChange={(e) => setNewPass(e.target.value)}
                    placeholder="New password (6 characters to 72 bytes)"
                    autoComplete="new-password"
                    className={`${inputClass} flex-1`}
                  />
                  <button
                    type="submit"
                    disabled={!curPass || !newPass}
                    className="btn-secondary px-3 py-1.5 t-table font-medium cursor-pointer disabled:text-dim"
                  >
                    Change password
                  </button>
                </form>
                {passMsg && <p className="mt-2 t-table text-fg">{passMsg}</p>}
              </section>

              {currentUser.role === 'admin' && (
                <section>
                  <div className="flex items-end justify-between gap-4 pb-2 mb-3 border-b border-line">
                    <div>
                      <h3 className="t-section">Single-use invite links</h3>
                      <p className="t-meta">Share directly on Slack/Zalo/Discord — no SMTP setup needed.</p>
                    </div>
                    <button
                      onClick={() => void handleCreateInvite()}
                      className="btn-primary shrink-0 px-3 py-1.5 t-table font-medium cursor-pointer"
                    >
                      Create invite
                    </button>
                  </div>
                  <div className="t-table divide-y divide-line">
                    {invites.map((inv) => {
                      const url = `${origin}/invite/${inv.code}`;
                      return (
                        <div key={inv.id} className="flex items-center justify-between gap-2 py-2">
                          <code className={`truncate ${inv.used_by ? 'text-dim' : ''}`}>{url}</code>
                          {inv.used_by ? (
                            <span className="flex items-center gap-1 shrink-0 text-dim">
                              <Glyph kind="done" />
                              Used
                            </span>
                          ) : (
                            <span className="flex items-center gap-1 shrink-0">
                              <button onClick={() => copyText(url, inv.id)} className={`${smallBtn} flex items-center gap-1`}>
                                {copied === inv.id && <Glyph kind="done" />}
                                {copied === inv.id ? 'Copied' : 'Copy link'}
                              </button>
                              <button
                                title="Revoke invite"
                                onClick={() =>
                                  void api.deleteInvite(inv.id).then(() => setInvites((p) => p.filter((x) => x.id !== inv.id)))
                                }
                                className={smallBtn}
                              >
                                Revoke
                              </button>
                            </span>
                          )}
                        </div>
                      );
                    })}
                  </div>
                </section>
              )}
            </>
          )}

          {tab === 'data' && (
            <>
              {currentProject && (
                <section>
                  <h3 className={sectionTitle}>Project ({currentProject.key})</h3>
                  <form
                    onSubmit={(e) => {
                      e.preventDefault();
                      void userAction(() => api.updateProject(currentProject.key, projName, projDesc)).then(onRefresh);
                    }}
                    className="flex items-center gap-2"
                  >
                    <input
                      type="text"
                      value={projName}
                      onChange={(e) => setProjName(e.target.value)}
                      placeholder="Project name"
                      className={`${inputClass} w-40`}
                    />
                    <input
                      type="text"
                      value={projDesc}
                      onChange={(e) => setProjDesc(e.target.value)}
                      placeholder="Description"
                      className={`${inputClass} flex-1`}
                    />
                    <button type="submit" className="btn-primary px-3 py-1.5 t-table font-medium cursor-pointer">
                      Save
                    </button>
                  </form>
                  {currentUser.role === 'admin' && (
                    <button
                      onClick={() => {
                        const typed = prompt(
                          `Delete project ${currentProject.key} with all its issues and comments? This cannot be undone.\nType ${currentProject.key} to confirm:`
                        );
                        if (typed === currentProject.key) {
                          void userAction(() => api.deleteProject(currentProject.key)).then(onClose);
                        }
                      }}
                      className={`${smallBtn} mt-3`}
                    >
                      Delete project…
                    </button>
                  )}
                </section>
              )}

              {currentProject && (
                <section>
                  <h3 className={sectionTitle}>Project labels ({currentProject.key})</h3>
                  <div className="flex flex-wrap gap-2 mb-3">
                    {labels.map((lb) => (
                      <span key={lb.id} className="inline-flex items-center gap-1 pl-2 rounded bg-raised t-table">
                        {lb.name}
                        <button
                          aria-label={`Delete label ${lb.name}`}
                          onClick={() => void api.deleteLabel(lb.id).then(onRefresh)}
                          className="btn px-1.5 text-muted cursor-pointer"
                        >
                          ×
                        </button>
                      </span>
                    ))}
                  </div>
                  <form onSubmit={handleAddLabel} className="flex items-center gap-2">
                    <input
                      type="text"
                      value={newLabelName}
                      onChange={(e) => setNewLabelName(e.target.value)}
                      placeholder="New label name..."
                      className={`${inputClass} flex-1`}
                    />
                    <button type="submit" className="btn-secondary px-3 py-1.5 t-table font-medium cursor-pointer">
                      Add label
                    </button>
                  </form>
                </section>
              )}

              <section>
                <h3 className={sectionTitle}>Export & import (zero lock-in)</h3>
                <p className="t-meta mb-4">
                  Export your project as human-readable Markdown or full JSON bundle at any time.
                </p>
                <div className="flex flex-wrap gap-2">
                  {currentProject && (
                    <>
                      <a
                        href={`/api/projects/${currentProject.key}/export?format=markdown`}
                        download={`${currentProject.key}.md`}
                        className="btn-secondary inline-flex items-center gap-1.5 px-3 py-1.5 t-table"
                      >
                        <Download className="w-3.5 h-3.5" /> Export {currentProject.key} (.md)
                      </a>
                      <a
                        href={`/api/projects/${currentProject.key}/export?format=json`}
                        download={`${currentProject.key}.json`}
                        className="btn-secondary inline-flex items-center gap-1.5 px-3 py-1.5 t-table"
                      >
                        <Download className="w-3.5 h-3.5" /> Export {currentProject.key} (.json)
                      </a>
                    </>
                  )}
                  <label className="btn-secondary inline-flex items-center gap-1.5 px-3 py-1.5 t-table cursor-pointer">
                    <Upload className="w-3.5 h-3.5" /> Import project JSON
                    <input
                      type="file"
                      accept=".json"
                      className="hidden"
                      onChange={(e) => {
                        const f = e.target.files?.[0];
                        if (f) void handleImportJSON(f);
                        e.target.value = '';
                      }}
                    />
                  </label>
                </div>
              </section>
            </>
          )}
        </div>
      </div>
    </div>
  );
}
