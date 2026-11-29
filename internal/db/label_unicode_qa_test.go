package db

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"testing"
)

// QA tests for CreateLabel refusing names that differ from another label of
// the project only in case, Unicode included (fix/label-unicode-case).

func qaLabelProject(t *testing.T, st *Store, key string) *Project {
	t.Helper()
	p, err := st.CreateProject(key, key, "")
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func qaLabelNames(t *testing.T, st *Store, projectID string) []string {
	t.Helper()
	labels, err := st.ListLabels(projectID)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, l := range labels {
		out = append(out, l.Name)
	}
	sort.Strings(out)
	return out
}

func qaLabelID(t *testing.T, st *Store, projectID, name string) string {
	t.Helper()
	labels, _ := st.ListLabels(projectID)
	for _, l := range labels {
		if l.Name == name {
			return l.ID
		}
	}
	t.Fatalf("no label %q in %v", name, qaLabelNames(t, st, projectID))
	return ""
}

// Pairs across scripts. "conflict" pairs are case variants by Go's
// ToUpper/ToLower; "distinct" pairs are other words, or need normalization
// or full case folding, which is not promised.
func TestQALabelUnicodeScripts(t *testing.T) {
	cases := []struct {
		existing, candidate string
		conflict            bool
	}{
		{"lỗi", "LỖI", true},
		{"LỖI", "lỗi", true},
		{"Đã xong", "đÃ XONG", true},
		{"lỗi", "lôi", false},
		{"lỗi", "lối", false},
		{"Ошибка", "ОШИБКА", true},
		{"ошибка", "Ошибкa", false}, // last letter is Latin a
		{"Τέλος", "τέλοσ", true},    // final sigma
		{"ΣΦΆΛΜΑ", "σφάλμα", true},
		{"straße", "STRAẞE", true}, // capital sharp s
		{"straße", "STRASSE", false},
		{"İstanbul", "istanbul", true},
		{"Ǆungla", "ǆungla", true}, // titlecase digraph family
		{"ǅungla", "ǄUNGLA", true},
		{"Kelvin", "Kelvin", true},   // Kelvin sign
		{"ხარვეზი", "ᲮᲐᲠᲕᲔᲖᲘ", true}, // Georgian Mkhedruli / Mtavruli
		{"սխալ", "ՍԽԱԼ", true},       // Armenian
		{"错误", "错误", true},
		{"错误", "錯誤", false},
		{"バグ", "ばぐ", false},
		{"🐛 bug", "🐛 BUG", true},
		{"🐛", "🐞", false},
		{"bug", "ＢＵＧ", false}, // fullwidth letters fold to fullwidth
		{"bug", " BUG ", true},
		{"bug", "\tBug\n", true},
		{"bug", "　bug", true}, // ideographic space is trimmed
		{"my label", "MY  LABEL", false},
	}
	for i, c := range cases {
		t.Run(fmt.Sprintf("%d_%s_%s", i, c.existing, c.candidate), func(t *testing.T) {
			st := newTestStore(t)
			p := qaLabelProject(t, st, "DEV")
			if c.existing != "bug" {
				if _, err := st.CreateLabel(p.ID, c.existing, ""); err != nil {
					t.Fatalf("create %q: %v", c.existing, err)
				}
			}
			l, err := st.CreateLabel(p.ID, c.candidate, "")
			if c.conflict {
				if !errors.Is(err, ErrConflict) {
					t.Fatalf("create %q next to %q: want ErrConflict, got %v (%+v)", c.candidate, c.existing, err, l)
				}
				if !strings.Contains(err.Error(), fmt.Sprintf("%q", strings.TrimSpace(c.existing))) {
					t.Errorf("conflict does not name the existing label %q: %v", c.existing, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("create %q next to %q: want success, got %v", c.candidate, c.existing, err)
			}
		})
	}
}

// Precomposed and decomposed forms: no normalization is promised, so either
// outcome is acceptable, but it must be a clean create or a conflict, never
// another error, and the stored name keeps the caller's bytes.
func TestQALabelDecomposedForm(t *testing.T) {
	st := newTestStore(t)
	p := qaLabelProject(t, st, "DEV")
	if _, err := st.CreateLabel(p.ID, "lỗi", ""); err != nil { // U+1ED7
		t.Fatal(err)
	}
	decomposed := "LỖI"
	l, err := st.CreateLabel(p.ID, decomposed, "")
	switch {
	case err == nil:
		if l.Name != decomposed {
			t.Errorf("stored name %q, want the bytes sent %q", l.Name, decomposed)
		}
		t.Logf("decomposed LỖI accepted next to precomposed lỗi (no normalization)")
	case errors.Is(err, ErrConflict):
		t.Logf("decomposed LỖI refused: %v", err)
	default:
		t.Fatalf("decomposed: unexpected error %v", err)
	}
}

// Turkish dotless i: foldKey maps ı, I, i and İ to i, so two Turkish words
// differing only in dotted vs dotless i are one name. Recorded, not failed:
// saved filters fold the same way and SPEC says "as saved filters do".
func TestQALabelTurkishDotlessI(t *testing.T) {
	st := newTestStore(t)
	p := qaLabelProject(t, st, "DEV")
	if _, err := st.CreateLabel(p.ID, "kılıç", ""); err != nil {
		t.Fatal(err)
	}
	_, err := st.CreateLabel(p.ID, "kiliç", "")
	t.Logf("kiliç next to kılıç: %v", err)
	if err != nil && !errors.Is(err, ErrConflict) {
		t.Fatalf("unexpected error %v", err)
	}
}

// Long names: no limit, and the comparison still works.
func TestQALabelVeryLongName(t *testing.T) {
	st := newTestStore(t)
	p := qaLabelProject(t, st, "DEV")
	long := strings.Repeat("ữ", 20000)
	if _, err := st.CreateLabel(p.ID, long, ""); err != nil {
		t.Fatalf("create long: %v", err)
	}
	if _, err := st.CreateLabel(p.ID, strings.ToUpper(long), ""); !errors.Is(err, ErrConflict) {
		t.Fatalf("upper long: want ErrConflict, got %v", err)
	}
	if _, err := st.CreateLabel(p.ID, long+"a", ""); err != nil {
		t.Fatalf("long+a: %v", err)
	}
}

// Empty and whitespace-only names stay a validation error.
func TestQALabelBlankNames(t *testing.T) {
	st := newTestStore(t)
	p := qaLabelProject(t, st, "DEV")
	for _, name := range []string{"", "   ", " 　\t\n"} {
		if _, err := st.CreateLabel(p.ID, name, ""); !errors.Is(err, ErrValidation) {
			t.Errorf("create %q: want ErrValidation, got %v", name, err)
		}
	}
}

// An unknown project ID: the create is refused (foreign key), not stored.
func TestQALabelUnknownProject(t *testing.T) {
	st := newTestStore(t)
	if _, err := st.CreateLabel("no-such-project", "lỗi", ""); err == nil {
		t.Fatalf("create in unknown project succeeded")
	}
}

// Many goroutines creating case variants of one name at once: exactly one
// wins, every other gets ErrConflict (not a lock or other error), and
// creates in other projects all succeed.
func TestQALabelConcurrentCaseVariants(t *testing.T) {
	st := newTestStore(t)
	dev := qaLabelProject(t, st, "DEV")
	ops := qaLabelProject(t, st, "OPS")
	variants := []string{"lỗi", "LỖI", "Lỗi", "lỖi", "LỗI", " lỗi ", "lỗI", "LỖi"}
	const n = 48
	var wg sync.WaitGroup
	errs := make([]error, n)
	opsErrs := make([]error, n)
	for i := 0; i < n; i++ {
		wg.Add(2)
		go func(i int) {
			defer wg.Done()
			_, errs[i] = st.CreateLabel(dev.ID, variants[i%len(variants)], "")
		}(i)
		go func(i int) {
			defer wg.Done()
			_, opsErrs[i] = st.CreateLabel(ops.ID, fmt.Sprintf("Ошибка-%d", i), "")
		}(i)
	}
	wg.Wait()
	wins := 0
	for i, err := range errs {
		switch {
		case err == nil:
			wins++
		case errors.Is(err, ErrConflict):
		default:
			t.Errorf("goroutine %d: unexpected error %v", i, err)
		}
	}
	if wins != 1 {
		t.Errorf("want exactly one create to win, got %d", wins)
	}
	for i, err := range opsErrs {
		if err != nil {
			t.Errorf("OPS create %d: %v", i, err)
		}
	}
	var lois int
	for _, name := range qaLabelNames(t, st, dev.ID) {
		if foldKey(name) == foldKey("lỗi") {
			lois++
		}
	}
	if lois != 1 {
		t.Errorf("want one lỗi label stored, got %d: %v", lois, qaLabelNames(t, st, dev.ID))
	}
}

// Deleting a label frees its name in every case.
func TestQALabelDeleteThenRecreateOtherCase(t *testing.T) {
	st := newTestStore(t)
	p := qaLabelProject(t, st, "DEV")
	l, err := st.CreateLabel(p.ID, "lỗi", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteLabel(l.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateLabel(p.ID, "LỖI", ""); err != nil {
		t.Fatalf("recreate as LỖI: %v", err)
	}
	// The default "bug" too.
	if err := st.DeleteLabel(qaLabelID(t, st, p.ID, "bug")); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateLabel(p.ID, "BUG", ""); err != nil {
		t.Fatalf("recreate BUG: %v", err)
	}
}

// qaPrefixPair puts "lỗi" and "LỖI" in one project as an older version
// could, by inserting the second row directly.
func qaPrefixPair(t *testing.T, st *Store, p *Project) (lower, upper string) {
	t.Helper()
	l, err := st.CreateLabel(p.ID, "lỗi", "")
	if err != nil {
		t.Fatal(err)
	}
	upper = newID()
	if _, err := st.db.Exec(`INSERT INTO labels (id, project_id, name, color) VALUES (?, ?, ?, ?)`, upper, p.ID, "LỖI", "#000000"); err != nil {
		t.Fatalf("insert pre-fix duplicate: %v", err)
	}
	return l.ID, upper
}

// A project holding a pre-fix pair: further variants are refused naming one
// of the pair, unrelated names still work.
func TestQALabelPrefixPairBlocksFurtherVariants(t *testing.T) {
	st := newTestStore(t)
	p := qaLabelProject(t, st, "DEV")
	qaPrefixPair(t, st, p)
	for _, name := range []string{"Lỗi", "lỗi", "LỖI", "lỖi"} {
		_, err := st.CreateLabel(p.ID, name, "")
		if !errors.Is(err, ErrConflict) || !(strings.Contains(err.Error(), `"lỗi"`) || strings.Contains(err.Error(), `"LỖI"`)) {
			t.Errorf("create %q next to the pair: want ErrConflict naming one of them, got %v", name, err)
		}
	}
	if _, err := st.CreateLabel(p.ID, "lôi", ""); err != nil {
		t.Errorf("unrelated name: %v", err)
	}
}

// Issues referencing either member of a pre-fix pair by exact name get that
// label, and label filters by exact name find only those issues.
func TestQALabelPrefixPairIssuesAndFilters(t *testing.T) {
	st := newTestStore(t)
	p := qaLabelProject(t, st, "DEV")
	lowerID, upperID := qaPrefixPair(t, st, p)
	admin, _ := st.CreateFirstAdmin("a@velo.dev", "A", "secret123")
	a, err := st.CreateIssue(admin.ID, CreateIssueInput{ProjectRef: "DEV", Title: "lower", LabelIDs: []string{"lỗi"}})
	if err != nil {
		t.Fatal(err)
	}
	b, err := st.CreateIssue(admin.ID, CreateIssueInput{ProjectRef: "DEV", Title: "upper", LabelIDs: []string{"LỖI"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(a.Labels) != 1 || a.Labels[0].ID != lowerID {
		t.Errorf("issue with lỗi: labels %+v, want only %s", a.Labels, lowerID)
	}
	if len(b.Labels) != 1 || b.Labels[0].ID != upperID {
		t.Errorf("issue with LỖI: labels %+v, want only %s", b.Labels, upperID)
	}
	for ref, want := range map[string]string{"lỗi": "lower", "LỖI": "upper", lowerID: "lower", upperID: "upper"} {
		got, err := st.ListIssues(IssueFilter{ProjectRef: "DEV", Labels: []string{ref}})
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 || got[0].Title != want {
			t.Errorf("filter label %q: got %d issues %+v, want only %q", ref, len(got), got, want)
		}
	}
	// The query language goes through the same filter.
	f, err := ParseIssueQuery("label:LỖI")
	if err == nil {
		f.ProjectRef = "DEV"
		got, err := st.ListIssues(f)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 || got[0].Title != "upper" {
			t.Errorf("query label:LỖI: %+v", got)
		}
	} else {
		t.Logf("ParseIssueQuery: %v", err)
	}
}

// The batch importer with a pre-fix pair: an issue naming "lỗi" exactly gets
// the "lỗi" label and one naming "LỖI" gets "LỖI"; nothing new is created.
func TestQALabelPrefixPairBatchImportExactName(t *testing.T) {
	for run := 0; run < 10; run++ { // the importer's label map is filled in table order
		st := newTestStore(t)
		p := qaLabelProject(t, st, "DEV")
		lowerID, upperID := qaPrefixPair(t, st, p)
		admin, _ := st.CreateFirstAdmin("a@velo.dev", "A", "secret123")
		res, err := st.ImportIssues(admin.ID, "DEV", &ImportBatch{Source: "gh", Issues: []ImportIssue{
			{ExternalID: "1", Title: "lower", Labels: []string{"lỗi"}},
			{ExternalID: "2", Title: "upper", Labels: []string{"LỖI"}},
			{ExternalID: "3", Title: "mixed", Labels: []string{"Lỗi"}},
		}}, false)
		if err != nil {
			t.Fatal(err)
		}
		if len(res.LabelsCreated) != 0 {
			t.Fatalf("import created labels %v next to the pair", res.LabelsCreated)
		}
		if got := qaLabelNames(t, st, p.ID); len(got) != 6 {
			t.Fatalf("labels after import: %v", got)
		}
		issues, _ := st.ListIssues(IssueFilter{ProjectRef: "DEV"})
		for _, it := range issues {
			if len(it.Labels) != 1 {
				t.Fatalf("%s: labels %+v", it.Title, it.Labels)
			}
			id := it.Labels[0].ID
			if it.Title == "lower" && id != lowerID {
				t.Fatalf("run %d: issue naming lỗi got label %q", run, it.Labels[0].Name)
			}
			if it.Title == "upper" && id != upperID {
				t.Fatalf("run %d: issue naming LỖI got label %q", run, it.Labels[0].Name)
			}
		}
	}
}

// A batch on a clean project naming case variants creates one label, and
// CreateLabel afterwards refuses the other case.
func TestQALabelBatchImportThenCreate(t *testing.T) {
	st := newTestStore(t)
	p := qaLabelProject(t, st, "DEV")
	admin, _ := st.CreateFirstAdmin("a@velo.dev", "A", "secret123")
	res, err := st.ImportIssues(admin.ID, "DEV", &ImportBatch{Source: "gh", Issues: []ImportIssue{
		{ExternalID: "1", Title: "a", Labels: []string{"Ошибка", "lỗi"}},
		{ExternalID: "2", Title: "b", Labels: []string{"ОШИБКА", "LỖI"}},
	}}, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.LabelsCreated) != 2 {
		t.Fatalf("labels created: %v", res.LabelsCreated)
	}
	for _, name := range []string{"ошибка", "Lỗi"} {
		if _, err := st.CreateLabel(p.ID, name, ""); !errors.Is(err, ErrConflict) {
			t.Errorf("create %q after import: want ErrConflict, got %v", name, err)
		}
	}
}

// SPEC: "lỗi and LỖI are one name". With only "lỗi" in the project, an issue
// that names "LỖI" refers to that label; refusing it as unknown contradicts
// both the Label row and the Issue row ("a label the project does not have").
func TestQALabelIssueByOtherUnicodeCase(t *testing.T) {
	st := newTestStore(t)
	p := qaLabelProject(t, st, "DEV")
	l, err := st.CreateLabel(p.ID, "lỗi", "")
	if err != nil {
		t.Fatal(err)
	}
	admin, _ := st.CreateFirstAdmin("a@velo.dev", "A", "secret123")
	// ASCII case: works today.
	if _, err := st.CreateIssue(admin.ID, CreateIssueInput{ProjectRef: "DEV", Title: "ascii", LabelIDs: []string{"BUG"}}); err != nil {
		t.Fatalf("label BUG: %v", err)
	}
	it, err := st.CreateIssue(admin.ID, CreateIssueInput{ProjectRef: "DEV", Title: "unicode", LabelIDs: []string{"LỖI"}})
	if err != nil {
		t.Fatalf("issue with label LỖI while the project has lỗi (one name per SPEC): %v", err)
	}
	if len(it.Labels) != 1 || it.Labels[0].ID != l.ID {
		t.Fatalf("labels %+v, want lỗi", it.Labels)
	}
	got, err := st.ListIssues(IssueFilter{ProjectRef: "DEV", Labels: []string{"LỖI"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("filter label LỖI: %d issues, want 1", len(got))
	}
}

// JSON export then import of a project with a pre-fix pair: one label, and
// issues that had either keep it.
func TestQALabelPrefixPairExportImportMerges(t *testing.T) {
	st := newTestStore(t)
	p := qaLabelProject(t, st, "DEV")
	qaPrefixPair(t, st, p)
	admin, _ := st.CreateFirstAdmin("a@velo.dev", "A", "secret123")
	if _, err := st.CreateIssue(admin.ID, CreateIssueInput{ProjectRef: "DEV", Title: "lower", LabelIDs: []string{"lỗi"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateIssue(admin.ID, CreateIssueInput{ProjectRef: "DEV", Title: "upper", LabelIDs: []string{"LỖI"}}); err != nil {
		t.Fatal(err)
	}
	b, err := st.ExportProjectJSON("DEV")
	if err != nil {
		t.Fatal(err)
	}
	b.Project.Key = "COPY"
	np, err := st.ImportProjectJSON(admin.ID, b)
	if err != nil {
		t.Fatal(err)
	}
	var lois []string
	for _, name := range qaLabelNames(t, st, np.ID) {
		if foldKey(name) == foldKey("lỗi") {
			lois = append(lois, name)
		}
	}
	if len(lois) != 1 {
		t.Fatalf("imported lỗi labels: %v, want one", lois)
	}
	issues, _ := st.ListIssues(IssueFilter{ProjectRef: "COPY"})
	if len(issues) != 2 {
		t.Fatalf("imported issues: %d", len(issues))
	}
	for _, it := range issues {
		if len(it.Labels) != 1 || it.Labels[0].Name != lois[0] {
			t.Errorf("%s: labels %+v", it.Title, it.Labels)
		}
	}
	if _, err := st.CreateLabel(np.ID, "LỖI", ""); !errors.Is(err, ErrConflict) {
		t.Errorf("create LỖI in the imported project: want ErrConflict, got %v", err)
	}
}

// A JSON bundle (hand-written) with a label that is a Unicode case variant
// of another: the first counts.
func TestQALabelJSONImportBundleVariants(t *testing.T) {
	st := newTestStore(t)
	admin, _ := st.CreateFirstAdmin("a@velo.dev", "A", "secret123")
	b := &ExportBundle{
		Project: Project{Key: "NEW", Name: "New"},
		Labels:  []Label{{Name: "Σφάλμα"}, {Name: "ΣΦΆΛΜΑ"}, {Name: " σφάλμα "}},
		Issues:  []ExportIssue{{Identifier: "NEW-1", Title: "x", StateName: "Todo", Labels: []string{"σφάλμα"}}},
	}
	np, err := st.ImportProjectJSON(admin.ID, b)
	if err != nil {
		t.Fatal(err)
	}
	if got := qaLabelNames(t, st, np.ID); len(got) != 1 || got[0] != "Σφάλμα" {
		t.Fatalf("labels: %v", got)
	}
}
