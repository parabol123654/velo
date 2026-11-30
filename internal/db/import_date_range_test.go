package db

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

// The driver writes times with Time.String and cannot read back a year
// outside 0..9999, so an imported date there would break every list that
// includes the row. Such a date is refused; year 0 in UTC still imports.
func TestImportRefusesDatesOutsideStoredYears(t *testing.T) {
	st, admin, _ := importFixture(t)
	batch := func(raw string) *ImportBatch {
		var b ImportBatch
		if err := json.Unmarshal([]byte(raw), &b); err != nil {
			t.Fatal(err)
		}
		return &b
	}
	for _, raw := range []string{
		`{"source":"qa","issues":[{"external_id":"1","title":"t","created_at":"0000-01-01T00:00:00+01:00"}]}`,
		`{"source":"qa","issues":[{"external_id":"1","title":"t","comments":[{"external_id":"c","body":"x","created_at":"0000-01-01T00:00:00+01:00"}]}]}`,
		`{"source":"qa","issues":[{"external_id":"1","title":"t","created_at":"9999-12-31T23:00:00-05:00"}]}`,
	} {
		if _, err := st.ImportIssues(admin.ID, "DEV", batch(raw), false); !errors.Is(err, ErrValidation) || !strings.Contains(err.Error(), "created_at") {
			t.Fatalf("%s: want a validation error about created_at, got %v", raw, err)
		}
	}
	if _, err := st.ImportIssues(admin.ID, "DEV", batch(`{"source":"qa","issues":[{"external_id":"2","title":"t","created_at":"0001-01-01T00:00:00+01:00"}]}`), false); err != nil {
		t.Fatalf("year 0 in UTC: %v", err)
	}
	if _, err := st.ListIssues(IssueFilter{ProjectRef: "DEV"}); err != nil {
		t.Fatalf("the project no longer lists: %v", err)
	}
}
