// The page theme: System follows the OS, Light and Dark are fixed. The choice
// is kept in localStorage; index.html applies it before the app loads, so the
// page does not flash the wrong theme. Keep the key and rule in step there.
export type Theme = 'system' | 'light' | 'dark';

const key = 'velo-theme';

export function loadTheme(): Theme {
  try {
    const t = localStorage.getItem(key);
    return t === 'light' || t === 'dark' ? t : 'system';
  } catch {
    return 'system';
  }
}

export function saveTheme(t: Theme) {
  try {
    if (t === 'system') localStorage.removeItem(key);
    else localStorage.setItem(key, t);
  } catch {
    // Storage blocked: the choice lasts until the page reloads.
  }
}

export const systemQuery = '(prefers-color-scheme: dark)';

export function isDark(t: Theme): boolean {
  if (t !== 'system') return t === 'dark';
  return typeof window.matchMedia === 'function' && window.matchMedia(systemQuery).matches;
}

export function applyTheme(t: Theme) {
  document.documentElement.classList.toggle('dark', isDark(t));
}
