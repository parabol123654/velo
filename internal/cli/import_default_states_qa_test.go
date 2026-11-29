package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// velo project import: an issue in a default the bundle's states omit is
// an error carrying the API 400 and naming the issue, and nothing is
// created; `velo project export --format json` then import under another
// key gives the source's states exactly.
func TestQAProjectImportDefaultStatesCLI(t *testing.T) {
	st, url, tok := importServer(t)
	dir := t.TempDir()
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	bad := write("bad.json", `{"project":{"key":"BAD","name":"Bad"},"states":[{"name":"Shipped","category":"completed"}],"issues":[{"identifier":"OLD-1","title":"x","state_name":"Done"}]}`)
	out, err := captureStdout(t, func() error {
		return Run([]string{"project", "import", bad, "--url", url, "--token", tok})
	})
	if err == nil || !strings.Contains(err.Error(), "API 400") || !strings.Contains(err.Error(), `OLD-1: "Done"`) {
		t.Fatalf("err %v, want API 400 naming OLD-1: \"Done\"", err)
	}
	if strings.Contains(out, "Imported project") {
		t.Fatalf("refused import printed success: %q", out)
	}
	if _, err := st.GetProject("BAD"); err == nil {
		t.Fatal("refused CLI import created the project")
	}

	// DEV (from importServer): rename Done, recategorize In Review, add one.
	dev, _ := st.GetProject("DEV")
	states, _ := st.ListWorkflowStates(dev.ID)
	for _, s := range states {
		switch s.Name {
		case "Done":
			if _, err := st.UpdateWorkflowState(s.ID, "Shipped", "", "#123123", nil); err != nil {
				t.Fatal(err)
			}
		case "In Review":
			if _, err := st.UpdateWorkflowState(s.ID, "", "canceled", "", nil); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err := st.CreateWorkflowState(dev.ID, "Chờ duyệt", "started", "", 0); err != nil {
		t.Fatal(err)
	}
	want, _ := st.ListWorkflowStates(dev.ID)

	exported, err := captureStdout(t, func() error {
		return Run([]string{"project", "export", "DEV", "--format", "json", "--url", url, "--token", tok})
	})
	if err != nil {
		t.Fatalf("export: %v", err)
	}
	var bundle map[string]any
	if err := json.Unmarshal([]byte(exported), &bundle); err != nil {
		t.Fatalf("export output is not JSON: %v\n%s", err, exported)
	}
	bundle["project"].(map[string]any)["key"] = "CPY"
	raw, _ := json.Marshal(bundle)
	out, err = captureStdout(t, func() error {
		return Run([]string{"project", "import", write("cpy.json", string(raw)), "--url", url, "--token", tok})
	})
	if err != nil || !strings.Contains(out, "(CPY)") {
		t.Fatalf("import: %q %v", out, err)
	}
	cpy, _ := st.GetProject("CPY")
	got, _ := st.ListWorkflowStates(cpy.ID)
	if len(got) != len(want) {
		t.Fatalf("CPY has %d states, DEV %d: %+v", len(got), len(want), got)
	}
	for i := range want {
		g, w := got[i], want[i]
		if g.Name != w.Name || g.Category != w.Category || g.Color != w.Color || g.Position != w.Position {
			t.Errorf("state %d: got %+v, want %+v", i, g, w)
		}
	}
}
