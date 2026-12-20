package gatecmd

import (
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/gate"
)

// A summary stating the run's elapsed time and result sends a record of
// that wall time and outcome, though every lane passed in less; one no run
// can be sends nothing and warns once, leaving the exit code 0.
func TestRecordSendsTheRunsElapsedTimeAndResult(t *testing.T) {
	t.Parallel()
	g := newRecordRig(t, map[string]string{".test-ai-results/summary.md": recordSummary + "Run elapsed: 70.0s\nRun result: FAIL\n"})
	code, _, errOut := g.record()
	sent := g.submitted()
	if code != 0 || errOut != "" || len(sent) != 1 {
		t.Fatalf("exit %d, stderr %q, %d records sent", code, errOut, len(sent))
	}
	if run := sent[0].Run; run.Seconds != 70 || run.Result != gate.Fail || sent[0].Lanes[1].Seconds != 61.5 || sent[0].Lanes[1].Result != gate.Pass {
		t.Errorf("the run row %+v, lanes %+v", run, sent[0].Lanes)
	}
	g = newRecordRig(t, map[string]string{".test-ai-results/summary.md": recordSummary + "Run elapsed: 60.0s\n"})
	code, out, errOut := g.record()
	if code != 0 || out != "" || !strings.Contains(errOut, "shorter than its longest lane") || strings.Count(errOut, "\n") != 1 || len(g.submitted()) != 0 {
		t.Errorf("an impossible summary: exit %d, stdout %q, stderr %q", code, out, errOut)
	}
}
