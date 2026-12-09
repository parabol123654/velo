// QA for the woff2 font (gap 31): index.css and the built web/dist point at
// woff2 only, no TTF is shipped, and the woff2 files are whole fonts (not a
// subset that lost the Vietnamese letters the font is chosen for).
import { describe, expect, it } from 'vitest';

// The web tsconfig has no Node types, so Node's modules load untyped (as in
// monochrome.css.qa.test.ts) behind the few signatures used here.
interface Buf extends Uint8Array {
  readUInt16BE(o: number): number;
  readUInt32BE(o: number): number;
  readInt16BE(o: number): number;
  toString(enc?: string): string;
  subarray(a?: number, b?: number): Buf;
}
interface Dirent {
  name: string;
  isDirectory(): boolean;
}
const mod = async (name: string) => import(/* @vite-ignore */ name);
const fs: {
  existsSync(p: string): boolean;
  readdirSync(p: string, o?: { withFileTypes: true }): Dirent[];
  readFileSync(p: string): Buf;
} = await mod('node:fs');
const { join }: { join(...p: string[]): string } = await mod('node:path');
const { brotliDecompressSync }: { brotliDecompressSync(b: Buf): Buf } = await mod('node:zlib');
const { existsSync, readdirSync } = fs;
const readFileSync = fs.readFileSync;
const readText = (p: string) => fs.readFileSync(p).toString('utf8');

const web = join(new URL('..', import.meta.url).pathname);
const fontsDir = join(web, 'public/fonts');
const files = ['BeVietnamPro-Light.woff2', 'BeVietnamPro-Regular.woff2', 'BeVietnamPro-Medium.woff2'];

function walk(dir: string): string[] {
  return readdirSync(dir, { withFileTypes: true }).flatMap((e: Dirent) =>
    e.isDirectory() ? walk(join(dir, e.name)) : [join(dir, e.name)]
  );
}

// woff2 decodes the tables of a WOFF2 file that are stored untransformed
// (cmap and maxp always are) into tag -> bytes.
function woff2Tables(buf: Buf): Map<number, Buf> {
  expect(buf.subarray(0, 4).toString('latin1')).toBe('wOF2');
  expect(buf.readUInt32BE(8)).toBe(buf.length); // declared length matches the file
  const numTables = buf.readUInt16BE(12);
  const compressedSize = buf.readUInt32BE(20);
  let p = 48;
  const base128 = () => {
    let v = 0;
    for (let i = 0; i < 5; i++) {
      const b = buf[p++];
      v = v * 128 + (b & 0x7f);
      if (!(b & 0x80)) return v;
    }
    throw new Error('bad UIntBase128');
  };
  const dir: { tag: number; len: number }[] = [];
  for (let i = 0; i < numTables; i++) {
    const flags = buf[p++];
    let tag = flags & 0x3f;
    if (tag === 63) {
      p += 4;
      tag = -1; // an arbitrary tag: not one checked here
    }
    const version = (flags >> 6) & 3;
    const orig = base128();
    // glyf (10) and loca (11) are transformed at version 0; others at non-zero.
    const transformed = tag === 10 || tag === 11 ? version === 0 : version !== 0;
    const len = transformed ? base128() : orig;
    dir.push({ tag, len });
  }
  const data = brotliDecompressSync(buf.subarray(p, p + compressedSize));
  const out = new Map<number, Buf>();
  let off = 0;
  for (const t of dir) {
    out.set(t.tag, data.subarray(off, off + t.len));
    off += t.len;
  }
  return out;
}

// cmapHas says whether the font maps each code point to a glyph (format 4 or 12).
function cmapHas(cmap: Buf, cps: number[]): Record<string, boolean> {
  const n = cmap.readUInt16BE(2);
  const res: Record<string, boolean> = {};
  for (const cp of cps) res[String.fromCodePoint(cp)] = false;
  for (let i = 0; i < n; i++) {
    const off = cmap.readUInt32BE(4 + i * 8 + 4);
    const fmt = cmap.readUInt16BE(off);
    for (const cp of cps) {
      let gid = 0;
      if (fmt === 4 && cp <= 0xffff) {
        const segX2 = cmap.readUInt16BE(off + 6);
        const ends = off + 14;
        const starts = ends + segX2 + 2;
        const deltas = starts + segX2;
        const ranges = deltas + segX2;
        for (let s = 0; s < segX2 / 2; s++) {
          const end = cmap.readUInt16BE(ends + s * 2);
          if (cp > end) continue;
          const start = cmap.readUInt16BE(starts + s * 2);
          if (cp < start) break;
          const delta = cmap.readInt16BE(deltas + s * 2);
          const ro = cmap.readUInt16BE(ranges + s * 2);
          if (ro === 0) gid = (cp + delta) & 0xffff;
          else {
            const g = cmap.readUInt16BE(ranges + s * 2 + ro + (cp - start) * 2);
            gid = g ? (g + delta) & 0xffff : 0;
          }
          break;
        }
      } else if (fmt === 12) {
        const groups = cmap.readUInt32BE(off + 12);
        for (let g = 0; g < groups; g++) {
          const b = off + 16 + g * 12;
          const s = cmap.readUInt32BE(b);
          const e = cmap.readUInt32BE(b + 4);
          if (cp >= s && cp <= e) gid = cmap.readUInt32BE(b + 8) + (cp - s);
        }
      }
      if (gid) res[String.fromCodePoint(cp)] = true;
    }
  }
  return res;
}

describe('woff2 font (gap 31)', () => {
  it('index.css loads only the three woff2 files, with no TTF or other fallback', () => {
    const css = readText(join(web, 'src/index.css'));
    expect(css).not.toMatch(/\.ttf|truetype|\.otf|\.woff['")]/i);
    const urls = [...css.matchAll(/url\(([^)]*)\)/g)].map((m) => m[1]);
    expect(urls.sort()).toEqual(files.map((f) => `'/fonts/${f}'`).sort());
  });

  it('public/fonts holds no TTF any more', () => {
    expect(readdirSync(fontsDir, { withFileTypes: true }).map((d) => d.name).filter((f) => /\.(ttf|otf)$/i.test(f))).toEqual([]);
  });

  for (const f of files) {
    it(`${f} is a whole font with the Vietnamese letters`, () => {
      const tables = woff2Tables(readFileSync(join(fontsDir, f)));
      const maxp = tables.get(4)!;
      const glyphs = maxp.readUInt16BE(4);
      expect(glyphs).toBeGreaterThan(500); // a Latin-only subset has ~250
      const vi = 'ăâđêôơưĂÂĐÊÔƠƯàảãáạằẳẵắặầẩẫấậèẻẽéẹềểễếệìỉĩíịòỏõóọồổỗốộờởỡớợùủũúụừửữứựỳỷỹýỵ';
      const have = cmapHas(tables.get(0)!, [...vi, ...'AZaz09"#&@'].map((c) => c.codePointAt(0)!));
      expect(Object.entries(have).filter(([, ok]) => !ok).map(([c]) => c)).toEqual([]);
      // The parser can say no: the font has no CJK.
      expect(cmapHas(tables.get(0)!, [0x4e2d])).toEqual({ '中': false });
    });
  }

  it('the built web/dist ships no TTF and its CSS points at the woff2 files', () => {
    const dist = join(web, 'dist');
    if (!existsSync(join(dist, 'index.html'))) return; // not built here
    const all = walk(dist);
    expect(all.filter((f) => /\.(ttf|otf)$/i.test(f))).toEqual([]);
    for (const f of files) expect(existsSync(join(dist, 'fonts', f)), f).toBe(true);
    const css = all.filter((f) => f.endsWith('.css')).map(readText).join('\n');
    expect(css).not.toMatch(/\.ttf|truetype/i);
    for (const f of files) expect(css).toContain(`/fonts/${f}`);
    expect(css).toMatch(/format\(["']?woff2["']?\)/);
  });
});
