// QA for the monochrome redesign: the global CSS rules the brief depends on
// (reduced motion, focus ring, embedded fonts, tokens in both themes).
import { describe, expect, it } from 'vitest';

async function read(rel: string): Promise<Uint8Array> {
  // Vitest turns CSS imports into empty modules, so read the files directly.
  const fsModule = 'node:fs';
  const { readFileSync } = await import(/* @vite-ignore */ fsModule);
  return readFileSync(new URL(rel, import.meta.url));
}
const text = (b: Uint8Array) => new TextDecoder().decode(b);
const css = async (): Promise<string> => text(await read('./index.css'));

// block returns the body of the first `{ ... }` after the given start, with nesting.
function block(text: string, start: number): string {
  const open = text.indexOf('{', start);
  let depth = 0;
  for (let i = open; i < text.length; i++) {
    if (text[i] === '{') depth++;
    if (text[i] === '}' && --depth === 0) return text.slice(open + 1, i);
  }
  return '';
}

describe('global CSS', () => {
  it('turns off transitions and animations for prefers-reduced-motion', async () => {
    const t = await css();
    const at = t.indexOf('@media (prefers-reduced-motion: reduce)');
    expect(at).toBeGreaterThan(-1);
    const body = block(t, at);
    expect(body).toMatch(/animation:\s*none\s*!important/);
    expect(body).toMatch(/transition:\s*none\s*!important/);
    expect(body).toMatch(/\*::before/);
  });

  it('has a visible 2px focus ring and no rule hides focus outlines globally', async () => {
    const t = await css();
    const at = t.indexOf(':focus-visible');
    expect(at).toBeGreaterThan(-1);
    expect(block(t, at)).toMatch(/outline:\s*2px solid/);
    expect(t).not.toMatch(/:focus(-visible)?\s*\{[^}]*outline:\s*(none|0)/);
  });

  it('embeds Be Vietnam Pro at 300/400/500 only, and the font files are real woff2 (gap 31)', async () => {
    const t = await css();
    const faces: string[] = t.match(/@font-face\s*\{[^}]*\}/g) ?? [];
    expect(faces).toHaveLength(3);
    const weights = faces.map((f) => f.match(/font-weight:\s*(\d+)/)?.[1]).sort();
    expect(weights).toEqual(['300', '400', '500']);
    for (const f of faces) {
      expect(f).toMatch(/format\('woff2'\)/);
      const src = f.match(/url\('\/fonts\/([^']+)'\)/)![1];
      const bytes = await read(`../public/fonts/${src}`);
      expect(text(bytes.subarray(0, 4)), src).toBe('wOF2');
      expect(bytes.length).toBeGreaterThan(10_000);
    }
    expect(text(await read('../public/fonts/OFL.txt'))).toMatch(/SIL OPEN FONT LICENSE/i);
  });

  it('defines the same color tokens in light and dark', async () => {
    const t = await css();
    const vars = (body: string) => (body.match(/--[a-z-]+(?=\s*:)/g) ?? []).sort();
    const root = block(t, t.search(/:root\s*\{/));
    const dark = block(t, t.indexOf('.dark {'));
    expect(vars(root).length).toBeGreaterThan(5);
    expect(vars(dark).filter((v) => !v.startsWith('--font'))).toEqual(vars(root).filter((v) => !v.startsWith('--font')));
  });

  it('uses no hue in any color function (rgb/hsl/oklch) either', async () => {
    const t = await css();
    for (const m of t.matchAll(/rgba?\(\s*(\d+)[ ,]+(\d+)[ ,]+(\d+)/g)) {
      const [r, g, b] = [m[1], m[2], m[3]].map(Number);
      expect(Math.max(r, g, b) - Math.min(r, g, b), m[0]).toBeLessThanOrEqual(3);
    }
    for (const m of t.matchAll(/oklch\(\s*[\d.]+%?\s+([\d.]+)/g)) expect(Number(m[1]), m[0]).toBeLessThan(0.01);
    expect(t).not.toMatch(/hsla?\(\s*\d+[ ,]+[1-9]\d*%/);
    expect(t).not.toMatch(/box-shadow:\s*(?!none)/);
  });
});
