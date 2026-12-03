// @vitest-environment jsdom
// QA: the Settings import shows which issues the server left unassigned.
// The modal is rendered against a fake API; alert is a spy.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { SettingsModal } from './components/SettingsModal';
import { unassignedNotice, type User } from './api';

const me: User = { id: 'u1', email: 'me@velo.dev', name: 'Me', role: 'admin', created_at: '' } as User;
const json = (status: number, body: unknown) =>
  new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });

let importAnswer: () => Response;

beforeEach(() => {
  vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const path = new URL(String(input), 'http://velo.test').pathname;
    const method = init?.method ?? 'GET';
    if (path === '/api/projects/import' && method === 'POST') return importAnswer();
    if (path === '/api/tokens' || path === '/api/projects' || path === '/api/users' || path === '/api/invites') return json(200, []);
    return json(404, { error: `fake API: no ${method} ${path}` });
  }));
});

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

async function importFile(content: string) {
  const onRefresh = vi.fn();
  const onClose = vi.fn();
  const alertSpy = vi.spyOn(window, 'alert').mockImplementation(() => {});
  const { container } = render(
    <SettingsModal open onClose={onClose} currentUser={me} currentProject={null} labels={[]} onRefresh={onRefresh} />,
  );
  await userEvent.click(screen.getByText('Labels & Data Portability'));
  const input = container.querySelector('input[type="file"]') as HTMLInputElement;
  // jsdom's File has no text(); give the one the handler reads.
  const file = new File([content], 'b.json', { type: 'application/json' });
  Object.defineProperty(file, 'text', { value: async () => content });
  fireEvent.change(input, { target: { files: [file] } });
  return { onRefresh, onClose, alertSpy };
}

const bundle = '{"project":{"key":"NEW","name":"New"},"issues":[{"identifier":"O-1","title":"t","assignee":"x@y.z"}]}';

describe('Settings JSON import and unassigned issues', () => {
  it('alerts each unassigned issue, then refreshes and closes', async () => {
    importAnswer = () => json(201, { id: 'p9', key: 'NEW', name: 'New', unassigned: ['NEW-1: x@y.z', 'NEW-3: <b>bob</b>@y.z'] });
    const { onRefresh, onClose, alertSpy } = await importFile(bundle);
    await waitFor(() => expect(onClose).toHaveBeenCalled());
    expect(alertSpy).toHaveBeenCalledTimes(1);
    const msg = String(alertSpy.mock.calls[0][0]);
    expect(msg).toBe(unassignedNotice(['NEW-1: x@y.z', 'NEW-3: <b>bob</b>@y.z']));
    expect(msg).toContain('NEW-1: x@y.z\nNEW-3: <b>bob</b>@y.z');
    expect(onRefresh).toHaveBeenCalled();
  });

  it('does not alert when nothing was left unassigned (key absent, empty or null)', async () => {
    for (const extra of [{}, { unassigned: [] }, { unassigned: null }]) {
      importAnswer = () => json(201, { id: 'p9', key: 'NEW', name: 'New', ...extra });
      const { onClose, alertSpy } = await importFile(bundle);
      await waitFor(() => expect(onClose).toHaveBeenCalled());
      expect(alertSpy).not.toHaveBeenCalled();
      cleanup();
      vi.restoreAllMocks();
    }
  });

  it('shows the server error and does not close when the import is refused', async () => {
    importAnswer = () => json(400, { error: 'validation failed: invalid JSON body' });
    const { onRefresh, onClose, alertSpy } = await importFile(bundle.replace('"x@y.z"', '7'));
    await waitFor(() => expect(alertSpy).toHaveBeenCalled());
    expect(String(alertSpy.mock.calls[0][0])).toContain('invalid JSON body');
    expect(String(alertSpy.mock.calls[0][0])).not.toContain('unassigned');
    expect(onClose).not.toHaveBeenCalled();
    expect(onRefresh).not.toHaveBeenCalled();
  });
});
