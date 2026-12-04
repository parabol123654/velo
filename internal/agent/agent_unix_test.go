//go:build unix

package agent

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A timeout must stop the agent's children too, not only the command itself,
// or a child such as git keeps editing the repository after the report.
func TestTimeoutKillsChildProcesses(t *testing.T) {
	tick := filepath.Join(t.TempDir(), "tick")
	t.Setenv("VELO_AGENT_TICK_FILE", tick)
	cfg := Config{Cmd: helperCmd(t, "spawn"), Timeout: 3 * time.Second} // room for two starts of the test binary
	res := runCommand(context.Background(), cfg, "DEV-1", "prompt", io.Discard)
	if !res.timedOut {
		t.Fatalf("want a timeout, got %+v", res)
	}
	size := func() int64 {
		fi, err := os.Stat(tick)
		if err != nil {
			t.Fatalf("the child never ran: %v", err)
		}
		return fi.Size()
	}
	before := size()
	time.Sleep(300 * time.Millisecond)
	if after := size(); after != before {
		t.Fatalf("the child kept running after the timeout: file grew from %d to %d bytes", before, after)
	}
}
