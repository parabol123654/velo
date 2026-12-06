package importer

import (
	"strings"
	"testing"
	"time"
)

// QA for #5: Jira's Due Date column in the formats Jira and spreadsheets
// write, an unreadable value, and the column name in another case.
func TestQAJiraDueDateFormats(t *testing.T) {
	cases := []struct{ in, want string }{
		{"15/Jan/27 12:00 AM", "2027-01-15"},
		{"15/Jan/27 11:59 PM", "2027-01-15"}, // not moved to another day
		{"29/Feb/24", "2024-02-29"},
		{"29/Feb/2024 3:04 PM", "2024-02-29"},
		{"2027-03-04", "2027-03-04"},
		{"2027-03-04 23:30", "2027-03-04"},
		{"2027-03-04T23:30:00-05:00", "2027-03-04"}, // as written, not UTC
		{"2027-03-04T00:30:00+09:00", "2027-03-04"},
		{"  05/Feb/27  ", "2027-02-05"},
		{"", ""},
		{"31/Feb/27", ""}, // no such day
		{"next week", ""},
	}
	var sb strings.Builder
	sb.WriteString("Summary,Issue key,due date\n") // header case differs from "Due Date"
	for i, c := range cases {
		sb.WriteString("T,WEB-" + string(rune('A'+i)) + ",\"" + c.in + "\"\n")
	}
	b, warnings, err := (&JiraCSV{}).Batch(strings.NewReader(sb.String()))
	if err != nil {
		t.Fatal(err)
	}
	if len(b.Issues) != len(cases) {
		t.Fatalf("issues = %d, want %d", len(b.Issues), len(cases))
	}
	for i, c := range cases {
		if got := b.Issues[i].DueDate; got != c.want {
			t.Errorf("Due Date %q -> %q, want %q", c.in, got, c.want)
		}
		if got := b.Issues[i].DueDate; got != "" {
			if p, err := time.Parse(time.DateOnly, got); err != nil || p.Format(time.DateOnly) != got {
				t.Errorf("Due Date %q -> %q, which the server would refuse", c.in, got)
			}
		}
	}
	found := false
	for _, w := range warnings {
		if strings.Contains(w, "due date") || strings.Contains(w, "Due Date") {
			found = true
		}
	}
	if !found {
		t.Errorf("no warning for unreadable due dates: %q", warnings)
	}
}
