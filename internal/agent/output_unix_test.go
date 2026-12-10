//go:build unix

package agent

import (
	"bytes"
	"context"
	"testing"
	"time"
)

// Config.Output gets the command's output byte for byte (velo agent passes
// the terminal, where the CLI escapes its own lines but not the command's).
func TestCommandOutputGoesToOutput(t *testing.T) {
	var out, log bytes.Buffer
	cfg := Config{Cmd: sh(`printf 'Tiếng Việt \033[32mok\033[0m\r\n'`), Timeout: time.Minute, Output: &out}
	res := runCommand(context.Background(), cfg, "DEV-1", "p", &log)
	if res.err != nil {
		t.Fatal(res.err)
	}
	if want := "Tiếng Việt \x1b[32mok\x1b[0m\r\n"; out.String() != want {
		t.Errorf("Output got %q, want %q", out.String(), want)
	}
	if log.Len() != 0 {
		t.Errorf("the log got the command's output too: %q", log.String())
	}
	if res.tail != "Tiếng Việt \x1b[32mok\x1b[0m\r\n" {
		t.Errorf("tail %q", res.tail)
	}
}
