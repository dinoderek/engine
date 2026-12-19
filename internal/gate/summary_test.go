package gate

import (
	"slices"
	"testing"
	"time"
)

func TestParseSummary(t *testing.T) {
	t.Parallel()
	got, err := ParseSummary("# Quality gate results\n\nRun started: 2026-12-19T12:00:00Z\n\n" +
		"- PASS format (0.4s) — .test-ai-results/format.txt\n- FAIL unit (61.5s) — .test-ai-results/unit.txt\n\nOverall: FAIL\n")
	if err != nil {
		t.Fatal(err)
	}
	if !got.Started.Equal(time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)) ||
		!slices.Equal(got.Lanes, []SummaryLane{{"format", true, 0.4}, {"unit", false, 61.5}}) {
		t.Errorf("summary %+v", got)
	}
}

func TestParseSummaryRefuses(t *testing.T) {
	t.Parallel()
	for name, text := range map[string]string{
		"no start":   "- PASS unit (1.0s)\n",
		"bad start":  "Run started: yesterday\n- PASS unit (1.0s)\n",
		"no lane":    "Run started: 2026-12-19T12:00:00Z\n",
		"empty file": "",
	} {
		if _, err := ParseSummary(text); err == nil {
			t.Errorf("%s parsed", name)
		}
	}
}
