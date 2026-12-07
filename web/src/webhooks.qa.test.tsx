// @vitest-environment jsdom
// QA #8: Settings > Webhooks against a stateful fake API: the secret is shown
// once, errors are shown, the test result is shown and the list refreshed,
// and members never see the tab or call the endpoints.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { cleanup, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { SettingsModal } from './components/SettingsModal';
import type { User } from './api';

const admin = { id: 'u1', email: 'a@velo.dev', name: 'Admin', role: 'admin', created_at: '' } as User;
const member = { ...admin, id: 'u2', role: 'member' } as User;
const json = (status: number, body: unknown) =>
  new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });

const SECRET = 'a'.repeat(32) + 'b'.repeat(32);

type Hook = {
  id: string;
  url: string;
  project_id: string;
  project_key: string;
  enabled: boolean;
  last_status: number;
  last_error: string;
  last_delivery_at: string | null;
  created_at: string;
};

let hooks: Hook[];
let calls: { method: string; path: string; body: unknown }[];
let testReply: { status: number; error: string };
let patchFails: boolean;

beforeEach(() => {
  hooks = [];
  calls = [];
  testReply = { status: 200, error: '' };
  patchFails = false;
  vi.stubGlobal(
    'fetch',
    vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const path = new URL(String(input), 'http://velo.test').pathname;
      const method = init?.method ?? 'GET';
      const body = init?.body ? JSON.parse(String(init.body)) : undefined;
      calls.push({ method, path, body });
      if (path === '/api/projects') return json(200, [{ id: 'p1', key: 'DEV', name: 'Dev' }]);
      if (path === '/api/tokens' || path === '/api/users' || path === '/api/invites') return json(200, []);
      if (path === '/api/webhooks' && method === 'GET') return json(200, hooks);
      if (path === '/api/webhooks' && method === 'POST') {
        if (!/^https?:\/\/[^/]+/.test(body.url)) return json(400, { error: 'validation: the webhook URL must be an http or https URL with a host' });
        const h: Hook = {
          id: `w${hooks.length + 1}`,
          url: body.url,
          project_id: body.project ? 'p1' : '',
          project_key: body.project ?? '',
          enabled: true,
          last_status: 0,
          last_error: '',
          last_delivery_at: null,
          created_at: '2026-12-06T10:00:00Z',
        };
        hooks.push(h);
        return json(201, { ...h, secret: SECRET });
      }
      const m = path.match(/^\/api\/webhooks\/([^/]+)(\/test)?$/);
      const h = m && hooks.find((x) => x.id === m[1]);
      if (!h) return json(404, { error: 'not found' });
      if (m![2] && method === 'POST') {
        h.last_status = testReply.status;
        h.last_error = testReply.error;
        h.last_delivery_at = '2026-12-06T11:00:00Z';
        return json(200, testReply);
      }
      if (method === 'PATCH') {
        if (patchFails) return json(500, { error: 'internal error' });
        Object.assign(h, body);
        return json(200, h);
      }
      if (method === 'DELETE') {
        hooks = hooks.filter((x) => x !== h);
        return json(200, { ok: true });
      }
      return json(404, { error: `fake API: no ${method} ${path}` });
    }),
  );
});

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

const open = (user: User) =>
  render(<SettingsModal open onClose={() => {}} currentUser={user} currentProject={null} labels={[]} onRefresh={() => {}} />);

async function addHook(url: string) {
  await userEvent.type(screen.getByPlaceholderText('https://example.com/velo-hook'), url);
  await userEvent.click(screen.getByText('Add Webhook'));
}

describe('QA Settings webhooks', () => {
  it('shows the secret once: gone after leaving the tab, never in the list', async () => {
    open(admin);
    await userEvent.click(screen.getByText('Webhooks'));
    await screen.findByText('No webhooks yet.');
    await addHook('https://ci.example.com/x');
    expect(await screen.findByText(SECRET)).toBeTruthy();
    expect(screen.getByText('https://ci.example.com/x')).toBeTruthy();
    expect(screen.getByText('Never sent')).toBeTruthy();
    // The URL box is cleared for the next one.
    expect((screen.getByPlaceholderText('https://example.com/velo-hook') as HTMLInputElement).value).toBe('');

    await userEvent.click(screen.getByText('Labels & Data Portability'));
    await userEvent.click(screen.getByText('Webhooks'));
    expect(await screen.findByText('https://ci.example.com/x')).toBeTruthy();
    expect(screen.queryByText(SECRET)).toBeNull();
    expect(screen.queryByText(/shown only once/)).toBeNull();
    expect(document.body.textContent).not.toContain(SECRET);
  });

  it('shows the server error for a refused URL and keeps what was typed', async () => {
    open(admin);
    await userEvent.click(screen.getByText('Webhooks'));
    await screen.findByText('No webhooks yet.');
    await addHook('ftp://files.example.com/x');
    expect(await screen.findByText(/must be an http or https URL/)).toBeTruthy();
    expect(screen.queryByText(/shown only once/)).toBeNull();
    expect(screen.getByText('No webhooks yet.')).toBeTruthy();
    expect((screen.getByPlaceholderText('https://example.com/velo-hook') as HTMLInputElement).value).toBe('ftp://files.example.com/x');
  });

  it('sends the trimmed URL and the chosen project', async () => {
    open(admin);
    await userEvent.click(screen.getByText('Webhooks'));
    await screen.findByText('No webhooks yet.');
    await userEvent.selectOptions(screen.getByLabelText('Webhook project'), 'DEV');
    await addHook('  https://ci.example.com/dev  ');
    await waitFor(() => expect(calls.some((c) => c.method === 'POST' && c.path === '/api/webhooks')).toBe(true));
    expect(calls.find((c) => c.method === 'POST' && c.path === '/api/webhooks')?.body).toEqual({
      url: 'https://ci.example.com/dev',
      project: 'DEV',
    });
    expect(await screen.findByText('https://ci.example.com/dev')).toBeTruthy();
    expect(screen.getAllByText('DEV').length).toBeGreaterThan(0);
  });

  it('a failed test shows the error and refreshes the last delivery', async () => {
    hooks.push({
      id: 'w1',
      url: 'https://down.example.com/h',
      project_id: '',
      project_key: '',
      enabled: false,
      last_status: 0,
      last_error: '',
      last_delivery_at: null,
      created_at: '2026-12-01T10:00:00Z',
    });
    testReply = { status: 502, error: 'HTTP 502' };
    open(admin);
    await userEvent.click(screen.getByText('Webhooks'));
    await screen.findByText('https://down.example.com/h');
    expect(screen.getByText('Never sent')).toBeTruthy();
    expect((screen.getByLabelText('Enabled') as HTMLInputElement).checked).toBe(false);
    await userEvent.click(screen.getByText('Send test')); // a disabled webhook can be tested
    expect(await screen.findByText('Test failed: HTTP 502')).toBeTruthy();
    expect(await screen.findByText(/^Failed .*: HTTP 502$/)).toBeTruthy();
    expect(screen.queryByText('Never sent')).toBeNull();
    expect(calls.filter((c) => c.method === 'GET' && c.path === '/api/webhooks').length).toBeGreaterThanOrEqual(2);
  });

  it('a failed enable toggle shows the error and keeps the server state', async () => {
    hooks.push({
      id: 'w1',
      url: 'https://x.example.com/h',
      project_id: '',
      project_key: '',
      enabled: true,
      last_status: 200,
      last_error: '',
      last_delivery_at: '2026-12-04T10:00:00Z',
      created_at: '2026-12-01T10:00:00Z',
    });
    patchFails = true;
    open(admin);
    await userEvent.click(screen.getByText('Webhooks'));
    await screen.findByText('https://x.example.com/h');
    expect(screen.getByText(/Delivered .*\(HTTP 200\)/)).toBeTruthy();
    await userEvent.click(screen.getByLabelText('Enabled'));
    expect(await screen.findByText('internal error')).toBeTruthy();
    expect((screen.getByLabelText('Enabled') as HTMLInputElement).checked).toBe(true);
  });

  it('cancelling the delete confirmation keeps the webhook', async () => {
    hooks.push({
      id: 'w1',
      url: 'https://keep.example.com/h',
      project_id: '',
      project_key: '',
      enabled: true,
      last_status: 0,
      last_error: '',
      last_delivery_at: null,
      created_at: '2026-12-01T10:00:00Z',
    });
    vi.spyOn(window, 'confirm').mockReturnValue(false);
    open(admin);
    await userEvent.click(screen.getByText('Webhooks'));
    await screen.findByText('https://keep.example.com/h');
    await userEvent.click(screen.getByLabelText('Delete webhook'));
    expect(calls.some((c) => c.method === 'DELETE')).toBe(false);
    expect(screen.getByText('https://keep.example.com/h')).toBeTruthy();
  });

  it('a member sees no Webhooks tab and makes no webhook call', async () => {
    open(member);
    await waitFor(() => expect(calls.some((c) => c.path === '/api/projects')).toBe(true));
    expect(screen.queryByText('Webhooks')).toBeNull();
    expect(screen.queryByText('Outgoing Webhooks')).toBeNull();
    expect(calls.some((c) => c.path.startsWith('/api/webhooks'))).toBe(false);
  });
});
