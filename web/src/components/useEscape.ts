import { useEffect, useRef } from 'react';

// Escape closes the topmost open overlay only. Overlays register while they
// are open (enabled); the last one registered is on top. A key an inner
// element already handled (defaultPrevented, e.g. the palette's own Escape)
// is ignored. With ignoreFields, Escape inside a text field is left to that
// field (the drawer's title editor uses it to cancel the edit).
type Entry = { close: () => void; ignoreFields: boolean };
const stack: { current: Entry }[] = [];

function onKey(e: KeyboardEvent) {
  if (e.key !== 'Escape' || e.defaultPrevented) return;
  const top = stack[stack.length - 1];
  if (!top) return;
  const t = e.target as HTMLElement | null;
  if (top.current.ignoreFields && t && (t.isContentEditable || /^(INPUT|TEXTAREA|SELECT)$/.test(t.tagName))) return;
  top.current.close();
}

export function useEscape(close: () => void, { ignoreFields = false, enabled = true } = {}) {
  const ref = useRef<Entry>({ close, ignoreFields });
  ref.current = { close, ignoreFields };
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
