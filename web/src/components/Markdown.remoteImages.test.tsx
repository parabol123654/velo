import { describe, expect, it } from 'vitest';
import { renderToStaticMarkup } from 'react-dom/server';
import { MarkdownView } from './Markdown';

// Remote images would reveal viewers' IP addresses, so only Velo's own paths
// render as images; any other image shows as a link (Known gap 13).
describe('MarkdownView images', () => {
  const render = (md: string) => renderToStaticMarkup(<MarkdownView content={md} />);

  it('renders an upload path as an image', () => {
    const html = render('![shot](/api/uploads/abc.png)');
    expect(html).toContain('<img');
    expect(html).toContain('src="/api/uploads/abc.png"');
  });

  for (const url of ['https://github.com/x.png', 'http://example.com/x.png', '//evil.example/x.png', '/\\evil.example/x.png', '/\t/evil.example/x.png', '/\r/evil.example/x.png']) {
    it(`shows ${url} as a link, not an image`, () => {
      const html = render(`![shot](${url})`);
      expect(html).not.toContain('<img');
      expect(html).toContain('href="');
      expect(html).toContain('shot');
    });
  }
});
