package controlrun

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/reconcile"
	"github.com/dinoderek/engine/internal/recovery"
	"github.com/dinoderek/engine/internal/remote"
)

// keptHost is a delivery's host that diagnoses with answer and finds
// nothing unique in a run's work.
type keptHost struct {
	*gitHost
	diag *diagHost
}

func (h *keptHost) Diagnose(r hostops.DiagnoseRequest) (hostops.Diagnosis, error) {
	return h.diag.Diagnose(r)
}

func (h *keptHost) CheckWork(string, string) (hostops.Work, error) { return hostops.Work{}, nil }

// After a plan's delivery, an integrated task's kept release that keeps
// failing is told once, retried by legacy until it has failed for
// ReleaseFailWait, then taken over by recovery: no more notices, and its
// retry, once the host recovers, records the release and verifies.
func TestAKeptReleaseThatKeepsFailingIsRetriedByRecovery(t *testing.T) {
	t.Parallel()
	d, _ := requestedFinal(t)
	now := d.c.Service.Now()
	d.c.Service.Now = func() time.Time { return now }
	h := &keptHost{gitHost: d.g, diag: &diagHost{host: d.h, answer: decide(recovery.RetryCleanup, 5)}}
	d.c.Client = func(hosts.Host) remote.Client { return h }
	d.c.Recovery = []RecoveryClass{CleanupRecovery()}
	d.c.Config.Recovery = recovery.Effective(recovery.Settings{Mode: recovery.Auto})
	d.h.releaseErr = errors.New("tmux: server exited")
	step := func(n int) {
		for range n {
			now = now.Add(time.Minute)
			pass(t, d.c)
			d.c.state().wg.Wait()
		}
	}
	step(int(reconcile.ReleaseFailWait/time.Minute) + 2)
	var kept []control.Incident
	_ = read(d.c.Service.Store, func(tx *control.Tx) error { kept = tx.OpenIncidents(); return nil })
	if len(kept) == 0 || kept[0].Cause != reconcile.CauseKeptRelease {
		t.Fatalf("incidents %+v", kept)
	}
	d.h.releaseErr = nil
	step(12)
	if dl := d.item(d.plan.ID).Delivered; !dl.TaskReleased(d.one.ID) || !dl.TaskReleased(d.two.ID) || !dl.TaskReleased(d.three.ID) {
		t.Fatalf("released %+v", dl)
	}
	var all []control.Incident
	_ = read(d.c.Service.Store, func(tx *control.Tx) error { all = append(tx.ClosedIncidents(50), tx.OpenIncidents()...); return nil })
	recovered := 0
	for _, inc := range all {
		if inc.Cause == reconcile.CauseKeptRelease && strings.HasPrefix(inc.Reason, "recovered: ") {
			recovered++
		}
	}
	if recovered == 0 {
		t.Fatalf("no kept release recovered: %+v", all)
	}
	if n := operatorNotices(t, d.c, d.one.ID); len(n) != 1 || !strings.Contains(n[0].Body, "tried again each pass") {
		t.Fatalf("one's notices %+v", n)
	}
}

// A kept run recovery preserves is recorded released without releasing
// it, and its incident escalates: its worktree and branch stay for the
// operator, and no later pass releases it.
func TestAPreservedKeptRunIsNeverReleased(t *testing.T) {
	t.Parallel()
	d, _ := requestedFinal(t)
	now := d.c.Service.Now()
	d.c.Service.Now = func() time.Time { return now }
	h := &keptHost{gitHost: d.g, diag: &diagHost{host: d.h, answer: decide(recovery.Preserve, 5)}}
	d.c.Client = func(hosts.Host) remote.Client { return h }
	d.c.Recovery = []RecoveryClass{CleanupRecovery()}
	d.c.Config.Recovery = recovery.Effective(recovery.Settings{Mode: recovery.Auto})
	d.h.releaseErr = errors.New("tmux: server exited")
	for range int(reconcile.ReleaseFailWait/time.Minute) + 8 {
		now = now.Add(time.Minute)
		pass(t, d.c)
		d.c.state().wg.Wait()
	}
	if !d.item(d.plan.ID).Delivered.TaskReleased(d.one.ID) {
		t.Fatalf("one not recorded released: %+v", d.item(d.plan.ID).Delivered)
	}
	d.h.releaseErr = nil
	before := len(d.h.released)
	pass(t, d.c)
	if name := sessionName("owner/demo", control.Number(d.one.ID)); slices.Contains(d.h.released[before:], name) {
		t.Fatalf("the preserved run %s was released: %v", name, d.h.released[before:])
	}
	kept, failed := 0, 0
	for _, u := range operatorNotices(t, d.c, d.one.ID) {
		if strings.Contains(u.Body, "recovery kept "+d.one.ID+"'s worktree and branch") {
			kept++
		}
		if strings.Contains(u.Body, "tried again each pass") {
			failed++
		}
	}
	if kept != 1 || failed != 1 {
		t.Fatalf("%d preserve escalations, %d failure notices: %+v", kept, failed, operatorNotices(t, d.c, d.one.ID))
	}
}

// With the cleanup class registered but legacy, a kept release that keeps
// failing is retried each pass and told once per error, as without it,
// and nothing is diagnosed.
func TestALegacyKeptReleaseIsRetriedAsToday(t *testing.T) {
	t.Parallel()
	d, _ := requestedFinal(t)
	now := d.c.Service.Now()
	d.c.Service.Now = func() time.Time { return now }
	diag := &diagHost{host: d.h, answer: decide(recovery.RetryCleanup, 5)}
	h := &keptHost{gitHost: d.g, diag: diag}
	d.c.Client = func(hosts.Host) remote.Client { return h }
	d.c.Recovery = []RecoveryClass{CleanupRecovery()}
	d.c.Config.Recovery = recovery.Effective(recovery.Settings{Mode: recovery.Legacy})
	d.h.releaseErr = errors.New("tmux: server exited")
	tries := func() int { return len(d.h.released) }
	for range int(reconcile.ReleaseFailWait/time.Minute) + 3 {
		now = now.Add(time.Minute)
		pass(t, d.c)
	}
	if n := operatorNotices(t, d.c, d.one.ID); len(n) != 1 || !strings.Contains(n[0].Body, "tried again each pass") || diag.calls() != 0 {
		t.Fatalf("notices %+v, %d diagnoses", n, diag.calls())
	}
	d.h.releaseErr = nil
	before := tries()
	pass(t, d.c)
	if tries() == before || !d.item(d.plan.ID).Delivered.TaskReleased(d.one.ID) {
		t.Fatalf("legacy did not retry: released %v", d.h.released)
	}
	var all []control.Incident
	_ = read(d.c.Service.Store, func(tx *control.Tx) error { all = append(tx.ClosedIncidents(50), tx.OpenIncidents()...); return nil })
	if len(all) != 0 {
		t.Fatalf("incidents in legacy: %+v", all)
	}
}

// A kept release of a task waiting on the operator's answer is left to
// legacy: retried each pass and told, never held for an incident recovery
// does not open.
func TestAKeptReleaseWaitingOnTheOperatorIsLeftToLegacy(t *testing.T) {
	t.Parallel()
	d, _ := requestedFinal(t)
	now := d.c.Service.Now()
	d.c.Service.Now = func() time.Time { return now }
	diag := &diagHost{host: d.h, answer: decide(recovery.Wait, 5)}
	h := &keptHost{gitHost: d.g, diag: diag}
	d.c.Client = func(hosts.Host) remote.Client { return h }
	d.c.Recovery = []RecoveryClass{CleanupRecovery()}
	d.c.Config.Recovery = recovery.Effective(recovery.Settings{Mode: recovery.Auto})
	mutate(t, d.c.Service.Store, func(tx *control.Tx) error {
		tx.AppendUpdate(control.Actor{Name: "a900"}, control.Request{ID: d.one.ID, Recipient: "operator", RequiresReply: true}, "ask", "Which way?", now)
		return nil
	})
	d.h.releaseErr = errors.New("tmux: server exited")
	for range int(reconcile.ReleaseFailWait/time.Minute) + 3 {
		now = now.Add(time.Minute)
		pass(t, d.c)
		d.c.state().wg.Wait()
	}
	d.h.releaseErr = nil
	pass(t, d.c)
	if !d.item(d.plan.ID).Delivered.TaskReleased(d.one.ID) {
		t.Fatalf("legacy did not release a held task's kept run: %+v", d.item(d.plan.ID).Delivered)
	}
}

// The cleanup class takes no probe, so one reaching it runs nothing.
func TestTheCleanupClassRunsNoProbe(t *testing.T) {
	t.Parallel()
	r := CleanupRecovery().Probe(nil, reconcile.View{}, reconcile.Decision{Probe: recovery.HostStatus})
	if r.OK || !strings.Contains(r.Untrusted, "takes no probe") {
		t.Fatalf("probe %+v", r)
	}
}
