// @vitest-environment jsdom
// The theme setting: System (follow the OS), Light or Dark, remembered in
// localStorage; storage that throws or holds junk means System.
import { afterEach, describe, expect, it, vi } from 'vitest';
import { applyTheme, isDark, loadTheme, saveTheme } from './theme';

function fakeSystem(dark: boolean) {
  vi.stubGlobal('matchMedia', (q: string) => ({ matches: q === '(prefers-color-scheme: dark)' && dark }));
}

afterEach(() => {
  localStorage.clear();
  document.documentElement.classList.remove('dark');
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe('theme', () => {
  it('defaults to system and remembers a choice', () => {
    expect(loadTheme()).toBe('system');
    saveTheme('light');
    expect(loadTheme()).toBe('light');
    saveTheme('dark');
    expect(loadTheme()).toBe('dark');
  });

  it('treats junk or unreadable storage as system', () => {
    localStorage.setItem('velo-theme', 'purple');
    expect(loadTheme()).toBe('system');
    vi.spyOn(Storage.prototype, 'getItem').mockImplementation(() => {
      throw new Error('denied');
    });
    expect(loadTheme()).toBe('system');
    vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => {
      throw new Error('denied');
    });
    expect(() => saveTheme('dark')).not.toThrow();
  });

  it('system follows the OS; light and dark do not', () => {
    fakeSystem(true);
    expect(isDark('system')).toBe(true);
    expect(isDark('light')).toBe(false);
    fakeSystem(false);
    expect(isDark('system')).toBe(false);
    expect(isDark('dark')).toBe(true);
  });

  it('is light when the browser cannot tell the OS theme', () => {
    vi.stubGlobal('matchMedia', undefined);
    expect(isDark('system')).toBe(false);
  });

  it('applyTheme sets the dark class on the page', () => {
    fakeSystem(false);
    applyTheme('dark');
    expect(document.documentElement.classList.contains('dark')).toBe(true);
    applyTheme('system');
    expect(document.documentElement.classList.contains('dark')).toBe(false);
  });
});
