package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// velo project import: an issue naming a label the bundle's list lacks
// (here, with labels: []) is an error carrying the API 400 and naming it,
// and nothing is created; `velo project export --format json` of a project
// that deleted defaults and added Unicode labels, imported under another
// key, gives exactly its labels.
func TestQAProjectImportLabelsCLI(t *testing.T) {
	st, url, tok := importServer(t)
	dir := t.TempDir()
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	for _, tc := range []struct{ labels, issueLabel string }{{`[]`, "bug"}, {`[{"name":"infra"}]`, "feature"}} {
		bad := write("bad.json", `{"project":{"key":"BAD","name":"Bad"},"labels":`+tc.labels+`,"issues":[{"identifier":"OLD-1","title":"x","labels":["`+tc.issueLabel+`"]}]}`)
		out, err := captureStdout(t, func() error {
			return Run([]string{"project", "import", bad, "--url", url, "--token", tok})
		})
		if err == nil || !strings.Contains(err.Error(), "API 400") || !strings.Contains(err.Error(), `OLD-1: "`+tc.issueLabel+`"`) {
			t.Fatalf("labels %s: err %v, want API 400 naming OLD-1", tc.labels, err)
		}
		if strings.Contains(out, "Imported project") {
			t.Fatalf("refused import printed success: %q", out)
		}
		if _, err := st.GetProject("BAD"); err == nil {
			t.Fatal("refused CLI import created the project")
		}
	}

	dev, _ := st.GetProject("DEV")
	labels, _ := st.ListLabels(dev.ID)
	for _, l := range labels {
		if l.Name == "bug" || l.Name == "improvement" {
			if err := st.DeleteLabel(l.ID); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err := st.CreateLabel(dev.ID, "Ưu tiên", "#ff00ff"); err != nil {
		t.Fatal(err)
	}
	want, _ := st.ListLabels(dev.ID)

	exported, err := captureStdout(t, func() error {
		return Run([]string{"project", "export", "DEV", "--format", "json", "--url", url, "--token", tok})
	})
	if err != nil {
		t.Fatalf("export: %v", err)
	}
	var bundle map[string]any
	if err := json.Unmarshal([]byte(exported), &bundle); err != nil {
		t.Fatalf("export is not JSON: %v", err)
	}
	bundle["project"].(map[string]any)["key"] = "CPY"
	raw, _ := json.Marshal(bundle)
	out, err := captureStdout(t, func() error {
		return Run([]string{"project", "import", write("cpy.json", string(raw)), "--url", url, "--token", tok})
	})
	if err != nil || !strings.Contains(out, "(CPY)") {
		t.Fatalf("import: %q %v", out, err)
	}
	cpy, _ := st.GetProject("CPY")
	got, _ := st.ListLabels(cpy.ID)
	var g, w []string
	for _, l := range got {
		g = append(g, l.Name+"/"+l.Color)
	}
	for _, l := range want {
		w = append(w, l.Name+"/"+l.Color)
	}
	if !slices.Equal(g, w) {
		t.Fatalf("CPY labels %v, want DEV's %v", g, w)
	}
}
