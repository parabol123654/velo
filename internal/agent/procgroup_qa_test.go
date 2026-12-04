//go:build unix

package agent

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// QA tests for the process-group kill. Every helper process here is a shell
// or sleep that ends by itself within 20 seconds, and every PID the tests learn
// is killed in Cleanup, so a failing test leaves nothing running.

// readPIDs waits (bounded) until path holds at least n PIDs, one per line, and
// registers each for SIGKILL at cleanup.
func readPIDs(t *testing.T, path string, n int) []int {
	t.Helper()
	var pids []int
	for end := time.Now().Add(15 * time.Second); ; {
		pids = pids[:0]
		b, _ := os.ReadFile(path)
		for _, f := range strings.Fields(string(b)) {
			if p, err := strconv.Atoi(f); err == nil {
				pids = append(pids, p)
			}
		}
		if len(pids) >= n || time.Now().After(end) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	for _, p := range pids {
		p := p
		t.Cleanup(func() { syscall.Kill(p, syscall.SIGKILL) })
	}
	if len(pids) < n {
		t.Fatalf("want %d PIDs in %s, got %v", n, path, pids)
	}
	return pids
}

// alive reports whether pid is a running (not zombie) process.
func alive(pid int) bool {
	if b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid)); err == nil {
		s := string(b)
		if i := strings.LastIndexByte(s, ')'); i >= 0 && i+2 < len(s) {
			return s[i+2] != 'Z' && s[i+2] != 'X'
		}
		return true
	} else if _, statErr := os.Stat("/proc/self/stat"); statErr == nil {
		return false // /proc works, so the process is gone
	}
	return syscall.Kill(pid, 0) == nil
}

// waitDead fails the test if any pid is still running after a bounded wait.
// SIGKILL delivery to other processes is asynchronous, hence the short poll.
func waitDead(t *testing.T, what string, pids ...int) {
	t.Helper()
	end := time.Now().Add(5 * time.Second)
	for _, p := range pids {
		for alive(p) && time.Now().Before(end) {
			time.Sleep(10 * time.Millisecond)
		}
		if alive(p) {
			t.Errorf("%s: process %d is still running after the run ended", what, p)
		}
	}
}

func sh(script string, args ...string) []string {
	return append([]string{"/bin/sh", "-c", script, "sh"}, args...)
}

// Ctrl-C (ctx cancelled) must stop grandchildren just like a timeout does,
// including ones that do not share our output pipes.
func TestQAInterruptKillsGrandchildren(t *testing.T) {
	pidf := filepath.Join(t.TempDir(), "pids")
	cfg := Config{Cmd: sh(`sleep 20 >/dev/null 2>&1 & echo $! >>"$1"; sleep 20 & echo $! >>"$1"; wait`, pidf), Timeout: time.Minute}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan result, 1)
	go func() { done <- runCommand(ctx, cfg, "DEV-1", "prompt", io.Discard) }()
	pids := readPIDs(t, pidf, 2)
	cancel()
	var res result
	select {
	case res = <-done:
	case <-time.After(15 * time.Second):
		t.Fatal("runCommand did not return after the interruption")
	}
	if !res.stopped || res.timedOut {
		t.Fatalf("want stopped, got %+v", res)
	}
	if r := report(cfg, res); !strings.Contains(r, "stopped (velo agent was interrupted)") {
		t.Errorf("report does not say stopped: %q", r)
	}
	waitDead(t, "interrupt", pids...)
}

// A tree several levels deep, every level in the same group, dies on timeout.
func TestQATimeoutKillsDeepTree(t *testing.T) {
	dir := t.TempDir()
	pidf := filepath.Join(dir, "pids")
	script := filepath.Join(dir, "tree.sh")
	body := "#!/bin/sh\necho $$ >>\"$2\"\nif [ \"$1\" -gt 0 ]; then \"$0\" $(($1-1)) \"$2\" & fi\nsleep 20 & echo $! >>\"$2\"\nwait\n"
	if err := os.WriteFile(script, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
	const depth = 5 // 6 shells, 6 sleeps
	cfg := Config{Cmd: []string{script, strconv.Itoa(depth), pidf}, Timeout: 3 * time.Second}
	res := runCommand(context.Background(), cfg, "DEV-1", "prompt", io.Discard)
	pids := readPIDs(t, pidf, 2*(depth+1))
	if !res.timedOut || res.stopped {
		t.Fatalf("want a timeout, got %+v", res)
	}
	if r := report(cfg, res); !strings.Contains(r, "timed out after") || !strings.Contains(r, "stays assigned") {
		t.Errorf("timeout report is wrong: %q", r)
	}
	waitDead(t, "deep tree", pids...)
}

// A command and a grandchild that ignore SIGTERM, SIGHUP and SIGINT still stop:
// the kill is SIGKILL.
func TestQATimeoutKillsProcessesIgnoringTERM(t *testing.T) {
	pidf := filepath.Join(t.TempDir(), "pids")
	stubborn := `trap "" TERM HUP INT; i=0; while [ $i -lt 20 ]; do sleep 1; i=$((i+1)); done`
	cfg := Config{Cmd: sh(`trap "" TERM HUP INT; echo $$ >>"$1"; /bin/sh -c '`+stubborn+`' >/dev/null 2>&1 & echo $! >>"$1"; `+stubborn, pidf), Timeout: 2 * time.Second}
	res := runCommand(context.Background(), cfg, "DEV-1", "prompt", io.Discard)
	pids := readPIDs(t, pidf, 2)
	if !res.timedOut {
		t.Fatalf("want a timeout, got %+v", res)
	}
	waitDead(t, "ignores TERM", pids...)
}

// The process-group setup must not change the result of a normal run.
func TestQAFastExitReportsExitCode(t *testing.T) {
	for _, code := range []int{0, 1, 7, 255} {
		cfg := Config{Cmd: sh(fmt.Sprintf("echo hello; exit %d", code)), Timeout: time.Minute}
		res := runCommand(context.Background(), cfg, "DEV-1", "prompt", io.Discard)
		if res.exitCode != code || res.timedOut || res.stopped || res.err != nil {
			t.Fatalf("exit %d: got %+v", code, res)
		}
		if r := report(cfg, res); !strings.Contains(r, fmt.Sprintf("finished with exit code %d", code)) || !strings.Contains(r, "hello") {
			t.Errorf("exit %d: report %q", code, r)
		}
	}
}

// The command is in its own group: its process group ID is its own PID, not
// the test's.
func TestQACommandRunsInOwnProcessGroup(t *testing.T) {
	out := &strings.Builder{}
	cfg := Config{Cmd: sh(`echo "$$ $(ps -o pgid= -p $$)"`), Timeout: time.Minute}
	res := runCommand(context.Background(), cfg, "DEV-1", "prompt", out)
	if res.exitCode != 0 || res.err != nil {
		t.Fatalf("got %+v", res)
	}
	f := strings.Fields(out.String())
	if len(f) != 2 || f[0] != f[1] {
		t.Fatalf("want pid == pgid, got %q", out.String())
	}
	if f[1] == strconv.Itoa(syscall.Getpgrp()) {
		t.Fatalf("command shares the test's process group %s", f[1])
	}
}

// Start failures and an already-cancelled context must not reach Cancel with a
// nil Process (no panic) and must be reported.
func TestQAStartFailures(t *testing.T) {
	res := runCommand(context.Background(), Config{Cmd: []string{filepath.Join(t.TempDir(), "missing")}, Timeout: time.Minute}, "DEV-1", "p", io.Discard)
	if res.err == nil || res.timedOut || res.stopped {
		t.Fatalf("missing command: got %+v", res)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	res = runCommand(ctx, Config{Cmd: sh("exit 0"), Timeout: time.Minute}, "DEV-1", "p", io.Discard)
	if !res.stopped {
		t.Fatalf("cancelled before start: got %+v", res)
	}
}

// Limit, not a bug: a grandchild that starts its own session leaves the group
// and survives the kill. SPEC.md only promises the process group. This test
// documents the behaviour and cleans the escapee up.
func TestQAEscapedSessionSurvivesIsALimit(t *testing.T) {
	pidf := filepath.Join(t.TempDir(), "pids")
	cfg := Config{Cmd: sh(`setsid sleep 20 >/dev/null 2>&1 </dev/null & echo $! >>"$1"; wait`, pidf), Timeout: 2 * time.Second}
	res := runCommand(context.Background(), cfg, "DEV-1", "prompt", io.Discard)
	pids := readPIDs(t, pidf, 1) // killed at cleanup
	if !res.timedOut {
		t.Fatalf("want a timeout, got %+v", res)
	}
	time.Sleep(200 * time.Millisecond)
	t.Logf("setsid grandchild %d alive after timeout: %v (expected: a known limit)", pids[0], alive(pids[0]))
}

// The command exits on its own but leaves a child running that still holds the
// output pipe. The run then ends on the timeout (runCtx expires while Wait
// waits for the pipe), so the report says "timed out", yet the child is not in
// the kill: exec only calls Cancel while the command itself is still running.
// SPEC.md: "a timeout or interruption kills the whole group".
func TestQATimeoutAfterCommandExitedKillsLeftoverChild(t *testing.T) {
	pidf := filepath.Join(t.TempDir(), "pids")
	cfg := Config{Cmd: sh(`sleep 20 & echo $! >>"$1"; exit 0`, pidf), Timeout: time.Second}
	res := runCommand(context.Background(), cfg, "DEV-1", "prompt", io.Discard)
	pids := readPIDs(t, pidf, 1)
	t.Logf("result: %+v", res)
	if !res.timedOut {
		t.Fatalf("want a timeout report, got %+v", res)
	}
	waitDead(t, "leftover child after a timed-out run", pids...)
}
