package controlrun

import (
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/dinoderek/engine/internal/recovery"
)

// The recovery-status op reads what the pass loop holds: unread and off
// before a read, the table's policy after a valid one, the last good one
// marked with the error after an invalid one, and off with the error when no
// read was ever valid.
func TestRecoveryStatusShowsThePolicyTheCoordinatorHolds(t *testing.T) {
	t.Parallel()
	c, _, _, _, _ := setup(t)
	ticking(c)
	base := c.Config
	if got := c.RecoveryStatus(); got.Read || got.Revision != recovery.Off().Revision || got.Error != "" {
		t.Fatalf("before a read: %+v", got)
	}
	withPolicy(t, c, base, "[recovery]\nmode = \"auto\"\nmax_concurrent = 0\n")
	pass(t, c)
	got := c.RecoveryStatus()
	if !got.Read || got.LastGood || got.Revision != recovery.Off().Revision || got.ErrorSince.IsZero() ||
		!strings.Contains(got.Error, "max_concurrent must be from 1 to 16") {
		t.Fatalf("an invalid first read: %+v", got)
	}

	withPolicy(t, c, base, "[recovery]\nmode = \"auto\"\nmax_diagnoses = 5\n\n[recovery.host]\nmode = \"advise\"\n\n[recovery.session]\nactions = [\"wait\", \"wake\"]\n")
	pass(t, c)
	good := c.RecoveryStatus()
	held := c.RecoveryPolicy()
	if !good.Read || good.Error != "" || good.LastGood || good.Revision != held.Revision || good.Mode != "auto" {
		t.Fatalf("a valid read: %+v", good)
	}
	if len(good.Limits) != len(recovery.Bounds) || good.Limits[2].Key != recovery.MaxDiagnoses || good.Limits[2].Value != 5 {
		t.Errorf("limits: %+v", good.Limits)
	}
	if len(good.Classes) != len(recovery.Classes) {
		t.Fatalf("classes: %+v", good.Classes)
	}
	for _, row := range good.Classes {
		switch row.Class {
		case "host":
			if row.Mode != "advise" {
				t.Errorf("host: %+v", row)
			}
		case "session":
			if row.Mode != "auto" || !slices.Equal(row.Actions, []string{"wait", "wake", "escalate"}) {
				t.Errorf("session: %+v", row)
			}
		}
	}

	withPolicy(t, c, base, "[recovery]\nmode = \"manual\"\n")
	pass(t, c)
	last := c.RecoveryStatus()
	if !last.LastGood || last.Error == "" || last.Revision != good.Revision || last.ErrorSince.IsZero() {
		t.Fatalf("an invalid read after a good one: %+v", last)
	}
}

// The op reads the published policy beside the pass loop.
func TestRecoveryStatusIsSafeBesideThePassLoop(t *testing.T) {
	t.Parallel()
	c, _, _, _, _ := setup(t)
	withPolicy(t, c, c.Config, "[recovery]\nmode = \"advise\"\n")
	var wg sync.WaitGroup
	wg.Go(func() {
		for range 20 {
			_ = c.RecoveryStatus()
		}
	})
	pass(t, c)
	wg.Wait()
	if c.RecoveryStatus().Mode != "advise" {
		t.Errorf("published: %+v", c.RecoveryStatus())
	}
}
