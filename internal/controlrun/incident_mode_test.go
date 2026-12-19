package controlrun

import (
	"testing"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/recovery"
)

// The control store records an action in the policy's advise mode as a
// proposal, never an intent: its constant must name that mode.
func TestTheStoresAdviseModeIsThePolicysAdviseMode(t *testing.T) {
	t.Parallel()
	if control.ModeAdvise != string(recovery.Advise) {
		t.Fatalf("control.ModeAdvise %q, recovery.Advise %q", control.ModeAdvise, recovery.Advise)
	}
}
