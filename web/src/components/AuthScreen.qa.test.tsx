// @vitest-environment jsdom
// QA: a 429 from setup or accept-invite (the per-IP throttle) is shown to the
// user, the form is usable again, and the user is not signed in.
import { afterEach, describe, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { AuthScreen } from './AuthScreen';

const msg = 'too many failed attempts; try again later';

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

function stub429() {
  const calls: { url: string; body: unknown }[] = [];
  vi.stubGlobal('fetch', async (input: RequestInfo | URL, init?: RequestInit) => {
    calls.push({ url: String(input), body: init?.body ? JSON.parse(String(init.body)) : undefined });
    return new Response(JSON.stringify({ error: msg }), {
      status: 429,
      headers: { 'Content-Type': 'application/json', 'Retry-After': '601' },
    });
  });
  return calls;
}

function fill(withName: boolean) {
  if (withName) fireEvent.change(screen.getByPlaceholderText('Ada Lovelace'), { target: { value: 'Ada' } });
  fireEvent.change(screen.getByPlaceholderText('dev@local.team'), { target: { value: 'ada@velo.dev' } });
  fireEvent.change(screen.getByPlaceholderText('6 characters to 72 bytes'), { target: { value: 'password123' } });
}

describe('AuthScreen 429 handling', () => {
  for (const tc of [
    { mode: 'setup', hasUsers: false, invite: null, button: 'Initialize workspace', path: '/api/auth/setup' },
    { mode: 'invite', hasUsers: true, invite: 'abc123', button: 'Join workspace', path: '/api/auth/accept-invite' },
  ]) {
    it(`shows the throttle message on ${tc.mode} and re-enables the form`, async () => {
      const calls = stub429();
      const onAuth = vi.fn();
      render(<AuthScreen hasUsers={tc.hasUsers} inviteCode={tc.invite} onAuthenticated={onAuth} />);
      fill(true);
      fireEvent.click(screen.getByRole('button', { name: tc.button }));
      await screen.findByText(msg);
      await waitFor(() =>
        expect((screen.getByRole('button', { name: tc.button }) as HTMLButtonElement).disabled).toBe(false),
      );
      expect(onAuth).not.toHaveBeenCalled();
      expect(calls).toHaveLength(1);
      expect(calls[0].url).toBe(tc.path);
      if (tc.invite) expect((calls[0].body as { code: string }).code).toBe(tc.invite);
    });
  }
});
