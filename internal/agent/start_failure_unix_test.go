//go:build unix

package agent

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A command that is found but cannot start releases the issue it claimed
// and stops the runner, instead of claiming the rest of the queue.
func TestStartFailureReleasesAndStops(t *testing.T) {
	e := newEnv(t)
	e.issue(t, "One", 1, "agent")
	e.issue(t, "Two", 1, "agent")
	notExec := filepath.Join(t.TempDir(), "agent.sh")
	if err := os.WriteFile(notExec, []byte("#!/bin/sh\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := e.cfg([]string{notExec, "{issue}"})
	cfg.Once = false
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var log bytes.Buffer
	if err := Run(ctx, e.api, cfg, &log); err == nil {
		t.Fatalf("Run returned nil after a start failure; log:\n%s", log.String())
	}
	tried := ""
	for _, ref := range []string{"DEV-1", "DEV-2"} {
		iss, _ := e.st.GetIssue(ref)
		if iss.AssigneeID != "" || iss.StateName != "Todo" {
			t.Errorf("%s left claimed: %s / %s", ref, iss.AssigneeName, iss.StateName)
		}
		cms, _ := e.st.ListComments(iss.ID)
		if len(cms) > 0 {
			if tried != "" {
				t.Errorf("both issues were tried")
			}
			tried = ref
			if body := cms[len(cms)-1].Body; !strings.Contains(body, "could not start") || !strings.Contains(body, "given back: unassigned and in Todo again") {
				t.Errorf("%s comment: %q", ref, body)
			}
		}
	}
	if tried == "" {
		t.Error("no issue got a comment saying the command could not start")
	}
}

// A run that worked is not a start failure, even when Wait reports an error
// because a child left behind keeps the output open past WaitDelay.
func TestLeftoverChildIsNotAStartFailure(t *testing.T) {
	pidf := filepath.Join(t.TempDir(), "pids")
	cfg := Config{Cmd: sh(`sleep 8 & echo $! >>"$1"; exit 0`, pidf), Timeout: time.Minute}
	res := runCommand(context.Background(), cfg, "DEV-1", "prompt", io.Discard)
	readPIDs(t, pidf, 1) // the sleep is killed at cleanup
	if res.startFailed || res.exitCode != 0 || res.timedOut || res.stopped {
		t.Fatalf("a finished run was reported as %+v", res)
	}
}
