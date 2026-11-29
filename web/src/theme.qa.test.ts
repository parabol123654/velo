// @vitest-environment jsdom
// QA: the inline script in index.html must pick the same theme as the app
// (loadTheme + isDark), or the page flashes one theme and then the other.
// @ts-expect-error -- the app has no vite/client types; Vite and Vitest resolve ?raw.
import html from '../index.html?raw';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { applyTheme, isDark, loadTheme, saveTheme } from './theme';

type Stored = 'dark' | 'light' | 'purple' | 'DARK' | '' | null | 'throws';
type OS = 'dark' | 'light' | 'no-matchMedia';

function fakeStorage(value: Stored) {
  if (value === 'throws') {
    return {
      getItem: () => {
        throw new DOMException('denied', 'SecurityError');
      },
      setItem: () => {
        throw new DOMException('denied', 'SecurityError');
      },
      removeItem: () => {
        throw new DOMException('denied', 'SecurityError');
      },
    };
  }
  return {
    getItem: (k: string) => (k === 'velo-theme' ? value : null),
    setItem: () => {},
    removeItem: () => {},
  };
}

function fakeMatchMedia(os: OS) {
  if (os === 'no-matchMedia') return undefined;
  return (q: string) => ({
    matches: q === '(prefers-color-scheme: dark)' && os === 'dark',
    addEventListener() {},
    removeEventListener() {},
  });
}

// The inline <script> from the real index.html, run against a fake page: the
// names it uses (localStorage, matchMedia, document) are looked up on `scope`
// first, so a getter can throw and a missing matchMedia is a ReferenceError,
// as in a browser.
const inlineScript = (() => {
  const m = html.match(/<script>([\s\S]*?)<\/script>/);
  if (!m) throw new Error('no inline <script> in index.html');
  return m[1];
})();

function inlineScriptSaysDark(storage: Stored, os: OS): boolean {
  const root = document.createElement('html');
  const mm = fakeMatchMedia(os);
  const scope: Record<string, unknown> = {};
  Object.defineProperty(scope, 'localStorage', {
    get: () => {
      // Some browsers (blocked cookies) throw on the property access itself.
      if (storage === 'throws') throw new DOMException('denied', 'SecurityError');
      return fakeStorage(storage);
    },
  });
  Object.defineProperty(scope, 'document', { value: { documentElement: root } });
  Object.defineProperty(scope, 'matchMedia', {
    get: () => {
      if (!mm) throw new ReferenceError('matchMedia is not defined');
      return mm;
    },
  });
  new Function('scope', `with (scope) {\n${inlineScript}\n}`)(scope);
  return root.classList.contains('dark');
}

function appSaysDark(storage: Stored, os: OS): boolean {
  vi.stubGlobal('localStorage', fakeStorage(storage));
  vi.stubGlobal('matchMedia', fakeMatchMedia(os));
  try {
    return isDark(loadTheme());
  } finally {
    vi.unstubAllGlobals();
  }
}

afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
  document.documentElement.classList.remove('dark');
  localStorage.clear();
});

describe('index.html inline theme script (QA)', () => {
  const storages: Stored[] = ['dark', 'light', 'purple', 'DARK', '', null, 'throws'];
  const oses: OS[] = ['dark', 'light', 'no-matchMedia'];
  for (const s of storages) {
    for (const os of oses) {
      it(`agrees with the app for storage=${JSON.stringify(s)} os=${os}`, () => {
        expect(inlineScriptSaysDark(s, os)).toBe(appSaysDark(s, os));
      });
    }
  }

  it('the expected values, spelled out', () => {
    expect(inlineScriptSaysDark('dark', 'light')).toBe(true);
    expect(inlineScriptSaysDark('light', 'dark')).toBe(false);
    expect(inlineScriptSaysDark(null, 'dark')).toBe(true);
    expect(inlineScriptSaysDark(null, 'light')).toBe(false);
    expect(inlineScriptSaysDark('purple', 'dark')).toBe(true);
    expect(inlineScriptSaysDark('dark', 'no-matchMedia')).toBe(true);
    expect(inlineScriptSaysDark(null, 'no-matchMedia')).toBe(false);
  });

  it('is a classic (not module) script placed before the module script, with no dark class hard-coded on <html>', () => {
    const inline = html.indexOf('<script>');
    const mod = html.indexOf('<script type="module"');
    expect(inline).toBeGreaterThan(-1);
    expect(mod).toBeGreaterThan(inline);
    expect(html.indexOf('<head>')).toBeLessThan(inline);
    expect(inline).toBeLessThan(html.indexOf('</head>'));
    expect(html).not.toMatch(/<html[^>]*class="[^"]*\bdark\b/);
    // The key in the script is the one theme.ts uses.
    saveTheme('dark');
    expect(localStorage.getItem('velo-theme')).toBe('dark');
    expect(html).toContain("localStorage.getItem('velo-theme')");
  });

  it('the body has both light and dark colors', () => {
    const body = html.match(/<body class="([^"]*)"/)![1].split(/\s+/);
    expect(body).toEqual(expect.arrayContaining(['bg-zinc-50', 'dark:bg-zinc-950', 'text-zinc-900', 'dark:text-zinc-100']));
  });
});

describe('theme.ts edge cases (QA)', () => {
  it('removeItem throwing on System does not throw', () => {
    vi.spyOn(Storage.prototype, 'removeItem').mockImplementation(() => {
      throw new Error('denied');
    });
    expect(() => saveTheme('system')).not.toThrow();
  });

  it('the localStorage property itself throwing on access is treated as system', () => {
    const own = Object.getOwnPropertyDescriptor(window, 'localStorage');
    Object.defineProperty(window, 'localStorage', {
      configurable: true,
      get: () => {
        throw new DOMException('denied', 'SecurityError');
      },
    });
    try {
      expect(loadTheme()).toBe('system');
      expect(() => saveTheme('dark')).not.toThrow();
    } finally {
      if (own) Object.defineProperty(window, 'localStorage', own);
      else delete (window as unknown as { localStorage?: unknown }).localStorage;
    }
  });

  it('applyTheme is idempotent and does not touch other <html> classes', () => {
    vi.stubGlobal('matchMedia', fakeMatchMedia('light'));
    document.documentElement.classList.add('keep-me');
    applyTheme('dark');
    applyTheme('dark');
    expect([...document.documentElement.classList].filter((c) => c === 'dark')).toHaveLength(1);
    applyTheme('light');
    applyTheme('light');
    expect(document.documentElement.classList.contains('dark')).toBe(false);
    expect(document.documentElement.classList.contains('keep-me')).toBe(true);
    document.documentElement.classList.remove('keep-me');
  });

  it('values with spaces or other case are not accepted', () => {
    for (const v of ['dark ', ' light', 'Dark', 'LIGHT', 'system', 'null', 'undefined']) {
      localStorage.setItem('velo-theme', v);
      expect(loadTheme()).toBe('system');
    }
  });
});
