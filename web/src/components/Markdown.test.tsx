import { describe, expect, it } from 'vitest';
import { renderToStaticMarkup } from 'react-dom/server';
import { MarkdownView, checklistTarget, toggleChecklistLine } from './Markdown';

describe('toggleChecklistLine', () => {
  const doc = 'Intro\n- [ ] write spec\n  * [x] nested done\n- not a task';

  it('checks an unchecked item', () => {
    expect(toggleChecklistLine(doc, 1, false).split('\n')[1]).toBe('- [x] write spec');
  });

  it('unchecks a checked item and keeps indentation and bullet', () => {
    expect(toggleChecklistLine(doc, 2, true).split('\n')[2]).toBe('  * [ ] nested done');
  });

  it('leaves other lines untouched', () => {
    const out = toggleChecklistLine(doc, 1, false).split('\n');
    expect([out[0], out[2], out[3]]).toEqual(['Intro', '  * [x] nested done', '- not a task']);
  });

  it('does nothing on a line that is not a task', () => {
    expect(toggleChecklistLine(doc, 3, false)).toBe(doc);
  });
});

// The drawer sends this to POST /api/issues/{ref}/checklist, so the server
// flips the item on its own copy of the description (no lost edits).
describe('checklistTarget', () => {
  it('names the item by its text when the text is unique', () => {
    expect(checklistTarget('- [ ] write spec\n- [x] deploy', 1, true)).toEqual({ item: 'deploy', checked: false });
    expect(checklistTarget('- [ ] write spec\n- [x] deploy', 0, false)).toEqual({ item: 'write spec', checked: true });
  });

  it('uses the 1-based index when the text repeats (ignoring case)', () => {
    expect(checklistTarget('- [ ] test\n- [ ] Test', 1, false)).toEqual({ index: 2, checked: true });
  });

  it('uses the index when the item has no text', () => {
    expect(checklistTarget('- [ ] a\n- [ ]', 1, false)).toEqual({ index: 2, checked: true });
  });

  it('counts a line ending in \\r as a task, as the server does', () => {
    expect(checklistTarget('- [ ] x\r\n- [ ] x', 1, false)).toEqual({ index: 2, checked: true });
  });

  it('counts items as the server does: not inside code fences', () => {
    const doc = '```\n- [ ] x\n```\n- [ ] x\n- [ ] x';
    expect(checklistTarget(doc, 4, false)).toEqual({ index: 2, checked: true });
  });
});

describe('MarkdownView', () => {
  it('shows a placeholder for empty content', () => {
    expect(renderToStaticMarkup(<MarkdownView content="   " />)).toContain('No description provided.');
  });

  it('renders checklist items as checkboxes, disabled when read-only', () => {
    const html = renderToStaticMarkup(<MarkdownView content={'- [x] done\n- [ ] todo'} />);
    expect(html.match(/type="checkbox"/g)).toHaveLength(2);
    expect(html).toContain('checked=""');
    expect(html).toContain('disabled=""');
  });

  it('enables checkboxes when a toggle handler is given', () => {
    const html = renderToStaticMarkup(<MarkdownView content="- [ ] todo" onToggleChecklist={() => {}} />);
    expect(html).not.toContain('disabled=""');
  });

  it('renders fenced code verbatim without inline formatting', () => {
    const html = renderToStaticMarkup(<MarkdownView content={'```\n**not bold**\n```'} />);
    expect(html).toContain('<code>**not bold**</code>');
  });
});
