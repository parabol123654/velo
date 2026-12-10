// @vitest-environment jsdom
// QA for Known gap 13: Markdown shows an image only when the browser would
// load it from Velo itself. These tests render into a real (jsdom) document
// and resolve each <img>'s src as the browser does (jsdom's own URL parser,
// not the one Markdown.tsx uses), so a disagreement between the two shows up.
import { afterEach, describe, expect, it } from 'vitest';
import { cleanup, render } from '@testing-library/react';
import { MarkdownView } from './Markdown';

afterEach(cleanup);

function mount(md: string) {
  const { container } = render(<MarkdownView content={md} />);
  return container;
}

// Every image the document would load is on the page's own origin, and no
// link uses a scheme other than http(s) (javascript:, data:, vbscript: ...).
function assertSafe(container: HTMLElement, label: string) {
  for (const img of Array.from(container.querySelectorAll('img'))) {
    const resolved = new URL(img.src); // jsdom resolves against document.baseURI
    expect(resolved.origin, `${label}: img src ${JSON.stringify(img.getAttribute('src'))}`).toBe(window.location.origin);
  }
  for (const el of Array.from(container.querySelectorAll('[src], [srcset], [style]'))) {
    if (el.tagName !== 'IMG') {
      expect(el.getAttribute('src') ?? '', `${label}: non-img src on ${el.tagName}`).toBe('');
    }
    expect(el.getAttribute('srcset'), `${label}: srcset`).toBeNull();
    expect(el.getAttribute('style') ?? '', `${label}: style url()`).not.toMatch(/url\(/i);
  }
  for (const a of Array.from(container.querySelectorAll('a'))) {
    // An href the parser rejects is inert (the browser does not navigate).
    let protocol = 'http:';
    try {
      protocol = new URL(a.href).protocol;
    } catch {
      expect(a.getAttribute('href') ?? '', `${label}: inert link`).toMatch(/^\//);
    }
    expect(['http:', 'https:'], `${label}: link ${JSON.stringify(a.getAttribute('href'))}`).toContain(protocol);
  }
}

const imgs = (c: HTMLElement) => c.querySelectorAll('img').length;

describe('Markdown remote images (QA)', () => {
  const remote = [
    '//evil.example/x.png',
    '///evil.example/x.png',
    '/\\evil.example/x.png',
    '/\\\\evil.example/x.png',
    '/\t/evil.example/x.png',
    '/\r/evil.example/x.png',
    '/\t\t\r/evil.example/x.png',
    '/\t\\evil.example/x.png',
    '//\tevil.example/x.png',
    '//user:pass@evil.example/x.png',
    '//evil.example:8080/x.png',
    '//127.0.0.1/x.png',
    '//[::1]/x.png',
    '//0x7f.1/x.png',
    '//xn--evil-q8a.example/x.png',
    '//éévil.example/x.png',
    '//EVIL.EXAMPLE/x.png',
    'https://evil.example/x.png',
    'http://evil.example/x.png',
  ];
  for (const url of remote) {
    it(`does not render ${JSON.stringify(url)} as an image`, () => {
      const c = mount(`![shot](${url})`);
      expect(imgs(c)).toBe(0);
      assertSafe(c, url);
    });
  }

  // Look-alike slashes and encodings are path characters, not separators: the
  // image stays on Velo (rendering it is fine, as long as it is same-origin).
  const lookalikes = [
    '/%2F/evil.example/x.png',
    '/%2f%2fevil.example/x.png',
    '/%5C/evil.example/x.png',
    '/∕/evil.example/x.png', // division slash
    '/⁄/evil.example/x.png', // fraction slash
    '/／/evil.example/x.png', // fullwidth solidus
    '/＼/evil.example/x.png', // fullwidth reverse solidus
    '/﹨/evil.example/x.png', // small reverse solidus
    '/⧸/evil.example/x.png', // big solidus
    '/​/evil.example/x.png', // zero width space
    '/ /evil.example/x.png',
    '/\u0000/evil.example/x.png',
    '/\u000B/evil.example/x.png',
    '/\u000C/evil.example/x.png',
    '/\u001F/evil.example/x.png',
    '/ /evil.example/x.png',
    '/../..//evil.example/x.png',
    '/./\\/evil.example/x.png',
    '/api/attachments/abc/x.png#//evil.example',
    '/api/attachments/abc/x.png?u=https://evil.example/',
    '/@evil.example/x.png',
    '/:@evil.example/x.png',
  ];
  for (const url of lookalikes) {
    it(`keeps ${JSON.stringify(url)} on Velo`, () => {
      assertSafe(mount(`![shot](${url})`), url);
    });
  }

  it('renders an ordinary upload path as one same-origin image', () => {
    const c = mount('![shot](/api/attachments/0123abcd/shot.png)');
    expect(imgs(c)).toBe(1);
    expect(c.querySelector('img')!.getAttribute('src')).toBe('/api/attachments/0123abcd/shot.png');
    assertSafe(c, 'upload');
  });

  it('keeps the remote image as a link carrying its alt text, or the URL when alt is empty', () => {
    let c = mount('![a <b>bold</b> alt](https://evil.example/x.png)');
    expect(imgs(c)).toBe(0);
    const a = c.querySelector('a')!;
    expect(a.textContent).toBe('a <b>bold</b> alt');
    expect(a.querySelector('b')).toBeNull();
    expect(a.getAttribute('rel')).toContain('noreferrer');
    c = mount('![](//evil.example/x.png)');
    expect(imgs(c)).toBe(0);
    expect(c.querySelector('a')!.textContent).toBe('//evil.example/x.png');
  });

  const schemes = [
    '![x](javascript:alert`1`)',
    '![x](JaVaScRiPt:alert`1`)',
    '![x](\tjavascript:alert`1`)',
    '![x](java\tscript:alert`1`)',
    '![x](data:image/svg+xml;base64,PHN2Zz48L3N2Zz4=)',
    '![x](DATA:image/png;base64,iVBORw0KGgo=)',
    '![x](vbscript:msgbox)',
    '![x](HTTPS://evil.example/x.png)',
    '![x](Http://evil.example/x.png)',
    '![x]( //evil.example/x.png)',
    '![x]( //evil.example/x.png)',
    '![x](\\\\evil.example\\x.png)',
    '![x](\\/evil.example/x.png)',
    '![x](file:///etc/passwd)',
    '![x](blob:https://evil.example/uuid)',
    '[x](javascript:alert`1`)',
    '[x](JAVASCRIPT:alert`1`)',
    '[x](data:text/html,<script>alert`1`</script>)',
    '[x](vbscript:msgbox)',
    '[x](/\tjavascript:alert`1`)',
  ];
  for (const md of schemes) {
    it(`renders no image and no unsafe link for ${JSON.stringify(md)}`, () => {
      const c = mount(md);
      expect(imgs(c)).toBe(0);
      assertSafe(c, md);
    });
  }

  const nested = [
    '[![a](/ok.png)](//evil.example/x.png)',
    '[![a](//evil.example/x.png)](/ok)',
    '![![a](//evil.example/x.png)](/ok.png)',
    '![a](/ok.png](//evil.example/x.png)',
    '![a](b](//evil.example/x.png)',
    '![a]](//evil.example/x.png)',
    '![[a]](//evil.example/x.png)',
    '!![a](//evil.example/x.png)',
    '![a](//evil.example/x.png))',
    '![a]((//evil.example/x.png))',
    '![a](/ok.png)![b](//evil.example/x.png)![c](/\\evil.example/y.png)',
    '**![a](//evil.example/x.png)**',
    '`x`![a](//evil.example/x.png)`y`',
    '# ![a](//evil.example/x.png)',
    '## ![a](//evil.example/x.png)',
    '### ![a](//evil.example/x.png)',
    '> ![a](//evil.example/x.png)',
    '- ![a](//evil.example/x.png)',
    '* ![a](//evil.example/x.png)',
    '- [ ] ![a](//evil.example/x.png)',
    '- [x] ![a](/\t/evil.example/x.png)',
    '```\n![a](/ok.png)\n```',
  ];
  for (const md of nested) {
    it(`never loads a remote image from ${JSON.stringify(md)}`, () => {
      assertSafe(mount(md), md);
    });
  }

  it('renders the local image and links the remote ones on one line', () => {
    const c = mount('![a](/ok.png) ![b](//evil.example/x.png) ![c](/\\evil.example/y.png)');
    expect(imgs(c)).toBe(1);
    expect(c.querySelector('img')!.getAttribute('src')).toBe('/ok.png');
    expect(Array.from(c.querySelectorAll('a')).map((a) => a.textContent)).toEqual(['', 'b', 'c']);
  });

  it('a code fence shows an image as text', () => {
    const c = mount('```\n![a](/ok.png)\n```');
    expect(imgs(c)).toBe(0);
    expect(c.textContent).toContain('![a](/ok.png)');
  });

  it('handles very long URLs', () => {
    const long = 'a'.repeat(200_000);
    let c = mount(`![x](/${long}.png)`);
    expect(imgs(c)).toBe(1);
    assertSafe(c, 'long local');
    c = mount(`![x](//${long}.example/x.png)`);
    expect(imgs(c)).toBe(0);
    assertSafe(c, 'long remote host');
    c = mount(`![x](/\\${long}.example/x.png)`);
    expect(imgs(c)).toBe(0);
    c = mount(`![${long}](//evil.example/x.png)`);
    expect(imgs(c)).toBe(0);
    expect(c.querySelector('a')!.textContent).toHaveLength(long.length);
  });

  it('a URL the parser rejects (bad host) is not an image', () => {
    for (const url of ['//[/x.png', '//a b/x.png', '//%/x.png', '//evil.example:99999/x.png', '/\\[::/x.png']) {
      const c = mount(`![x](${url})`);
      expect(imgs(c), url).toBe(0);
      assertSafe(c, url);
    }
  });

  // Deterministic fuzz: URLs built from separator-like pieces. Whatever
  // Markdown decides, every image it renders resolves to the page's origin.
  it('fuzz: every rendered image is same-origin', () => {
    const pieces = ['/', '\\', '\t', '\r', ' ', '%2F', '%5C', '∕', '／', ':', '@', '.', '..', '#', '?', 'evil.example', 'http:', 'HTTPS:', '\u0000', ' ', 'javascript:'];
    let seed = 1234567;
    const rand = (n: number) => {
      seed = (seed * 1103515245 + 12345) & 0x7fffffff;
      return seed % n;
    };
    for (let i = 0; i < 1500; i++) {
      let url = '/';
      const len = 1 + rand(6);
      for (let j = 0; j < len; j++) url += pieces[rand(pieces.length)];
      url += '/x.png';
      const c = mount(`![f](${url}) [l](${url})`);
      assertSafe(c, url);
      cleanup();
    }
    // 1,500 renders take about 2 s alone, and passed the default 5 s limit
    // while make check or make race loaded the machine.
  }, 30_000);
});
