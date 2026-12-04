package importer

import (
	"strings"
	"testing"
)

// #5: Jira's Due Date column becomes the issue's due date.
func TestJiraDueDate(t *testing.T) {
	csv := "Summary,Issue key,Due Date\n" +
		"Dated,WEB-1,15/Jan/27 12:00 AM\n" +
		"Undated,WEB-2,\n"
	b, _, err := (&JiraCSV{}).Batch(strings.NewReader(csv))
	if err != nil {
		t.Fatal(err)
	}
	if b.Issues[0].DueDate != "2027-01-15" || b.Issues[1].DueDate != "" {
		t.Fatalf("due dates = %q, %q", b.Issues[0].DueDate, b.Issues[1].DueDate)
	}
}

// Jira can write a due date without a time.
func TestJiraDueDateWithoutTime(t *testing.T) {
	csv := "Summary,Issue key,Due Date\n" +
		"Two digits,WEB-1,05/Feb/27\n" +
		"One digit,WEB-2,5/Feb/27\n"
	b, warnings, err := (&JiraCSV{}).Batch(strings.NewReader(csv))
	if err != nil {
		t.Fatal(err)
	}
	if b.Issues[0].DueDate != "2027-02-05" || b.Issues[1].DueDate != "2027-02-05" {
		t.Fatalf("due dates = %q, %q (warnings %q)", b.Issues[0].DueDate, b.Issues[1].DueDate, warnings)
	}
}
