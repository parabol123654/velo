// @vitest-environment jsdom
// QA: the System / Light / Dark theme switch in the whole app, against a
// small fake API (the same shape as App.ui.test.tsx).
import { StrictMode } from 'react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { act, cleanup, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { App } from './App';
import type { Issue } from './api';

const me = { id: 'u1', email: 'me@velo.dev', name: 'Me', role: 'admin', created_at: '' };
const project = { id: 'p1', key: 'DEV', name: 'Dev', description: '', issue_seq: 1, issue_count: 1, open_issue_count: 1, created_at: '' };
const todo = { id: 's1', project_id: 'p1', name: 'Todo', category: 'unstarted', color: '#888', position: 1 };
const alpha = {
  id: 'i1', project_id: 'p1', project_key: 'DEV', number: 1, identifier: 'DEV-1', title: 'Alpha', description: '',
  state_id: 's1', state_name: 'Todo', state_category: 'unstarted', state_color: '#888', priority: 0,
  creator_id: 'u1', creator_name: 'Me', position: 1000, labels: [], sub_issue_count: 0, sub_issue_done_count: 0,
  comment_count: 0, blocked_by_count: 0, created_at: '', updated_at: '',
} as unknown as Issue;

let loggedIn = true;
let hangAuth = false;

const json = (status: number, body: unknown) =>
  new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });

async function fakeFetch(input: RequestInfo | URL, init?: RequestInit): Promise<Response> {
  const url = new URL(String(input), 'http://velo.test');
  const method = init?.method ?? 'GET';
  const path = url.pathname;
  if (path === '/api/auth/status') {
    if (hangAuth) return new Promise(() => {});
    return json(200, { has_users: true, user: loggedIn ? me : null });
  }
  if (path === '/api/projects') return json(200, [project]);
  if (path === '/api/users') return json(200, [me]);
  if (path === '/api/filters' && method === 'GET') return json(200, []);
  if (path === '/api/projects/DEV') return json(200, { project, states: [todo], labels: [], cycles: [] });
  if (path === '/api/search') return json(200, []);
  if (path === '/api/issues' && method === 'GET') return json(200, [alpha]);
  if (path === '/api/issues/DEV-1') return json(200, { issue: alpha, comments: [], activities: [] });
  if (path === '/api/tokens' || path === '/api/invites' || path === '/api/webhooks') return json(200, []);
  return json(404, { error: `fake API: no ${method} ${path}` });
}

class FakeEventSource {
  onmessage: ((e: MessageEvent) => void) | null = null;
  onerror: (() => void) | null = null;
  addEventListener() {}
  close() {}
}

// A controllable OS theme: counts live `change` listeners across all the
// MediaQueryList objects the app asks for.
function fakeOS(initialDark: boolean, opts: { noAddEventListener?: boolean } = {}) {
  const os = { dark: initialDark, listeners: new Set<() => void>(), adds: 0, removes: 0 };
  vi.stubGlobal('matchMedia', (q: string) => {
    const mq: Record<string, unknown> = {
      media: q,
      get matches() {
        return q === '(prefers-color-scheme: dark)' && os.dark;
      },
      // Old Safari only has these.
      addListener: () => {},
      removeListener: () => {},
    };
    if (!opts.noAddEventListener) {
      mq.addEventListener = (type: string, f: () => void) => {
        if (type !== 'change') return;
        os.adds++;
        os.listeners.add(f);
      };
      mq.removeEventListener = (type: string, f: () => void) => {
        if (type !== 'change') return;
        os.removes++;
        os.listeners.delete(f);
      };
    }
    return mq;
  });
  const flip = (dark: boolean) =>
    act(() => {
      os.dark = dark;
      os.listeners.forEach((f) => f());
    });
  return { os, flip };
}

const html = document.documentElement;
const isDarkPage = () => html.classList.contains('dark');
const btn = (name: 'System theme' | 'Light theme' | 'Dark theme') => screen.getByRole('button', { name });
const pressed = () =>
  (['System theme', 'Light theme', 'Dark theme'] as const).filter((n) => btn(n).getAttribute('aria-pressed') === 'true');

async function renderBoard(strict = false) {
  const r = render(strict ? (
    <StrictMode>
      <App />
    </StrictMode>
  ) : (
    <App />
  ));
  await screen.findByText('Alpha');
  return r;
}

beforeEach(() => {
  loggedIn = true;
  hangAuth = false;
  vi.stubGlobal('fetch', vi.fn(fakeFetch));
  vi.stubGlobal('EventSource', FakeEventSource);
});

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
  localStorage.clear();
  html.classList.remove('dark');
});

describe('theme buttons (QA)', () => {
  it('exactly one button is pressed, inside the Theme group, and the group has the three buttons', async () => {
    fakeOS(false);
    await renderBoard();
    const group = screen.getByRole('group', { name: 'Theme' });
    for (const n of ['System theme', 'Light theme', 'Dark theme'] as const) expect(group.contains(btn(n))).toBe(true);
    expect(pressed()).toEqual(['System theme']);
    await userEvent.click(btn('Dark theme'));
    expect(pressed()).toEqual(['Dark theme']);
  });

  it('rapid switching ends on the last choice with storage, class and listeners in step', async () => {
    const { os, flip } = fakeOS(true);
    await renderBoard();
    const seq = ['Light theme', 'Dark theme', 'System theme', 'Light theme', 'System theme', 'Dark theme', 'Light theme'] as const;
    for (let round = 0; round < 3; round++) for (const n of seq) await userEvent.click(btn(n));
    expect(pressed()).toEqual(['Light theme']);
    expect(localStorage.getItem('velo-theme')).toBe('light');
    expect(isDarkPage()).toBe(false);
    expect(os.listeners.size).toBe(0);
    expect(os.adds).toBe(os.removes);
    flip(true);
    expect(isDarkPage()).toBe(false); // Light ignores the OS
  });

  it('rapid switching with no await between clicks still settles', async () => {
    const { os } = fakeOS(false);
    await renderBoard();
    act(() => {
      btn('Dark theme').click();
      btn('System theme').click();
      btn('Light theme').click();
      btn('System theme').click();
    });
    expect(pressed()).toEqual(['System theme']);
    expect(localStorage.getItem('velo-theme')).toBeNull();
    expect(isDarkPage()).toBe(false);
    expect(os.listeners.size).toBe(1);
  });

  it('System → Light → OS flips → System picks up the current OS and follows it again', async () => {
    const { os, flip } = fakeOS(false);
    await renderBoard();
    await userEvent.click(btn('Light theme'));
    flip(true); // while on Light: nothing happens
    expect(isDarkPage()).toBe(false);
    await userEvent.click(btn('System theme'));
    expect(isDarkPage()).toBe(true); // the OS is dark now
    expect(os.listeners.size).toBe(1);
    flip(false);
    expect(isDarkPage()).toBe(false);
    flip(true);
    expect(isDarkPage()).toBe(true);
  });

  it('Dark → OS flips both ways → stays dark', async () => {
    const { flip } = fakeOS(false);
    await renderBoard();
    await userEvent.click(btn('Dark theme'));
    flip(true);
    flip(false);
    expect(isDarkPage()).toBe(true);
  });

  it('under StrictMode only one OS listener is live, and none after unmount', async () => {
    const { os, flip } = fakeOS(false);
    const r = await renderBoard(true);
    expect(os.listeners.size).toBe(1);
    flip(true);
    expect(isDarkPage()).toBe(true);
    await userEvent.click(btn('Light theme'));
    expect(os.listeners.size).toBe(0);
    await userEvent.click(btn('System theme'));
    expect(os.listeners.size).toBe(1);
    r.unmount();
    expect(os.listeners.size).toBe(0);
    expect(os.adds).toBe(os.removes);
  });

  it('remounting many times does not pile up listeners', async () => {
    const { os } = fakeOS(false);
    for (let i = 0; i < 4; i++) {
      const r = await renderBoard(i % 2 === 0);
      expect(os.listeners.size).toBe(1);
      r.unmount();
      expect(os.listeners.size).toBe(0);
    }
  });

  it('an OS change after unmount does not touch the page', async () => {
    const { flip } = fakeOS(false);
    const r = await renderBoard();
    r.unmount();
    html.classList.remove('dark');
    flip(true);
    expect(isDarkPage()).toBe(false);
  });

  it('a matchMedia without addEventListener (old Safari) does not crash the app', async () => {
    fakeOS(true, { noAddEventListener: true });
    await renderBoard();
    expect(isDarkPage()).toBe(true);
    await userEvent.click(btn('Light theme'));
    await userEvent.click(btn('System theme'));
    expect(isDarkPage()).toBe(true);
  });

  it('no matchMedia at all: System is light and the buttons still work', async () => {
    vi.stubGlobal('matchMedia', undefined);
    await renderBoard();
    expect(isDarkPage()).toBe(false);
    await userEvent.click(btn('Dark theme'));
    expect(isDarkPage()).toBe(true);
    await userEvent.click(btn('System theme'));
    expect(isDarkPage()).toBe(false);
  });
});

describe('theme with blocked storage (QA)', () => {
  it('setItem/removeItem throwing: the theme still changes for this page', async () => {
    fakeOS(false);
    vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => {
      throw new DOMException('quota', 'QuotaExceededError');
    });
    vi.spyOn(Storage.prototype, 'removeItem').mockImplementation(() => {
      throw new DOMException('denied', 'SecurityError');
    });
    await renderBoard();
    await userEvent.click(btn('Dark theme'));
    expect(isDarkPage()).toBe(true);
    expect(pressed()).toEqual(['Dark theme']);
    await userEvent.click(btn('System theme'));
    expect(isDarkPage()).toBe(false);
    expect(pressed()).toEqual(['System theme']);
  });

  it('getItem throwing at start: System, following the OS', async () => {
    fakeOS(true);
    vi.spyOn(Storage.prototype, 'getItem').mockImplementation(() => {
      throw new DOMException('denied', 'SecurityError');
    });
    await renderBoard();
    expect(pressed()).toEqual(['System theme']);
    expect(isDarkPage()).toBe(true);
  });

  it('junk in storage at start is cleaned to System', async () => {
    fakeOS(false);
    localStorage.setItem('velo-theme', 'purple');
    await renderBoard();
    expect(pressed()).toEqual(['System theme']);
    expect(localStorage.getItem('velo-theme')).toBeNull();
  });
});

describe('theme while overlays are open (QA)', () => {
  it('the palette action, run with the keyboard (ArrowUp wraps to it, Enter), cycles and closes the palette', async () => {
    fakeOS(false);
    await renderBoard();
    await userEvent.keyboard('{Control>}k{/Control}');
    await screen.findByRole('button', { name: /Next Theme/ });
    await userEvent.keyboard('{ArrowUp}{Enter}');
    await waitFor(() => expect(screen.queryByRole('button', { name: /Next Theme/ })).toBeNull());
    expect(pressed()).toEqual(['Light theme']);
    expect(isDarkPage()).toBe(false);
    // Enter in the palette must not also open the focused issue.
    expect(screen.queryByRole('dialog')).toBeNull();
    expect(screen.queryByText(/No comments|Activity/)).toBeNull();
  });

  it('switching from the palette while the settings modal is open keeps the modal and changes the theme', async () => {
    fakeOS(false);
    await renderBoard();
    await userEvent.click(screen.getByRole('button', { name: /Settings, Tokens & MCP/ }));
    const before = document.body.innerHTML.length;
    expect(before).toBeGreaterThan(0);
    await userEvent.keyboard('{Control>}k{/Control}');
    await userEvent.click(await screen.findByRole('button', { name: /Next Theme/ }));
    await userEvent.keyboard('{Control>}k{/Control}');
    await userEvent.click(await screen.findByRole('button', { name: /Next Theme/ }));
    expect(localStorage.getItem('velo-theme')).toBe('dark');
    expect(isDarkPage()).toBe(true);
    expect(screen.getAllByText(/API Tokens|Tokens/).length).toBeGreaterThan(0);
  });

  it('theme buttons still work while the issue drawer is open', async () => {
    fakeOS(false);
    await renderBoard();
    await userEvent.click(screen.getByText('Alpha'));
    await userEvent.click(btn('Dark theme'));
    expect(isDarkPage()).toBe(true);
    expect(pressed()).toEqual(['Dark theme']);
  });
});

describe('theme keyboard access (QA)', () => {
  it('the theme buttons are reachable with Tab', async () => {
    fakeOS(false);
    await renderBoard();
    const targets = new Set([btn('System theme'), btn('Light theme'), btn('Dark theme')]);
    const seen = new Set<Element>();
    (document.activeElement as HTMLElement | null)?.blur();
    for (let i = 0; i < 200 && seen.size < 3; i++) {
      await userEvent.tab();
      if (targets.has(document.activeElement as HTMLButtonElement)) seen.add(document.activeElement!);
    }
    expect(seen.size).toBe(3);
  });

  it('Space on a focused theme button picks that theme', async () => {
    fakeOS(false);
    await renderBoard();
    btn('Dark theme').focus();
    await userEvent.keyboard(' ');
    expect(pressed()).toEqual(['Dark theme']);
    expect(isDarkPage()).toBe(true);
  });

  it('Enter on a focused theme button picks that theme (and does not open an issue)', async () => {
    fakeOS(false);
    await renderBoard();
    btn('Dark theme').focus();
    await userEvent.keyboard('{Enter}');
    expect(pressed()).toEqual(['Dark theme']);
    expect(isDarkPage()).toBe(true);
  });

  it('Enter on a focused theme button does not open the focused issue instead', async () => {
    fakeOS(false);
    await renderBoard();
    btn('Light theme').focus();
    await userEvent.keyboard('{Enter}');
    await new Promise((r) => setTimeout(r, 50));
    const fetched = vi.mocked(fetch).mock.calls.map(([u]) => String(u));
    expect(fetched.filter((u) => u.includes('/api/issues/DEV-1'))).toEqual([]);
  });
});

describe('theme outside the board (QA)', () => {
  it('the boot screen has light and dark colors, and a saved Dark theme is applied during boot', async () => {
    hangAuth = true;
    fakeOS(false);
    localStorage.setItem('velo-theme', 'dark');
    render(<App />);
    const boot = screen.getByText('Loading Velo...');
    expect(boot.className).toMatch(/\bbg-zinc-50\b/);
    expect(boot.className).toMatch(/\bdark:bg-zinc-950\b/);
    expect(boot.className).not.toMatch(/(^|\s)bg-zinc-9\d0(\s|$)/);
    await waitFor(() => expect(isDarkPage()).toBe(true));
  });

  it('the sign-in screen gets the saved theme too', async () => {
    loggedIn = false;
    fakeOS(true);
    localStorage.setItem('velo-theme', 'light');
    render(<App />);
    await screen.findByRole('button', { name: /sign in|log in/i });
    expect(isDarkPage()).toBe(false);
  });

  it('in Light, nothing in the page carries a dark class (no hard-coded dark state left)', async () => {
    fakeOS(true);
    localStorage.setItem('velo-theme', 'light');
    await renderBoard();
    await userEvent.click(screen.getByText('Alpha'));
    expect(isDarkPage()).toBe(false);
    expect(document.querySelectorAll('.dark').length).toBe(0);
    expect(document.querySelector('.light')).toBeNull();
  });

  it('a page loaded with an old "light" class on <html> but no saved theme follows the OS', async () => {
    // Before this change the app read classList 'light'; make sure nothing still does.
    fakeOS(true);
    html.classList.add('light');
    try {
      await renderBoard();
      expect(isDarkPage()).toBe(true);
      expect(pressed()).toEqual(['System theme']);
    } finally {
      html.classList.remove('light');
    }
  });
});
