package cli

import (
	"encoding/json"
	"strings"
	"testing"
)

// User text reaches the terminal escaped (Known gap 18): a title or comment
// holding an escape sequence must not clear, recolor or rewrite a teammate's
// screen. --json keeps the exact text.
func TestTextOutputEscapesControlCharacters(t *testing.T) {
	url, tok := hintServer(t)
	run := func(args ...string) string {
		t.Helper()
		out, err := captureStdout(t, func() error { return Run(append(args, "--url", url, "--token", tok)) })
		if err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		return out
	}
	// ESC (clear screen), DEL, a lone CR, a C1 CSI (U+009B) and a bell.
	title := "Evil \x1b[2J\x7f\r\u009b31m\a title"
	run("issue", "create", "--project", "DEV", "--title", title, "--priority", "1", "--desc", "line one\r\nline two\x1b]0;pwned\a")
	run("issue", "comment", "DEV-2", "see \x1b[31mred")

	for _, args := range [][]string{
		{"issue", "list", "--project", "DEV"},
		{"issue", "show", "DEV-2"},
		{"search", "Evil"},
		{"issue", "next", "--project", "DEV"},
		{"issue", "update", "DEV-2", "--priority", "2"},
	} {
		out := run(args...)
		for _, c := range []string{"\x1b", "\x7f", "\a", "\u009b"} {
			if strings.Contains(out, c) {
				t.Errorf("%v printed the raw control character %q:\n%q", args, c, out)
			}
		}
		if strings.Contains(strings.ReplaceAll(out, "\r\n", ""), "\r") {
			t.Errorf("%v printed a lone carriage return:\n%q", args, out)
		}
		if args[0] != "issue" || args[1] != "update" { // update prints no title
			if !strings.Contains(out, `Evil \x1b[2J\x7f\r\u009b31m\a title`) {
				t.Errorf("%v does not show the title escaped:\n%s", args, out)
			}
		}
	}
	view := run("issue", "show", "DEV-2")
	if !strings.Contains(view, "line one\r\nline two") || !strings.Contains(view, `see \x1b[31mred`) {
		t.Errorf("issue show: a CRLF line end should stay, the comment's escape show:\n%q", view)
	}

	var got map[string]any
	if err := json.Unmarshal([]byte(run("issue", "show", "DEV-2", "--json")), &got); err != nil {
		t.Fatalf("issue show --json is not JSON: %v", err)
	}
	if issue, _ := got["issue"].(map[string]any); issue == nil || issue["title"] != title {
		t.Errorf("--json should keep the exact title, got %v", got["issue"])
	}
}

func TestEscapeControl(t *testing.T) {
	for in, want := range map[string]string{
		"Tìm kiếm tiếng Việt → ✓ 🚀": "Tìm kiếm tiếng Việt → ✓ 🚀",
		"a\tb\nc\r\nd":     "a\tb\nc\r\nd",
		"\x1b[2J":          `\x1b[2J`,
		"cr\rover":         `cr\rover`,
		"end\r":            `end\r`,
		"\x00\a\b\f\v\x7f": `\x00\a\b\f\v\x7f`,
		"\u009b31m \u0085": `\u009b31m \u0085`,
		"bad \x9b byte":    `bad \x9b byte`,
		`a\x1b stays`:      `a\x1b stays`,
	} {
		if got := escapeControl(in); got != want {
			t.Errorf("escapeControl(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestCell(t *testing.T) {
	for in, want := range map[string]string{
		"a\fb\vc": `a\fb\vc`,
		"a\tb":    `a\tb`,
		"a\nb":    `a\nb`,
		"a\r\nb":  `a\r\nb`,
		"Việt":    "Việt",
	} {
		if got := cell(in); got != want {
			t.Errorf("cell(%q) = %q, want %q", in, got, want)
		}
	}
}
