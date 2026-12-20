package hostops

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/gate"
)

// The run summary carries the gate run's elapsed time and result to the
// coordinator when summary.md states them; a summary no run can be gives
// no lanes and says why.
func TestArchiveSummaryCarriesTheRunsElapsedTimeAndResult(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ extra, wire, problem string }{
		"measured":   {"Run elapsed: 70.0s\nRun result: FAIL\n", `"elapsed":70,"result":"fail"`, ""},
		"impossible": {"Run elapsed: 60.0s\n", "", "shorter than its longest lane"},
	} {
		r := newArchiveRig(t, "")
		write(t, filepath.Join(r.d.Home, "wt", GateResults, "summary.md"), gateSummary+c.extra, 0o644)
		got, err := Archive(r.d, ArchiveRequest{RunID: "r-7-a", Summary: true})
		if err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(got.Summary)
		if err != nil {
			t.Fatal(err)
		}
		s := got.Summary
		switch {
		case c.problem == "" && (len(s.Problems) > 0 || s.Gates.Elapsed == nil || *s.Gates.Elapsed != 70 || s.Gates.Result != gate.Fail || !strings.Contains(string(data), c.wire)):
			t.Errorf("%s: %s", name, data)
		case c.problem != "" && (len(s.Problems) != 1 || !strings.Contains(s.Problems[0], c.problem) || len(s.Gates.Lanes) != 0):
			t.Errorf("%s: %s", name, data)
		}
	}
}
