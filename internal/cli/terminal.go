package cli

import (
	"os"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Text output goes through these writers, so user text (titles, comments,
// names) cannot drive a teammate's terminal: control characters other than
// tab and newline print in Go's escaped form, ESC as \x1b. --json output,
// project export and a velo agent command's own output are written to the
// file as they are: escaping would change the data (encoding/json leaves DEL
// and C1 characters unescaped, so JSON must not pass through here).
var (
	stdout = termWriter{func() *os.File { return os.Stdout }}
	// Stderr is for messages that may quote the server, such as errors.
	Stderr = termWriter{func() *os.File { return os.Stderr }}
)

// termWriter looks the file up on each write, so tests that swap os.Stdout
// see the output.
type termWriter struct{ file func() *os.File }

func (w termWriter) Write(p []byte) (int, error) {
	if _, err := w.file().WriteString(escapeControl(string(p))); err != nil {
		return 0, err
	}
	return len(p), nil
}

// escapeControl escapes C0 controls but tab and newline (a CR is kept only
// before a newline), DEL, C1 controls (U+0080–U+009F, which some terminals
// read as ESC sequences) and bytes that are not UTF-8.
func escapeControl(s string) string {
	if !needsEscape(s) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		piece := s[i : i+size]
		switch {
		case r == '\r' && strings.HasPrefix(s[i+size:], "\n"):
			b.WriteString(piece)
		case isControl(r) || (r == utf8.RuneError && size == 1):
			q := strconv.Quote(piece)
			b.WriteString(q[1 : len(q)-1])
		default:
			b.WriteString(piece)
		}
		i += size
	}
	return b.String()
}

func needsEscape(s string) bool {
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		if (isControl(r) && r != '\r') || (r == utf8.RuneError && size == 1) {
			return true
		}
		if r == '\r' && !strings.HasPrefix(s[i+size:], "\n") {
			return true
		}
		i += size
	}
	return false
}

func isControl(r rune) bool {
	return (r < 0x20 && r != '\t' && r != '\n') || (r >= 0x7f && r <= 0x9f)
}

// cellEscaper also escapes what a table cell cannot hold: tabwriter reads tab,
// \v and \f as cell or line ends before termWriter would see them, and a line
// break would split the row.
var cellEscaper = strings.NewReplacer("\r\n", `\r\n`, "\n", `\n`, "\t", `\t`)

// cell is user text for a tabwriter table.
func cell(s string) string { return cellEscaper.Replace(escapeControl(s)) }
