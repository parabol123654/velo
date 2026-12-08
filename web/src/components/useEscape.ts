import { useEffect, useRef, type RefObject } from 'react';

// Escape closes the topmost open overlay only. Overlays register while they
// are open (enabled); the last one registered is on top, unless focus is
// inside an overlay that passed its element (ref): then that one is closed,
// since a dialog drawn on top keeps focus even if one under it registered
// later (the drawer loading under Settings). A key an inner
// element already handled (defaultPrevented, e.g. the palette's own Escape)
// is ignored. With ignoreFields, Escape inside a text field is left to that
// field (the drawer's title editor uses it to cancel the edit).
type Entry = { close: () => void; ignoreFields: boolean; ref?: RefObject<HTMLElement | null> };
const stack: { current: Entry }[] = [];

function onKey(e: KeyboardEvent) {
  if (e.key !== 'Escape' || e.defaultPrevented) return;
  const t = e.target instanceof HTMLElement ? e.target : null; // a key sent to window has no element
  const holding = [...stack].reverse().find((s) => t && s.current.ref?.current?.contains(t));
  const top = holding ?? stack[stack.length - 1];
  if (!top) return;
  if (top.current.ignoreFields && t && (t.isContentEditable || /^(INPUT|TEXTAREA|SELECT)$/.test(t.tagName))) return;
  top.current.close();
}

export function useEscape(
  close: () => void,
  { ignoreFields = false, enabled = true, ref: el }: { ignoreFields?: boolean; enabled?: boolean; ref?: RefObject<HTMLElement | null> } = {}
) {
  const ref = useRef<Entry>({ close, ignoreFields, ref: el });
  ref.current = { close, ignoreFields, ref: el };
  useEffect(() => {
    if (!enabled) return;
    if (stack.length === 0) window.addEventListener('keydown', onKey);
    stack.push(ref);
    return () => {
      stack.splice(stack.indexOf(ref), 1);
      if (stack.length === 0) window.removeEventListener('keydown', onKey);
    };
  }, [enabled]);
}
