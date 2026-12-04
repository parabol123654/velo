package server

import (
	"encoding/json"
	"net/http"
	"testing"
)

// Gap 9: ?summary=1 lists issues without their descriptions (the board does
// not show them); without it the list is unchanged.
func TestListIssuesSummaryParam(t *testing.T) {
	base, _, admin, _ := xoSetup(t)
	if c, b := call(t, "POST", base+"/api/issues", admin, `{"project_ref":"DEV","title":"desc","description":"long body"}`); c != http.StatusCreated {
		t.Fatalf("create: %d %s", c, b)
	}
	descOf := func(url string) map[string]string {
		t.Helper()
		c, body := call(t, "GET", url, admin, "")
		if c != http.StatusOK {
			t.Fatalf("GET %s: %d %s", url, c, body)
		}
		var list []map[string]any
		if err := json.Unmarshal([]byte(body), &list); err != nil {
			t.Fatal(err)
		}
		out := map[string]string{}
		for _, it := range list {
			d, _ := it["description"].(string)
			out[it["title"].(string)] = d
		}
		return out
	}
	if d := descOf(base + "/api/issues?project=DEV"); d["desc"] != "long body" {
		t.Fatalf("default list must keep descriptions: %v", d)
	}
	if d := descOf(base + "/api/issues?project=DEV&summary=1"); len(d) != 2 || d["desc"] != "" {
		t.Fatalf("summary list must leave descriptions out: %v", d)
	}
}
