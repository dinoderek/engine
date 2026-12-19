package control

import (
	"os"
	"reflect"
	"strings"
	"testing"
)

func TestReviewerReportFixture(t *testing.T) {
	t.Parallel()
	report, err := os.ReadFile("testdata/reviewer-report.txt")
	if err != nil {
		t.Fatal(err)
	}
	if verdict, err := ReportVerdict(string(report)); err != nil || verdict != VerdictApproved {
		t.Fatalf("verdict = %q, %v", verdict, err)
	}
	got, err := ReportFindings(string(report))
	want := []BlockFinding{{
		Classification: FindingOptional,
		File:           "internal/queue/queue.go",
		Line:           42,
		Explanation:    "This comment omits the retry condition, which makes the exit hard to follow.",
		Fix:            "Name the retry condition in the comment.",
	}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("findings = %+v, %v; want %+v", got, err, want)
	}
}

// fenced is a report with the verdict line, some prose and the given blocks.
func fenced(verdict string, blocks ...string) string {
	out := "Verdict: " + verdict + "\n\nThe diff does what the card says.\n"
	for _, b := range blocks {
		out += "\n```" + FindingsBlock + "\n" + b + "\n```\n"
	}
	return out
}

func TestReportVerdictIsTheFirstLine(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ report, want, err string }{
		{"Verdict: APPROVED\nfine", VerdictApproved, ""},
		{"\n  \nVerdict: CHANGES_REQUESTED  \nfix it", VerdictChangesRequested, ""},
		{"Verdict: approved\n", "", `first line is "Verdict: approved"`},
		{"Looks good.\nVerdict: APPROVED", "", `first line is "Looks good."`},
		{"Verdict: APPROVED with notes", "", "not \"Verdict: APPROVED\""},
		{" \n\n", "", "the report is empty"},
	} {
		got, err := ReportVerdict(c.report)
		if got != c.want || (err == nil) != (c.err == "") || err != nil && !strings.Contains(err.Error(), c.err) {
			t.Errorf("%q: %q, %v; want %q, %q", c.report, got, err, c.want, c.err)
		}
	}
}

func TestReportFindingsParsesTheOneBlock(t *testing.T) {
	t.Parallel()
	report := fenced(VerdictChangesRequested, `[
 {"classification": "must-fix", "file": "internal/x.go", "line": 12, "explanation": "nil map", "fix": "make it"},
 {"classification": "optional", "location": "PR body", "explanation": "terse", "fix": "say more"}
]`) + "\n```go\n// an unrelated block stays out\n```\n"
	got, err := ReportFindings(report)
	want := []BlockFinding{
		{Classification: FindingMustFix, File: "internal/x.go", Line: 12, Explanation: "nil map", Fix: "make it"},
		{Classification: FindingOptional, Location: "PR body", Explanation: "terse", Fix: "say more"},
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v, %v", got, err)
	}
	if got, err = ReportFindings(fenced(VerdictApproved, "[]")); err != nil || got == nil || len(got) != 0 {
		t.Fatalf("an empty block: %+v, %v", got, err)
	}
	// A longer fence or tildes open it too, and a shorter line of backticks
	// inside it does not close it.
	tilde := "Verdict: APPROVED\n~~~~ " + FindingsBlock + "\n[]\n~~~~\n"
	long := "Verdict: APPROVED\n````" + FindingsBlock + "\n[\n```\n]\n````\n"
	if _, err = ReportFindings(tilde); err != nil {
		t.Errorf("a tilde fence: %v", err)
	}
	if _, err = ReportFindings(long); err == nil || !strings.Contains(err.Error(), "not a JSON array") {
		t.Errorf("a block whose body holds a shorter fence: %v", err)
	}
}

func TestReportFindingsSaysWhatIsWrongWithTheBlock(t *testing.T) {
	t.Parallel()
	good := `{"classification": "optional", "file": "a.go", "explanation": "e", "fix": "f"}`
	for name, c := range map[string]struct{ report, err string }{
		"missing":              {"Verdict: APPROVED\nNo findings.", "has no fenced engine-findings block"},
		"several":              {fenced(VerdictApproved, "[]", "[]"), "has 2 fenced engine-findings blocks"},
		"unclosed":             {"Verdict: APPROVED\n```" + FindingsBlock + "\n[]\n", "never closed"},
		"malformed JSON":       {fenced(VerdictApproved, "[{"), "not a JSON array of findings"},
		"an object":            {fenced(VerdictApproved, good), "not a JSON array of findings"},
		"null":                 {fenced(VerdictApproved, "null"), "give [] for no findings"},
		"two values":           {fenced(VerdictApproved, "[] []"), "more than one JSON value"},
		"unknown field":        {fenced(VerdictApproved, `[{"classification": "optional", "file": "a.go", "explanation": "e", "fix": "f", "severity": "high"}]`), `unknown field "severity"`},
		"unknown class":        {fenced(VerdictApproved, `[{"classification": "nit", "file": "a.go", "explanation": "e", "fix": "f"}]`), `finding 1 of the engine-findings block: classification is "nit"`},
		"no file or location":  {fenced(VerdictApproved, `[`+good+`, {"classification": "optional", "explanation": "e", "fix": "f"}]`), "finding 2 of the engine-findings block: give a file, a location, or both"},
		"line without a file":  {fenced(VerdictApproved, `[{"classification": "optional", "location": "x", "line": 3, "explanation": "e", "fix": "f"}]`), "a line is a positive number within a file"},
		"negative line":        {fenced(VerdictApproved, `[{"classification": "optional", "file": "a.go", "line": -1, "explanation": "e", "fix": "f"}]`), "a line is a positive number"},
		"no explanation":       {fenced(VerdictApproved, `[{"classification": "optional", "file": "a.go", "explanation": " ", "fix": "f"}]`), "explanation is required"},
		"no fix":               {fenced(VerdictApproved, `[{"classification": "must-fix", "file": "a.go", "explanation": "e"}]`), "fix is required"},
		"missing class":        {fenced(VerdictApproved, `[{"file": "a.go", "explanation": "e", "fix": "f"}]`), `classification is ""`},
		"block in another one": {"Verdict: APPROVED\n```text\n```" + FindingsBlock + "\n```\n", "has no fenced engine-findings block"},
	} {
		got, err := ReportFindings(c.report)
		if err == nil || got != nil || !strings.Contains(err.Error(), c.err) {
			t.Errorf("%s: %+v, %v; want an error with %q", name, got, err, c.err)
		}
	}
}

func TestClipCutsLongTextOnly(t *testing.T) {
	t.Parallel()
	if clip("short", 10) != "short" || clip("a long line", 6) != "a long…" {
		t.Fatal(clip("a long line", 6))
	}
}
