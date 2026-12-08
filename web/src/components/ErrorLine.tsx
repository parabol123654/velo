import { Glyph } from './Glyph';

// ErrorLine is an alert, so a screen reader reads it when it appears. Clear
// the error before a retry, so the same error again appears again.
export function ErrorLine({ text }: { text: string }) {
  return (
    <p role="alert" className="mt-2 flex items-center gap-1 t-meta text-fg">
      <Glyph kind="stopped" />
      {text}
    </p>
  );
}
