package controlrun

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/dinoderek/engine/internal/control"
)

// Passes that fail for ten minutes leave the plan stuck until one succeeds. A
// pass the server's stop cut short is not a failure.
func TestPassesThatKeepFailingLeaveThePlanStuck(t *testing.T) {
	t.Parallel()
	r := newOutageRig(t)
	failing := func() (n int) {
		t.Helper()
		if err := r.c.Service.Store.Read(t.Context(), func(tx *control.Tx) error {
			for _, a := range control.Alerts(control.StuckItems(tx, r.now)) {
				if a.ID == "cause/scheduler" {
					n = len(a.Entries)
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		return n
	}
	r.c.endPass(fmt.Errorf("pass: %w", context.Canceled))
	r.now = r.now.Add(control.SchedulerFailLimit)
	if n := failing(); n != 0 {
		t.Fatalf("a cancelled pass left %d plans stuck", n)
	}
	// The spell begins with the first real failure, not with the cancelled pass.
	r.c.endPass(errors.New("read items: database disk image is malformed"))
	for range 2 {
		if n := failing(); n != 0 {
			t.Fatalf("%d plans stuck before passes failed for ten minutes", n)
		}
		r.now = r.now.Add(control.SchedulerFailLimit / 2)
		r.c.endPass(errors.New("read items: database disk image is malformed"))
	}
	if n := failing(); n != 1 {
		t.Fatalf("%d plans stuck while every pass fails, want 1", n)
	}
	r.after(t, 0)
	if n := failing(); n != 0 {
		t.Errorf("a pass succeeded and %d plans are still stuck", n)
	}
	// The time with no pass, as when the server was down, is no failure.
	for range 2 {
		if err := r.c.startPass(); err != nil {
			t.Fatal(err)
		}
		r.c.endPass(errors.New("read items: database disk image is malformed"))
		if n := failing(); n != 0 {
			t.Errorf("%d plans stuck by passes that failed on each side of a gap", n)
		}
		r.now = r.now.Add(control.SchedulerFailLimit)
	}
}
