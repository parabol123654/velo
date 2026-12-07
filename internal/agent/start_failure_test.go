package agent

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/parabol123654/velo/internal/client"
)

// A command that is not on PATH stops the runner before it claims anything.
func TestUnknownCommandClaimsNothing(t *testing.T) {
	e := newEnv(t)
	e.issue(t, "One", 1, "agent")
	e.issue(t, "Two", 1, "agent")
	cfg := e.cfg([]string{"velo-no-such-command-xyz", "{issue}"})
	cfg.Once = false
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var log bytes.Buffer
	if err := Run(ctx, e.api, cfg, &log); err == nil {
		t.Fatalf("Run returned nil for an unknown command; log:\n%s", log.String())
	}
	for _, ref := range []string{"DEV-1", "DEV-2"} {
		if iss, _ := e.st.GetIssue(ref); iss.AssigneeID != "" || iss.StateCategory != "unstarted" {
			t.Errorf("%s was claimed: %s / %s", ref, iss.AssigneeName, iss.StateName)
		}
	}
}

// An unknown project stops the runner too.
func TestUnknownProjectStops(t *testing.T) {
	e := newEnv(t)
	e.issue(t, "One", 1, "agent")
	cfg := e.cfg(helperCmd(t, "ok"))
	cfg.Project = "NOPE"
	cfg.Once = false
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var log bytes.Buffer
	if err := Run(ctx, e.api, cfg, &log); err == nil {
		t.Fatalf("Run returned nil for an unknown project; log:\n%s", log.String())
	}
}

// Settings that can never work are refused before anything is claimed.
func TestInvalidSettingsAreRefused(t *testing.T) {
	e := newEnv(t)
	e.issue(t, "One", 1, "agent")
	for name, mod := range map[string]func(*Config){
		"zero timeout":  func(c *Config) { c.Timeout = 0 },
		"missing dir":   func(c *Config) { c.Dir = filepath.Join(t.TempDir(), "nope") },
		"dir is a file": func(c *Config) { f := filepath.Join(t.TempDir(), "f"); os.WriteFile(f, nil, 0o600); c.Dir = f },
		"zero poll":     func(c *Config) { c.Once = false; c.Poll = 0 },
	} {
		cfg := e.cfg(helperCmd(t, "ok"))
		mod(&cfg)
		var log bytes.Buffer
		if err := Run(context.Background(), e.api, cfg, &log); err == nil {
			t.Errorf("%s: Run returned nil", name)
		}
		if iss, _ := e.st.GetIssue("DEV-1"); iss.AssigneeID != "" {
			t.Fatalf("%s: DEV-1 was claimed", name)
		}
	}
}

// A token the server refuses stops the runner with an error, with --once
// and without it, instead of reporting an empty queue or polling forever.
func TestRefusedTokenStops(t *testing.T) {
	e := newEnv(t)
	e.issue(t, "One", 1, "agent")
	bad := client.New(e.url, "velo_not_a_real_token")
	for _, once := range []bool{true, false} {
		cfg := e.cfg(helperCmd(t, "ok"))
		cfg.Once = once
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		var log bytes.Buffer
		err := Run(ctx, bad, cfg, &log)
		cancel()
		if err == nil {
			t.Errorf("once=%v: Run returned nil for a refused token; log:\n%s", once, log.String())
		}
	}
}
