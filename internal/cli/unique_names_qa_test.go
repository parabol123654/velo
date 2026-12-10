package cli

import (
	"strings"
	"testing"
)

// QA (gap 21): `velo cycle create` and `velo cycle update` fail with an error
// naming the cycle that has the name; nothing is written.
func TestQACLIUniqueCycleNames(t *testing.T) {
	e := newQACycleCLI(t) // DEV has "Sprint 1"
	create := func(name string) (string, error) {
		return captureStdout(t, func() error {
			return Run([]string{"cycle", "create", "--url", e.url, "--token", e.tok, "--project", "DEV", name})
		})
	}
	out, err := create("  SPRINT 1 ")
	if err == nil || !strings.Contains(err.Error(), "Sprint 1") || !strings.Contains(err.Error(), "already has a cycle") {
		t.Errorf("create a taken name: %q %v", out, err)
	}
	if strings.Contains(out, "Created") {
		t.Errorf("printed success: %q", out)
	}
	if _, err := create("Sprint 2"); err != nil {
		t.Fatal(err)
	}
	out, err = e.run(t, e.tok, "--project", "DEV", "Sprint 2", "--name", "sprint 1", "--status", "completed")
	if err == nil || !strings.Contains(err.Error(), "Sprint 1") {
		t.Errorf("rename onto a taken name: %q %v", out, err)
	}
	if c := e.cycle(t, "Sprint 2"); c.Status == "completed" {
		t.Errorf("a refused rename changed the status: %+v", c)
	}
	if _, err := e.run(t, e.tok, "--project", "DEV", "Sprint 2", "--name", "SPRINT 2", "--status", "completed"); err != nil {
		t.Errorf("own name in another case: %v", err)
	}
	// Another project's name is free.
	if _, err := captureStdout(t, func() error {
		return Run([]string{"cycle", "create", "--url", e.url, "--token", e.tok, "--project", "OPS", "Sprint 1"})
	}); err != nil {
		t.Errorf("same name in OPS: %v", err)
	}
}
