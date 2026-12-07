import React, { useState } from 'react';
import { api, User } from '../api';
import { Glyph } from './Glyph';

export function AuthScreen({
  hasUsers,
  inviteCode,
  onAuthenticated,
}: {
  hasUsers: boolean;
  inviteCode: string | null;
  onAuthenticated: (user: User) => void;
}) {
  const mode: 'setup' | 'invite' | 'login' = !hasUsers ? 'setup' : inviteCode ? 'invite' : 'login';
  const [email, setEmail] = useState('');
  const [name, setName] = useState('');
  const [password, setPassword] = useState('');
  const [error, setError] = useState('');
  const [loading, setLoading] = useState(false);

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    setError('');
    setLoading(true);
    try {
      if (mode === 'setup') {
        const res = await api.setup(email, name, password);
        onAuthenticated(res.user);
      } else if (mode === 'invite' && inviteCode) {
        const res = await api.acceptInvite(inviteCode, email, name, password);
        window.history.replaceState({}, '', '/');
        onAuthenticated(res.user);
      } else {
        const res = await api.login(email, password);
        onAuthenticated(res.user);
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Authentication failed');
    } finally {
      setLoading(false);
    }
  };

  const inputClass = 'input w-full px-3 py-2 t-body';
  return (
    <div className="min-h-screen flex items-center justify-center bg-bg px-4 py-16">
      <div className="w-full max-w-sm">
        <h1 className="t-title mb-2">Velo</h1>
        <p className="t-body text-muted mb-12">Local-first tracker for developers and AI agents</p>

        <h2 className="t-section mb-1">
          {mode === 'setup'
            ? 'Create the admin account'
            : mode === 'invite'
              ? 'Accept the team invitation'
              : 'Sign in to your workspace'}
        </h2>
        <p className="t-body text-muted mb-6">
          {mode === 'setup'
            ? 'First-run setup. Your data stays local, in SQLite on this machine.'
            : mode === 'invite'
              ? 'Enter your details to join this Velo workspace.'
              : 'You stay signed in for 30 days on this device.'}
        </p>

        {error && (
          <div role="alert" className="mb-6 flex items-start gap-2 t-body text-fg">
            <Glyph kind="stopped" className="mt-[5px]" />
            <div>
              <div>{error}</div>
              {!/too many/i.test(error) && <div className="t-meta">Check the details and try again.</div>}
            </div>
          </div>
        )}

        <form onSubmit={handleSubmit} className="space-y-4">
          {(mode === 'setup' || mode === 'invite') && (
            <label className="block">
              <span className="block t-meta mb-1">Name</span>
              <input
                type="text"
                required
                value={name}
                onChange={(e) => setName(e.target.value)}
                placeholder="Ada Lovelace"
                className={inputClass}
              />
            </label>
          )}

          <label className="block">
            <span className="block t-meta mb-1">Email</span>
            <input
              type="email"
              required
              value={email}
              onChange={(e) => setEmail(e.target.value)}
              placeholder="dev@local.team"
              className={inputClass}
            />
          </label>

          <label className="block">
            <span className="block t-meta mb-1">Password</span>
            <input
              type="password"
              required
              minLength={6}
              value={password}
              onChange={(e) => setPassword(e.target.value)}
              placeholder="6 characters to 72 bytes"
              className={inputClass}
            />
          </label>

          <button
            type="submit"
            disabled={loading}
            className="btn-primary w-full py-2 mt-2 t-body font-medium cursor-pointer"
          >
            {loading
              ? 'Please wait...'
              : mode === 'setup'
                ? 'Initialize workspace'
                : mode === 'invite'
                  ? 'Join workspace'
                  : 'Sign in'}
          </button>
        </form>
      </div>
    </div>
  );
}
