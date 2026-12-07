import { describe, expect, it } from 'vitest';
import { isFaded, issueGlyph, stateGlyph } from './components/Glyph';
import indexHTML from '../index.html?raw';

// The UI follows the monochrome style: grayscale tokens only, one font,
// weights up to 500, sentence case, no shadows. This scans the UI source.
const sources = import.meta.glob(['./*.tsx', './components/*.tsx', './api.ts', '!./**/*.test.tsx'], {
  query: '?raw',
  import: 'default',
  eager: true,
}) as Record<string, string>;
const files: [string, string][] = [...Object.entries(sources), ['index.html', indexHTML]];

const forbidden: [string, RegExp][] = [
  ['a hue or palette color class', /\b(zinc|slate|gray|neutral|stone|indigo|violet|purple|rose|red|emerald|green|amber|yellow|orange|sky|blue|cyan|teal|pink|lime|fuchsia)-\d{2,3}\b/],
  ['a dark: color variant', /\bdark:(bg|text|border|ring|fill|stroke|divide|placeholder)-/],
  ['monospace', /\bfont-mono\b/],
  ['a weight above 500', /\bfont-(semibold|bold|extrabold|black)\b/],
  ['all caps', /\buppercase\b/],
  ['letter-spacing', /\btracking-(wide|wider|widest|tight|tighter)\b/],
  ['a shadow', /\bshadow(-(sm|md|lg|xl|2xl|inner))?\b(?!-none)/],
  ['a gradient', /\bbg-gradient-|\bbg-linear-/],
  ['a color from data', /backgroundColor:\s*(lb|st|l|s|label|state|iss|issue)\.|style=\{\{\s*color:/],
];

describe('monochrome style', () => {
  it('scans every UI file', () => {
    expect(files.length).toBeGreaterThan(10);
  });
  for (const [f, text] of files) {
    it(`${f} uses only the allowed styles`, () => {
      for (const [what, re] of forbidden) {
        const m = text.match(re);
        expect(m ? `${what}: ${m[0]}` : null).toBeNull();
      }
    });
  }
});

describe('color tokens', () => {
  it('are gray: R, G and B differ by at most 3', async () => {
    // Vitest turns CSS imports (even ?raw) into empty modules, so read the file.
    const fsModule = 'node:fs';
    const { readFileSync } = await import(/* @vite-ignore */ fsModule);
    const indexCSS: string = readFileSync(new URL('./index.css', import.meta.url), 'utf8');
    const hexes = indexCSS.match(/#[0-9a-fA-F]{6}\b/g) ?? [];
    expect(hexes.length).toBeGreaterThan(20);
    for (const h of hexes) {
      const [r, g, b] = [1, 3, 5].map((i) => parseInt(h.slice(i, i + 2), 16));
      expect(Math.max(r, g, b) - Math.min(r, g, b), h).toBeLessThanOrEqual(3);
    }
  });
});

describe('state glyphs', () => {
  it('map workflow categories to the vocabulary', () => {
    expect(stateGlyph('backlog')).toBe('not-started');
    expect(stateGlyph('unstarted')).toBe('ready');
    expect(stateGlyph('started', 'In Progress')).toBe('progress');
    expect(stateGlyph('started', 'In Review')).toBe('review');
    expect(stateGlyph('completed')).toBe('done');
    expect(stateGlyph('canceled')).toBe('stopped');
  });
  it('show unfinished blocked issues as blocked, and fade finished or blocked ones', () => {
    const base = { state_category: 'started' as const, state_name: 'In Progress', blocked_by_count: 0 };
    expect(issueGlyph(base)).toBe('progress');
    expect(issueGlyph({ ...base, blocked_by_count: 2 })).toBe('blocked');
    expect(issueGlyph({ ...base, state_category: 'completed', blocked_by_count: 2 })).toBe('done');
    expect(isFaded(base)).toBe(false);
    expect(isFaded({ ...base, blocked_by_count: 1 })).toBe(true);
    expect(isFaded({ ...base, state_category: 'canceled' })).toBe(true);
  });
});
