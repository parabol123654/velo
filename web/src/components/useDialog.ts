import { useEffect, useRef, type RefObject } from 'react';

// useDialog makes an open overlay behave as a modal dialog: focus moves into
// it (an autoFocus field keeps it, otherwise the dialog itself takes it, so
// give it tabIndex={-1}), Tab and Shift+Tab wrap around inside it, focus that
// lands outside is brought back, and on close focus returns to the element
// that had it before, if focus was not moved elsewhere meanwhile. Only the
// topmost open dialog traps focus.
const FOCUSABLE = [
  'a[href]',
  'button:not([disabled])',
  'input:not([disabled]):not([type="hidden"])',
  'select:not([disabled])',
  'textarea:not([disabled])',
  '[tabindex]',
]
  .map((sel) => `${sel}:not([tabindex="-1"])`)
  .join(', ');
const stack: HTMLElement[] = [];
// The opener of the dialog that closed last: a dialog opened from inside one
// that closes in the same step (the palette's "Create new issue") hands focus
// back to where the first one came from.
let lastOpener: HTMLElement | null = null;

// tabbable lists the elements Tab can reach in el. Elements with no box
// (display: none, such as a hidden file input) cannot take focus; jsdom gives
// every element no box, so there all candidates count.
function tabbable(el: HTMLElement): HTMLElement[] {
  const items = Array.from(el.querySelectorAll<HTMLElement>(FOCUSABLE));
  const shown = items.filter((x) => x.getClientRects().length > 0);
  return shown.length > 0 ? shown : items;
}

export function useDialog(ref: RefObject<HTMLElement | null>, active = true) {
  // The opener is read while rendering the dialog's first frame: by the time
  // effects run, an autoFocus field inside has already taken focus.
  const opener = useRef<HTMLElement | null>(null);
  const wasActive = useRef(false);
  if (active && !wasActive.current && document.activeElement instanceof HTMLElement) {
    opener.current = document.activeElement;
  }
  wasActive.current = active;

  // A control that took focus away and left the page (a link in the drawer
  // that opens another issue) drops focus to the body: put it back in the
  // dialog on the next render.
  useEffect(() => {
    const el = ref.current;
    const at = document.activeElement;
    if (active && el && stack[stack.length - 1] === el && (!at || at === document.body)) el.focus();
  });

  useEffect(() => {
    const el = ref.current;
    if (!active || !el) return;
    // Opened from a dialog that closed in the same step: hand back to where
    // that one came from.
    const replaced = !!opener.current && !opener.current.isConnected;
    if (replaced) opener.current = lastOpener;
    lastOpener = null;
    // A dialog that becomes active on its own while focus is in another open
    // dialog (the drawer finishing its load under the palette) goes below it
    // and leaves focus alone.
    const top = stack[stack.length - 1];
    if (!replaced && top && top.contains(document.activeElement) && !el.contains(document.activeElement)) {
      stack.splice(stack.length - 1, 0, el);
    } else {
      stack.push(el);
      if (!el.contains(document.activeElement)) el.focus();
    }

    const onKey = (e: KeyboardEvent) => {
      if (e.key !== 'Tab' || e.defaultPrevented || stack[stack.length - 1] !== el) return;
      const items = tabbable(el);
      const first = items[0];
      const last = items[items.length - 1];
      const at = document.activeElement;
      if (!first) {
        e.preventDefault();
        el.focus();
      } else if (e.shiftKey && (at === first || at === el || !el.contains(at))) {
        e.preventDefault();
        last.focus();
      } else if (!e.shiftKey && (at === last || !el.contains(at))) {
        e.preventDefault();
        first.focus();
      }
    };
    const onFocusIn = (e: FocusEvent) => {
      const t = e.target as Element;
      if (stack[stack.length - 1] !== el || el.contains(t)) return;
      // Focus moving into a dialog not on the stack yet is that dialog opening
      // (an autoFocus field takes focus before its effect puts it there).
      const d = t.closest?.('[aria-modal="true"]');
      if (d instanceof HTMLElement && !stack.includes(d)) return;
      el.focus();
    };
    document.addEventListener('keydown', onKey);
    document.addEventListener('focusin', onFocusIn);
    return () => {
      document.removeEventListener('keydown', onKey);
      document.removeEventListener('focusin', onFocusIn);
      stack.splice(stack.indexOf(el), 1);
      // Still in the page: not a close but StrictMode's test unmount, or the
      // dialog going inactive while shown; leave focus where it is.
      if (el.isConnected) return;
      // The opener may have gone since: a card mounted again in another
      // column is found by its issue; otherwise use the opener of the dialog
      // this one loaded under (the palette).
      const o = opener.current;
      const again = o?.dataset.issueId ? document.querySelector<HTMLElement>(`[data-issue-id="${o.dataset.issueId}"]`) : null;
      const back = o?.isConnected ? o : (again ?? lastOpener);
      lastOpener = back;
      const at = document.activeElement;
      const lost = !at || at === document.body || el.contains(at);
      if (lost && back && back !== document.body && back.isConnected) back.focus();
    };
  }, [ref, active]);
}
