package controlrun

import (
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

// mergeDiag is a host whose merge op is the merger's and whose diagnose op
// is the diagnosing host's.
type mergeDiag struct {
	*merger
	d *diagHost
}

func (h mergeDiag) Diagnose(r hostops.DiagnoseRequest) (hostops.Diagnosis, error) {
	return h.d.Diagnose(r)
}

// mergeRig is a coordinator whose task has requested its merge, with the
// merge class registered, the recovery policy in mode, a fake clock, and a
// host that merges as reply says and diagnoses.
type mergeRig struct {
	c      *Coordinator
	m      *merger
	d      *diagHost
	task   control.Item
	worker control.Actor
	now    time.Time
	woken  []string
}

func newMergeRig(t *testing.T, mode recovery.Mode, reply func(hostops.MergeRequest) (hostops.Merged, error)) *mergeRig {
	t.Helper()
	c, m, task, worker := requested(t, reply)
	r := &mergeRig{c: c, m: m, task: task, worker: worker, now: c.Service.Now()}
	r.d = &diagHost{host: m.host, answer: decide(recovery.Wait, 5)}
	c.Service.Now = func() time.Time { return r.now }
	c.Client = func(hosts.Host) remote.Client { return mergeDiag{merger: m, d: r.d} }
	c.Wake = func(_ reconcile.Session, text string) error { r.woken = append(r.woken, text); return nil }
	c.Recovery = []RecoveryClass{MergeRecovery()}
	c.Config.Recovery = recovery.Effective(recovery.Settings{Mode: mode})
	return r
}

// pass runs a pass and waits for the diagnoses it dispatched to reply.
func (r *mergeRig) pass(t *testing.T) {
	t.Helper()
	pass(t, r.c)
	r.c.state().wg.Wait()
}

func (r *mergeRig) advance(d time.Duration) { r.now = r.now.Add(d) }

// replies has the merge op answer code with reason.
func (r *mergeRig) replies(code, reason string) { r.m.reply = reply(code, reason) }

// entry is the task's merge queue entry.
func (r *mergeRig) entry(t *testing.T) (control.QueueEntry, bool) {
	t.Helper()
	return entry(t, r.c, r.task.ID)
}

// incidents are every merge incident, oldest first.
func (r *mergeRig) incidents(t *testing.T) []control.Incident {
	t.Helper()
	var out []control.Incident
	err := read(r.c.Service.Store, func(tx *control.Tx) error {
		out = append(tx.ClosedIncidents(50), tx.OpenIncidents()...)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	slices.SortFunc(out, func(a, b control.Incident) int { return control.Number(a.ID) - control.Number(b.ID) })
	return out
}

// only is the one merge incident there is.
func (r *mergeRig) only(t *testing.T) control.Incident {
	t.Helper()
	all := r.incidents(t)
	if len(all) != 1 {
		t.Fatalf("incidents: %+v", all)
	}
	return all[0]
}

// said are the bodies of the coordinator's updates of kind on the task's
// thread, not the operator's, that hold text.
func (r *mergeRig) said(t *testing.T, kind, text string) []string {
	t.Helper()
	st, err := snapshotOf(r.c.Service.Store)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, u := range st.Updates {
		if u.Item == r.task.ID && u.Kind == kind && u.Author == "coordinator" && u.Recipient != "operator" && strings.Contains(u.Body, text) {
			out = append(out, u.Body)
		}
	}
	return out
}

// state is the task's state.
func (r *mergeRig) state(t *testing.T) string {
	t.Helper()
	st, _ := snapshotOf(r.c.Service.Store)
	return st.Items[r.task.ID].State
}

// overdue drives the task's merge request past the bound of cause, the
// pass that crosses it included: the merge op answers so that the queue
// would refuse it in legacy.
func (r *mergeRig) overdue(t *testing.T, cause string) {
	t.Helper()
	switch cause {
	case reconcile.CauseChecks:
		r.replies(hostops.CodePendingChecks, "check test is still running")
		r.pass(t)
		r.advance(reconcile.ChecksWait)
	case reconcile.CauseMergeable:
		r.replies(hostops.CodePendingMergeable, "unknown")
		r.pass(t)
		r.advance(reconcile.MergeableWait)
	case reconcile.CauseHost:
		r.m.reply = func(hostops.MergeRequest) (hostops.Merged, error) {
			return hostops.Merged{}, &remote.UnreachableError{Host: "devbox", Address: "devbox", Detail: "timeout"}
		}
		r.pass(t)
		r.advance(reconcile.HostWait)
	case reconcile.CauseGh:
		r.m.reply = func(hostops.MergeRequest) (hostops.Merged, error) { return hostops.Merged{}, errGh }
		for range reconcile.GhFailures - 1 {
			r.pass(t)
			r.advance(reconcile.CheckEvery)
		}
	case reconcile.CauseRefresh:
		r.replies(hostops.CodeBehind, "main moved")
		r.pass(t)
		r.advance(reconcile.TurnWait)
	}
	r.pass(t)
}

// errGh is a gh failure on the task's host.
var errGh = ghError("gh: authentication required")

type ghError string

func (e ghError) Error() string { return string(e) }

// newHead is a reviewed head other than the first request's.
var newHead = strings.Repeat("b", 40)

// rerequest has the executor move the task back to in-review, if it is
// not, and request the merge at head.
func (r *mergeRig) rerequest(t *testing.T, head string) {
	t.Helper()
	st, _ := snapshotOf(r.c.Service.Store)
	if item := st.Items[r.task.ID]; item.State != "in-review" {
		if _, err := r.c.Service.Execute(r.worker, control.Request{Op: "state", ID: r.task.ID, Version: item.Version, State: "in-review",
			Item: control.Item{PR: reviewedPR}, Key: control.Secret()}); err != nil {
			t.Fatal(err)
		}
	}
	request(t, r.c, r.worker, r.task.ID, head)
}
