// @vitest-environment jsdom
// #8: admins manage outgoing webhooks in Settings; the secret is shown once.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { cleanup, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { SettingsModal } from './components/SettingsModal';
import type { User } from './api';

const admin = { id: 'u1', email: 'a@velo.dev', name: 'Admin', role: 'admin', created_at: '' } as User;
const member = { ...admin, id: 'u2', role: 'member' } as User;
const json = (status: number, body: unknown) =>
  new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });

const hook = {
  id: 'w1',
  url: 'https://chat.example.com/hook',
  project_id: '',
  project_key: '',
  enabled: true,
  last_status: 500,
  last_error: 'HTTP 500',
  last_delivery_at: '2026-12-04T10:00:00Z',
  created_at: '2026-12-01T10:00:00Z',
};

let calls: { method: string; path: string; body: unknown }[];

beforeEach(() => {
  calls = [];
  vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const path = new URL(String(input), 'http://velo.test').pathname;
    const method = init?.method ?? 'GET';
    calls.push({ method, path, body: init?.body ? JSON.parse(String(init.body)) : undefined });
    if (path === '/api/projects') return json(200, [{ id: 'p1', key: 'DEV', name: 'Dev' }]);
    if (path === '/api/tokens' || path === '/api/users' || path === '/api/invites') return json(200, []);
    if (path === '/api/webhooks' && method === 'GET') return json(200, [hook]);
    if (path === '/api/webhooks' && method === 'POST')
      return json(201, { ...hook, id: 'w2', url: 'https://ci.example.com/x', project_id: 'p1', project_key: 'DEV', last_status: 0, last_error: '', last_delivery_at: null, secret: 'f00dfeed' });
    if (path === '/api/webhooks/w1' && method === 'PATCH') return json(200, { ...hook, enabled: false });
    if (path === '/api/webhooks/w1' && method === 'DELETE') return json(200, { ok: true });
    if (path === '/api/webhooks/w1/test' && method === 'POST') return json(200, { status: 200, error: '' });
    return json(404, { error: `fake API: no ${method} ${path}` });
  }));
});

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

const open = (user: User) =>
  render(<SettingsModal open onClose={() => {}} currentUser={user} currentProject={null} labels={[]} onRefresh={() => {}} />);

describe('Settings webhooks', () => {
  it('is only offered to admins', async () => {
    open(member);
    await waitFor(() => expect(calls.some((c) => c.path === '/api/users')).toBe(true));
    expect(screen.queryByText('Webhooks')).toBeNull();
    expect(calls.some((c) => c.path.startsWith('/api/webhooks'))).toBe(false);
  });

  it('lists webhooks with their last delivery', async () => {
    open(admin);
    await userEvent.click(screen.getByText('Webhooks'));
    expect(await screen.findByText('https://chat.example.com/hook')).toBeTruthy();
    expect(screen.getByText(/HTTP 500/)).toBeTruthy();
    expect(screen.getAllByText('All projects')).toHaveLength(2); // the row's badge and the new-webhook select
  });

  it('adds a webhook and shows its secret once', async () => {
    open(admin);
    await userEvent.click(screen.getByText('Webhooks'));
    await screen.findByText('https://chat.example.com/hook');
    await userEvent.type(screen.getByPlaceholderText('https://example.com/velo-hook'), 'https://ci.example.com/x');
    await userEvent.selectOptions(screen.getByLabelText('Webhook project'), 'DEV');
    await userEvent.click(screen.getByText('Add Webhook'));
    await waitFor(() => expect(calls.some((c) => c.method === 'POST' && c.path === '/api/webhooks')).toBe(true));
    const post = calls.find((c) => c.method === 'POST' && c.path === '/api/webhooks');
    expect(post?.body).toEqual({ url: 'https://ci.example.com/x', project: 'DEV' });
    expect(await screen.findByText('f00dfeed')).toBeTruthy();
    expect(screen.getByText(/shown only once/)).toBeTruthy();
    expect(screen.getByText('https://ci.example.com/x')).toBeTruthy();
  });

  it('disables, tests and deletes a webhook', async () => {
    vi.spyOn(window, 'confirm').mockReturnValue(true);
    open(admin);
    await userEvent.click(screen.getByText('Webhooks'));
    await screen.findByText('https://chat.example.com/hook');

    await userEvent.click(screen.getByLabelText('Enabled'));
    await waitFor(() => expect(calls.find((c) => c.method === 'PATCH')?.body).toEqual({ enabled: false }));

    await userEvent.click(screen.getByText('Send test'));
    await waitFor(() => expect(calls.some((c) => c.method === 'POST' && c.path === '/api/webhooks/w1/test')).toBe(true));
    const ok = await screen.findByText(/Test delivered: HTTP 200/);
    expect(ok.className).not.toMatch(/rose/);

    await userEvent.click(screen.getByLabelText('Delete webhook'));
    await waitFor(() => expect(calls.some((c) => c.method === 'DELETE' && c.path === '/api/webhooks/w1')).toBe(true));
    await waitFor(() => expect(screen.queryByText('https://chat.example.com/hook')).toBeNull());
  });
});
