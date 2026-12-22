package control

import (
	"slices"
	"strings"
	"testing"
)

// The runs to evict for a new one of r1, of one byte each unless said. Kept
// runs are listed oldest first.
func TestExcessCountsEveryFileInItsScope(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		kept       string
		stuck      int64
		stuckFiles int
		lim        observationLimits
		want       string
		fits       bool
	}{
		"room for one more":                    {"r2 r1", 0, 0, observationLimits{bytes: 3, repo: 2, files: 3}, "", true},
		"its own share, at the file cap":       {"r2 r1 r1", 0, 0, observationLimits{bytes: 9, repo: 2, files: 3}, "1", true},
		"its own share, at the byte cap":       {"r2 r1 r1", 0, 0, observationLimits{bytes: 3, repo: 2, files: 9}, "1", true},
		"the total, whoever's":                 {"r2 r1 r3", 0, 0, observationLimits{bytes: 3, repo: 2, files: 9}, "0", true},
		"the files, whoever's":                 {"r2 r1 r3", 0, 0, observationLimits{bytes: 9, repo: 2, files: 2}, "0 1", true},
		"stuck bytes count":                    {"r2 r3", 1, 1, observationLimits{bytes: 3, repo: 2, files: 9}, "0", true},
		"stuck files count":                    {"r2 r3", 0, 1, observationLimits{bytes: 9, repo: 2, files: 3}, "0", true},
		"stuck bytes leave no room":            {"", 3, 1, observationLimits{bytes: 3, repo: 2, files: 9}, "", false},
		"stuck files leave no room":            {"", 0, 3, observationLimits{bytes: 9, repo: 2, files: 3}, "", false},
		"a share smaller than the run":         {"", 0, 0, observationLimits{bytes: 9, repo: 0, files: 3}, "", false},
		"another repository over its own":      {"r2 r2 r2", 0, 0, observationLimits{bytes: 9, repo: 2, files: 9}, "0", true},
		"its share and then the total as well": {"r2 r1 r1", 0, 0, observationLimits{bytes: 2, repo: 2, files: 9}, "1 0", true},
	} {
		h := holding{stuck: c.stuck, stuckFiles: c.stuckFiles}
		for i, repo := range strings.Fields(c.kept) {
			h.runs = append(h.runs, cachedRun{name: string(rune('0' + i)), repo: repo, bytes: 1})
		}
		more := cachedRun{name: "new", repo: "r1", bytes: 1}
		if got := h.fits(more, c.lim); got != c.fits {
			t.Errorf("%s: fits %v", name, got)
		}
		if !c.fits {
			continue
		}
		var got []string
		for _, r := range h.excess(&more, c.lim) {
			got = append(got, r.name)
		}
		if !slices.Equal(got, strings.Fields(c.want)) {
			t.Errorf("%s: evicts %v, want %q", name, got, c.want)
		}
	}
}
