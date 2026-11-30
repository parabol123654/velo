package db

import "testing"

// QA: expect is trimmed by the server with strings.TrimSpace on both sides.
func TestSetChecklistItemExpectTrimQA(t *testing.T) {
	// U+0085 is trimmed by Go only: a client sending it untrimmed still matches.
	if _, _, err := SetChecklistItem("- [ ] x\u0085", "", 1, "x\u0085", true); err != nil {
		t.Fatalf("U+0085: %v", err)
	}
	// U+FEFF is kept by Go: the item text is U+FEFF + "x", so the web's "x" is refused.
	if _, _, err := SetChecklistItem("- [ ] \xef\xbb\xbfx", "", 1, "x", true); err == nil {
		t.Fatal("expected a mismatch for U+FEFF (characterizes B-round2-3)")
	}
	// Duplicated text: expect cannot tell two "x" items apart, so a line added
	// above moves the tick to another "x" with the same text (by design).
	out, _, err := SetChecklistItem("- [ ] x\n- [x] x\n- [ ] x", "", 3, "x", true)
	if err != nil || out != "- [ ] x\n- [x] x\n- [x] x" {
		t.Fatalf("index 3: %v %q", err, out)
	}
}
