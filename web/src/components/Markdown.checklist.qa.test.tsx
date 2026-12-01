// @vitest-environment jsdom
// QA (fix/checklist-toggle-atomic): the target each rendered checkbox sends to
// POST /api/issues/{ref}/checklist must name that same item on the server
// (internal/db/checklist.go).
import { afterEach, describe, expect, it } from 'vitest';
import { cleanup, fireEvent, render, screen } from '@testing-library/react';
import { MarkdownView, checklistTarget, type ChecklistTarget } from './Markdown';

afterEach(cleanup);

// Clicks every rendered checkbox and returns the targets sent.
function targetsOf(content: string): ChecklistTarget[] {
  const sent: ChecklistTarget[] = [];
  render(<MarkdownView content={content} onToggleChecklist={(_, t) => sent.push(t)} />);
  for (const box of screen.queryAllByRole('checkbox')) fireEvent.click(box);
  cleanup();
  return sent;
}

describe('checklistTarget QA', () => {
  it('sends the raw Markdown text, not the rendered label', () => {
    expect(targetsOf('- [ ] **deploy** to `prod`')).toEqual([{ index: 1, expect: '**deploy** to `prod`', checked: true }]);
  });

  it('handles * bullets, nesting and uppercase X', () => {
    expect(targetsOf('* [ ] a\n    - [X] b\n\t* [x] c')).toEqual([
      { index: 1, expect: 'a', checked: true },
      { index: 2, expect: 'b', checked: false },
      { index: 3, expect: 'c', checked: false },
    ]);
  });

  it('shows a checkbox for task lines ending in \\r (CRLF text), which the server counts', () => {
    // Pre-existing in the renderer: its (.*)$ does not match \r, so a CRLF
    // description shows no boxes at all although the server has 2 items.
    expect(targetsOf('- [ ] a\r\n- [ ] b\r\n')).toEqual([
      { index: 1, expect: 'a', checked: true },
      { index: 2, expect: 'b', checked: true },
    ]);
  });

  it('a text that is a substring of another item names its own item', () => {
    expect(targetsOf('- [ ] test\n- [ ] test docs')).toEqual([
      { index: 1, expect: 'test', checked: true },
      { index: 2, expect: 'test docs', checked: true },
    ]);
  });

  it('duplicates differing only in case or surrounding spaces are told apart by index', () => {
    expect(targetsOf('- [ ] Ship  \n- [ ] ship')).toEqual([
      { index: 1, expect: 'Ship', checked: true },
      { index: 2, expect: 'ship', checked: true },
    ]);
  });

  it('counts the items after an indented fence and an unclosed fence like the server', () => {
    const doc = '- [ ] x\n  ```\n- [ ] x\n  ```\n- [ ] x\n```\n- [ ] x';
    // rendered: the 1st and 3rd lines-with-x outside fences
    expect(targetsOf(doc)).toEqual([
      { index: 1, expect: 'x', checked: true },
      { index: 2, expect: 'x', checked: true },
    ]);
  });

  it('every rendered checkbox gets a usable target (index >= 1 or text)', () => {
    // JavaScript's \s matches a no-break space, Go's does not: the renderer
    // shows a box the server does not count as an item.
    for (const t of targetsOf('\u00a0- [ ] nbsp indented\n-\u00a0[ ] nbsp after dash')) {
      expect(t.index >= 1 && t.expect !== '').toBe(true);
    }
  });

  it('names items the server lower-cases to the same text by index (Turkish dotted I)', () => {
    // Go: strings.ToLower("İ") == "i"; JS: "İ".toLowerCase() == "i̇". A pick
    // by text would make the server answer "matches several items".
    expect(checklistTarget('- [ ] İ\n- [ ] i', 0, false)).toEqual({ index: 1, expect: 'İ', checked: true });
  });
});

describe('checklistTarget QA 2: expect is trimmed like Go', () => {
  // JavaScript's trim() removes U+FEFF, Go's strings.TrimSpace does not. The
  // server compares expect with its item text "\ufeffx", so sending "x" gives
  // a 400 every time and the box can never be ticked. (U+0085, trimmed by Go
  // only, is harmless: the server trims expect as well.)
  it('U+FEFF at the start is kept', () => {
    expect(checklistTarget('- [ ] \ufeffx', 0, false).expect).toBe('\ufeffx');
  });
});

describe('checklistTarget QA 3: code fences found like Go', () => {
  // Go finds a fence with strings.TrimSpace, which keeps U+FEFF: for the server
  // "U+FEFF```" is not a fence, so line 1 is item 1 and the "```" on line 2
  // opens a fence that hides line 3. The UI shows line 1 as code and line 3
  // as a box; clicking it sends {index:1, expect:"x"}, and the server ticks
  // line 1, a line the user sees as code, with no error.
  // Fixed by finding fences with goTrimSpace on both sides: the UI now shows
  // the box on line 1 (line 0 is not a fence, line 2 opens one that hides
  // line 3), the same line the server calls item 1.
  it('a box is never sent with an index that names another line on the server', () => {
    expect(targetsOf('\uFEFF```\n- [ ] x\n```\n- [ ] x')).toEqual([{ index: 1, expect: 'x', checked: true }]);
  });
});

describe('checklistTarget QA 4: the box is on the line the server ticks', () => {
  it('with a U+FEFF before a fence, the only box flips line 1 (the server item 1), not line 3', () => {
    const doc = '\uFEFF```\n- [ ] x\n```\n- [ ] x';
    const sent: string[] = [];
    render(<MarkdownView content={doc} onToggleChecklist={(next) => sent.push(next)} />);
    const boxes = screen.getAllByRole('checkbox');
    expect(boxes).toHaveLength(1);
    fireEvent.click(boxes[0]);
    expect(sent).toEqual(['\uFEFF```\n- [x] x\n```\n- [ ] x']);
  });

  it('U+0085 around a fence: a fence for Go, so no box inside it', () => {
    expect(targetsOf('\u0085```\n- [ ] in code\n```\n- [ ] out')).toEqual([{ index: 1, expect: 'out', checked: true }]);
  });
});
