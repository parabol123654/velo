import { describe, expect, it } from 'vitest';
import { renderToStaticMarkup } from 'react-dom/server';
import { MarkdownView } from './Markdown';

// The markdown POST /api/attachments returns: an image embed for the four
// inline types, a plain link for everything else (served as a download).
describe('upload markdown rendering', () => {
  it('renders a download as a link, not an image', () => {
    for (const name of ['x.svg', 'index.html', 'notes_v2.txt', 'a.png.svg', 'upload.bin']) {
      const url = `/api/attachments/0123abcd/${name}`;
      const html = renderToStaticMarkup(<MarkdownView content={`see [${name}](${url})\n`} />);
      expect(html).not.toContain('<img');
      expect(html).toContain(`href="${url}"`);
      expect(html).toContain(`>${name}</a>`);
    }
  });

  it('renders an inline image upload as an image', () => {
    const url = '/api/attachments/0123abcd/shot_1.png';
    const html = renderToStaticMarkup(<MarkdownView content={`![shot_1.png](${url})\n`} />);
    expect(html).toContain(`<img src="${url}" alt="shot_1.png"`);
  });

  it('renders the link and image on one line separately', () => {
    const html = renderToStaticMarkup(
      <MarkdownView content={'![a.png](/api/attachments/1/a.png) [b.svg](/api/attachments/2/b.svg)'} />
    );
    expect((html.match(/<img/g) || []).length).toBe(1);
    expect(html).toContain('href="/api/attachments/2/b.svg"');
  });
});
