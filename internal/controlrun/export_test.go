package controlrun

import (
	"testing"

	"github.com/dinoderek/engine/internal/recovery"
)

// RunScenario runs the suite's scenario of class and kind in mode, then
// returns its coordinator, its store still open, for a test outside the
// package to read.
func RunScenario(t *testing.T, class recovery.Class, kind string, mode recovery.Mode) *Coordinator {
	t.Helper()
	for _, s := range scenarios {
		if s.class == class && string(s.kind) == kind {
			ranOn = nil
			s.run(t, mode)
			if ranOn == nil {
				t.Fatalf("the %s/%s scenario registered no coordinator", class, kind)
			}
			return ranOn
		}
	}
	t.Fatalf("no %s/%s scenario", class, kind)
	return nil
}
