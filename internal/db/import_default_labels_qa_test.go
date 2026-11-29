package db

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
)

// qaIssueLabels gives "IDENT=a|b" (label names sorted) for each issue of a
// project, sorted, to compare issues' labels across projects by number.
func qaIssueLabels(t *testing.T, st *Store, projectRef string) []string {
	t.Helper()
	issues, err := st.ListIssues(IssueFilter{ProjectRef: projectRef})
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, it := range issues {
		var names []string
		for _, l := range it.Labels {
			names = append(names, l.Name)
		}
		slices.Sort(names)
		out = append(out, fmt.Sprintf("%d=%s", it.Number, strings.Join(names, "|")))
	}
	slices.Sort(out)
	return out
}

func qaImportRaw(t *testing.T, st *Store, actor, raw string) (*Project, error) {
	t.Helper()
	var b ExportBundle
	if err := json.Unmarshal([]byte(raw), &b); err != nil {
		t.Fatalf("bundle JSON: %v", err)
	}
	return st.ImportProjectJSON(actor, &b)
}

func qaRoundTrip(t *testing.T, st *Store, actor, src, dst string) *Project {
	t.Helper()
	b, err := st.ExportProjectJSON(src)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	m["project"].(map[string]any)["key"] = dst
	raw, _ = json.Marshal(m)
	p, err := qaImportRaw(t, st, actor, string(raw))
	if err != nil {
		t.Fatalf("import %s as %s: %v", src, dst, err)
	}
	return p
}

// Export → JSON → import of a project whose defaults were deleted or
// "recolored" (deleted and recreated), with Unicode labels, labels on many
// issues and issues with several labels, gives exactly the same labels and
// the same labels on each issue; a second round trip changes nothing.
func TestQAImportLabelsRoundTripEditedProject(t *testing.T) {
	st := newTestStore(t)
	admin, _ := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	src, _ := st.CreateProject("SRC", "Source", "")
	labels, _ := st.ListLabels(src.ID)
	for _, l := range labels {
		switch l.Name {
		case "bug", "chore":
			if err := st.DeleteLabel(l.ID); err != nil {
				t.Fatal(err)
			}
		}
	}
	// "Recolor" bug: delete and recreate in another case and color.
	ids := map[string]string{}
	for _, nc := range [][2]string{{"Bug", "#000000"}, {"lỗi nghiêm trọng", "#abcdef"}, {"Τέλος", ""}, {"日本語", "#123456"}} {
		l, err := st.CreateLabel(src.ID, nc[0], nc[1])
		if err != nil {
			t.Fatalf("create %q: %v", nc[0], err)
		}
		ids[nc[0]] = l.ID
	}
	labels, _ = st.ListLabels(src.ID)
	for _, l := range labels {
		ids[l.Name] = l.ID
	}
	for i := range 12 {
		var lbs []string
		lbs = append(lbs, ids["Bug"]) // on every issue
		if i%2 == 0 {
			lbs = append(lbs, ids["lỗi nghiêm trọng"], ids["feature"])
		}
		if i%3 == 0 {
			lbs = append(lbs, ids["Τέλος"], ids["日本語"], ids["improvement"])
		}
		if _, err := st.CreateIssue(admin.ID, CreateIssueInput{ProjectRef: "SRC", Title: fmt.Sprintf("t%d", i), LabelIDs: lbs}); err != nil {
			t.Fatal(err)
		}
	}
	want := labelSummary(t, st, src.ID)
	wantIssues := qaIssueLabels(t, st, "SRC")

	dst := qaRoundTrip(t, st, admin.ID, "SRC", "DST")
	if got := labelSummary(t, st, dst.ID); got != want {
		t.Fatalf("labels after round trip:\n got %s\nwant %s", got, want)
	}
	if got := qaIssueLabels(t, st, "DST"); !slices.Equal(got, wantIssues) {
		t.Fatalf("issue labels after round trip:\n got %v\nwant %v", got, wantIssues)
	}
	again := qaRoundTrip(t, st, admin.ID, "DST", "DST2")
	if got := labelSummary(t, st, again.ID); got != want {
		t.Fatalf("labels after second round trip: %s", got)
	}
	if got := qaIssueLabels(t, st, "DST2"); !slices.Equal(got, wantIssues) {
		t.Fatalf("issue labels after second round trip: %v", got)
	}
	// The source is untouched.
	if got := labelSummary(t, st, src.ID); got != want {
		t.Fatalf("source labels changed: %s", got)
	}
}

// Missing key and null keep the four defaults (and issues may use them in
// any case); [] gives none, and then any issue label is refused; a refused
// import creates nothing.
func TestQAImportLabelsMissingNullEmpty(t *testing.T) {
	st := newTestStore(t)
	admin, _ := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	defaults := "bug/#ef4444,chore/#64748b,feature/#6366f1,improvement/#0ea5e9"
	for _, tc := range []struct{ key, labels, want string }{
		{"MISS", ``, defaults},
		{"NUL", `"labels":null,`, defaults},
		{"EMPTY", `"labels":[],`, ""},
	} {
		raw := fmt.Sprintf(`{"project":{"key":%q,"name":"x"},%s"issues":[{"identifier":"O-1","title":"t"}]}`, tc.key, tc.labels)
		p, err := qaImportRaw(t, st, admin.ID, raw)
		if err != nil {
			t.Fatalf("%s: %v", tc.key, err)
		}
		if got := labelSummary(t, st, p.ID); got != tc.want {
			t.Fatalf("%s labels: %q, want %q", tc.key, got, tc.want)
		}
	}

	p, err := qaImportRaw(t, st, admin.ID, `{"project":{"key":"CASE","name":"x"},"labels":null,"issues":[{"identifier":"O-1","title":"t","labels":["BUG"," Feature ","bug"]}]}`)
	if err != nil {
		t.Fatalf("null labels, issue using defaults in other case: %v", err)
	}
	if got := qaIssueLabels(t, st, p.ID); !slices.Equal(got, []string{"1=bug|feature"}) {
		t.Fatalf("issue labels: %v", got)
	}

	for _, tc := range []struct{ key, labels, issueLabels, wantIn string }{
		{"E1", `[]`, `["feature"]`, `O-1: \"feature\"`},
		{"E2", `[]`, `[""]`, `O-1: \"\"`},
		{"E3", `[{"name":"bug"}]`, `["bug","chore","improvement"]`, `O-1: \"chore\", O-1: \"improvement\"`},
		{"E4", `[{"name":"lỗi"}]`, `["LỖI","lôi"]`, `O-1: \"lôi\"`},
	} {
		raw := fmt.Sprintf(`{"project":{"key":%q,"name":"x"},"labels":%s,"issues":[{"identifier":"O-1","title":"t","labels":%s}]}`, tc.key, tc.labels, tc.issueLabels)
		_, err := qaImportRaw(t, st, admin.ID, raw)
		want := strings.ReplaceAll(tc.wantIn, `\"`, `"`)
		if !errors.Is(err, ErrValidation) || !strings.Contains(err.Error(), want) {
			t.Fatalf("%s: want validation error containing %s, got %v", tc.key, want, err)
		}
		if _, err := st.GetProject(tc.key); err == nil {
			t.Fatalf("%s: refused import created the project", tc.key)
		}
	}
}

// Of names equal ignoring case and surrounding spaces, Unicode included,
// the first counts (its spelling, trimmed, and its color); issues using any
// spelling, even several on one issue, get that one label once.
func TestQAImportLabelsDuplicateNames(t *testing.T) {
	st := newTestStore(t)
	admin, _ := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	p, err := qaImportRaw(t, st, admin.ID, `{"project":{"key":"DUP","name":"Dup"},
		"labels":[{"name":"  Lỗi  "},{"name":"LỖI","color":"#ffffff"},{"name":"lỗi","color":"#000000"},
		          {"name":"ΤΈΛΟΣ","color":"#111111"},{"name":"τέλος","color":"#222222"},
		          {"name":"bug","color":""},{"name":"BUG","color":"#ef4444"}],
		"issues":[{"identifier":"O-1","title":"a","labels":["lỗi","LỖI"," Lỗi","τέλος","Bug"]},
		          {"identifier":"O-2","title":"b","labels":["ΤΈΛΟΣ"]}]}`)
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	// Empty color: #6366f1 even for a default's name (not bug's #ef4444).
	if got := labelSummary(t, st, p.ID); got != "Lỗi/#6366f1,bug/#6366f1,ΤΈΛΟΣ/#111111" {
		t.Fatalf("labels: %s", got)
	}
	if got := qaIssueLabels(t, st, p.ID); !slices.Equal(got, []string{"1=Lỗi|bug|ΤΈΛΟΣ", "2=ΤΈΛΟΣ"}) {
		t.Fatalf("issue labels: %v", got)
	}
}

// A name of spaces only, among other labels, is refused before anything.
func TestQAImportLabelsBlankName(t *testing.T) {
	st := newTestStore(t)
	admin, _ := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	for i, labels := range []string{`[{"name":"ok"},{"name":"   "}]`, `[{"name":"\t\n"}]`, `[{"color":"#ffffff"}]`, `[null]`} {
		key := fmt.Sprintf("BL%d", i)
		_, err := qaImportRaw(t, st, admin.ID, fmt.Sprintf(`{"project":{"key":%q,"name":"x"},"labels":%s}`, key, labels))
		if !errors.Is(err, ErrValidation) || !strings.Contains(err.Error(), "label with no name") {
			t.Fatalf("%s: %v", labels, err)
		}
		if _, err := st.GetProject(key); err == nil {
			t.Fatalf("%s: project created", labels)
		}
	}
}

// Label filters after import: label: (ASCII and Unicode in the same case),
// and a default the bundle omitted matches nothing rather than erroring.
func TestQAImportLabelsFilters(t *testing.T) {
	st := newTestStore(t)
	admin, _ := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	p, err := qaImportRaw(t, st, admin.ID, `{"project":{"key":"FLT","name":"F"},
		"labels":[{"name":"infra"},{"name":"lỗi"}],
		"issues":[{"identifier":"O-1","title":"a","labels":["INFRA"]},{"identifier":"O-2","title":"b","labels":["infra","LỖI"]},{"identifier":"O-3","title":"c"}]}`)
	if err != nil {
		t.Fatal(err)
	}
	count := func(q string) int {
		t.Helper()
		f, err := ParseIssueQuery(q)
		if err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		f.ProjectRef = p.ID
		list, err := st.ListIssues(f)
		if err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		return len(list)
	}
	for q, want := range map[string]int{"label:Infra": 2, "label:lỗi": 1, "label:infra label:lỗi": 1, "label:bug": 0, "label:feature": 0} {
		if got := count(q); got != want {
			t.Fatalf("%s: %d issues, want %d", q, got, want)
		}
	}
}

// The batch importer into a project imported with labels reuses them by
// name ignoring case (Unicode included) and creates the missing ones,
// defaults included, in the default color; CreateLabel defaults the same.
func TestQAImportLabelsThenBatchImport(t *testing.T) {
	st := newTestStore(t)
	admin, _ := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	p, err := qaImportRaw(t, st, admin.ID, `{"project":{"key":"BAT","name":"B"},"labels":[{"name":"LỖI","color":"#010101"}]}`)
	if err != nil {
		t.Fatal(err)
	}
	res, err := st.ImportIssues(admin.ID, "BAT", &ImportBatch{Source: "qa", Issues: []ImportIssue{
		{ExternalID: "x#1", Title: "a", Labels: []string{"lỗi", "bug", "Bug", " Mới "}},
	}}, false)
	if err != nil {
		t.Fatalf("batch: %v", err)
	}
	if !slices.Equal(res.LabelsCreated, []string{"bug", "Mới"}) {
		t.Fatalf("labels created: %v", res.LabelsCreated)
	}
	if _, err := st.CreateLabel(p.ID, "chore", ""); err != nil {
		t.Fatal(err)
	}
	if got := labelSummary(t, st, p.ID); got != "LỖI/#010101,Mới/#6366f1,bug/#6366f1,chore/#6366f1" {
		t.Fatalf("labels: %s", got)
	}
	if got := qaIssueLabels(t, st, p.ID); !slices.Equal(got, []string{"1=LỖI|Mới|bug"}) {
		t.Fatalf("issue labels: %v", got)
	}
}

// Concurrent imports: each of several keys gets exactly its own labels;
// of several imports of one key, one wins with exactly its labels and the
// others fail without touching it.
func TestQAImportLabelsConcurrent(t *testing.T) {
	st := newTestStore(t)
	admin, _ := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	const n = 8
	var wg sync.WaitGroup
	errs := make([]error, 2*n)
	for i := range n {
		wg.Add(2)
		go func(i int) {
			defer wg.Done()
			_, errs[i] = qaImportRaw(t, st, admin.ID, fmt.Sprintf(`{"project":{"key":"K%d","name":"x"},"labels":[{"name":"own%d","color":"#00000%d"}],"issues":[{"identifier":"O-1","title":"t","labels":["OWN%d"]}]}`, i, i, i, i))
		}(i)
		go func(i int) {
			defer wg.Done()
			_, errs[n+i] = qaImportRaw(t, st, admin.ID, fmt.Sprintf(`{"project":{"key":"SAME","name":"x"},"labels":[{"name":"same%d"}]}`, i))
		}(i)
	}
	wg.Wait()
	for i := range n {
		if errs[i] != nil {
			t.Fatalf("K%d: %v", i, errs[i])
		}
		p, _ := st.GetProject(fmt.Sprintf("K%d", i))
		if got, want := labelSummary(t, st, p.ID), fmt.Sprintf("own%d/#00000%d", i, i); got != want {
			t.Fatalf("K%d labels: %s, want %s", i, got, want)
		}
		if got, want := qaIssueLabels(t, st, p.ID), []string{fmt.Sprintf("1=own%d", i)}; !slices.Equal(got, want) {
			t.Fatalf("K%d issue labels: %v", i, got)
		}
	}
	winner := -1
	for i := range n {
		if errs[n+i] == nil {
			if winner >= 0 {
				t.Fatalf("two imports of SAME succeeded: %d and %d", winner, i)
			}
			winner = i
		} else if !errors.Is(errs[n+i], ErrConflict) {
			t.Fatalf("losing import of SAME: %v", errs[n+i])
		}
	}
	if winner < 0 {
		t.Fatal("no import of SAME succeeded")
	}
	p, _ := st.GetProject("SAME")
	if got, want := labelSummary(t, st, p.ID), fmt.Sprintf("same%d/#6366f1", winner); got != want {
		t.Fatalf("SAME labels: %s, want %s", got, want)
	}
}
