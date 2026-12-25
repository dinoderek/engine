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

// replaceClass is a test-only session class that, while firing, sees its
// target stuck, one incident across its executions, and applies recovery's
// restart, move or hold through Coordinator.Replace, verifying it with
// View.Replaced, as a class card does.
type replaceClass struct {
	firing bool
	target string
}

func (p *replaceClass) Class() recovery.Class { return recovery.Session }

func (p *replaceClass) Observe(v reconcile.View) []reconcile.Observation {
	if !p.firing {
		return nil
	}
	for _, t := range append([]reconcile.Item{v.Root}, v.Tasks...) {
		if t.ID == p.target {
			return []reconcile.Observation{{IncidentKey: control.IncidentKey{Cause: "stuck", Target: t.ID, Generation: "g1"},
				Attempt: t.Current.ID, Run: t.Current.RunID, Evidence: control.RecoveryEvidence{Summary: "it stopped working"}}}
		}
	}
	return nil
}

func (p *replaceClass) Replaces(reconcile.Observation, reconcile.Action) bool { return false }

func (p *replaceClass) Verified(v reconcile.View, inc control.Incident, a control.RecoveryAction) (bool, string) {
	return v.Replaced(inc.Target, a)
}

func (p *replaceClass) Recheck(reconcile.View, reconcile.Decision) string { return "" }

func (p *replaceClass) Apply(c *Coordinator, d reconcile.Decision, key string, _ reconcile.View, _ *hosts.Config) error {
	return c.Replace(d, key)
}

func (p *replaceClass) Probe(*Coordinator, reconcile.View, reconcile.Decision) recovery.ProbeResult {
	return recovery.ProbeResult{}
}

// replaceRig is a recovery rig, in auto mode, whose diagnoses choose
// action on its running task, on devbox, which the latest pass read, and
// whose releases find the branch at head1. mac, a second host that
// diagnoses alike, is added when two is set.
func replaceRig(t *testing.T, action recovery.Action, two bool) (*recoveryRig, *host) {
	t.Helper()
	r := newRecoveryRig(t, recovery.Auto)
	r.c.Recovery = []RecoveryClass{&replaceClass{firing: true, target: r.task.ID}}
	r.h.answer, r.h.head = decide(action, 5), "head1"
	r.c.Service.Hosts = readHosts(r.c, "devbox")
	if !two {
		return r, nil
	}
	mac := &diagHost{host: &host{status: hostops.Status{FreeSlots: 1, FreeHeavySlots: 1}, launches: map[string]hostops.ControlRequest{}}, answer: r.h.answer}
	r.c.Config.Hosts["mac"] = hosts.Host{Name: "mac", Harnesses: []string{"claude"}, MaxSessions: 2}
	r.c.Client = func(h hosts.Host) remote.Client {
		if h.Name == "mac" {
			return mac
		}
		return r.h
	}
	r.c.Service.Hosts = readHosts(r.c, "devbox", "mac")
	return r, mac.host
}

// current is the task's current attempt.
func (r *recoveryRig) current(t *testing.T) control.Attempt {
	t.Helper()
	st, err := snapshotOf(r.c.Service.Store)
	if err != nil {
		t.Fatal(err)
	}
	return st.Attempts[st.Items[r.task.ID].Attempt]
}

// stateOf is the task's state.
func (r *recoveryRig) stateOf(t *testing.T) string {
	t.Helper()
	st, _ := snapshotOf(r.c.Service.Store)
	return st.Items[r.task.ID].State
}

// until runs passes, at most n, until done reports true.
func (r *recoveryRig) until(t *testing.T, n int, what string, done func() bool) {
	t.Helper()
	for range n {
		if done() {
			return
		}
		r.pass(t)
	}
	if !done() {
		t.Fatalf("after %d passes: %s", n, what)
	}
}

// Recovery restarts a session in place: the attempt ends moved, revoking
// its credential, the task keeps its state, the old window is released
// keeping its worktree, and the task is dispatched again on the same host
// and branch as a resume that must contain the old head; the action is then
// verified, and the incident closes.
func TestRecoveryRestartsASessionInPlace(t *testing.T) {
	t.Parallel()
	r, _ := replaceRig(t, recovery.Restart, false)
	first := r.current(t)
	r.until(t, 4, "the old attempt ended moved", func() bool { return r.current(t).ID != first.ID || r.current(t).State == "ended" })
	r.c.Recovery[0].(*replaceClass).firing = false
	if got := r.current(t); got.ID != first.ID || got.Reason != control.EndMoved || got.Recovery == "" || got.MoveHost != "devbox" {
		t.Fatalf("restarted attempt %+v", got)
	}
	if _, err := r.c.Service.Execute(control.Actor{Name: first.ID, Role: "worker", Attempt: first.ID},
		control.Request{Op: "say", ID: r.task.ID, Key: "late", Body: "still here"}); err == nil {
		t.Error("the old session's credential still writes")
	}
	r.until(t, 4, "dispatched again", func() bool { return r.current(t).ID != first.ID })
	next := r.current(t)
	req := r.h.launches[next.RunID]
	if next.Host != "devbox" || r.stateOf(t) != "running" || req.Branch != first.Branch || req.Contains != "head1" || !req.Spawn.Resume {
		t.Fatalf("the replacement %+v launched with %+v", next, req)
	}
	if !strings.Contains(req.Spawn.Kickoff, "Engine's recovery restarted this session on host devbox") {
		t.Errorf("kickoff: %s", req.Spawn.Kickoff)
	}
	if i := slices.Index(r.h.outcomes, hostops.RunMoved); i != 0 {
		t.Errorf("releases %v with %v: the moved one, keeping the worktree, first", r.h.released, r.h.outcomes)
	}
	r.until(t, 3, "the restart verified", func() bool { return r.only(t).State == control.IncidentClosed })
	if inc := r.only(t); inc.Actions[0].Status != control.ActionVerified || !strings.Contains(inc.Reason, "runs again as "+next.ID+" on host devbox") {
		t.Fatalf("incident %+v", inc)
	}
}

// Recovery moves a task off its host: the release pushes the branch while
// the old window is still open and closes it, and only then is the task
// dispatched elsewhere, from a head that contains the pushed one.
func TestRecoveryMovesATaskAfterPushingItsBranch(t *testing.T) {
	t.Parallel()
	r, mac := replaceRig(t, recovery.Move, true)
	first := r.current(t)
	r.until(t, 4, "the move applied", func() bool { return r.current(t).State == "ended" })
	r.c.Recovery[0].(*replaceClass).firing = false
	r.until(t, 4, "dispatched on mac", func() bool { return len(mac.launches) == 1 })
	if !slices.Equal(r.h.outcomes, []hostops.Outcome{hostops.RunMoved}) {
		t.Fatalf("devbox released %v with %v", r.h.released, r.h.outcomes)
	}
	next := r.current(t)
	req := mac.launches[next.RunID]
	if next.Host != "mac" || req.Contains != "head1" || req.Branch != first.Branch || !req.Spawn.Resume ||
		!strings.Contains(req.Spawn.Kickoff, "Engine's recovery moved this task here from host devbox") {
		t.Fatalf("the replacement %+v launched with %+v", next, req)
	}
	r.until(t, 3, "the move verified", func() bool { return r.only(t).State == control.IncidentClosed })
	if len(operatorNotices(t, r.c, r.task.ID)) != 0 {
		t.Errorf("a clean move told the operator: %+v", operatorNotices(t, r.c, r.task.ID))
	}
}

// A move whose old host stops answering before its session is released
// never starts the task elsewhere: placement holds it while the host is
// observed again, the operator is told once, and recovery escalates once
// its diagnoses are spent.
func TestRecoveryNeverMovesBlindOffAnUnreadHost(t *testing.T) {
	t.Parallel()
	r, mac := replaceRig(t, recovery.Move, true)
	r.until(t, 4, "the move applied", func() bool { return r.current(t).State == "ended" })
	r.h.outage = true
	r.c.Service.Hosts = readHosts(r.c, "mac")
	for range 8 {
		r.advance(6 * time.Minute)
		r.pass(t)
	}
	if len(mac.launches) != 0 || len(r.h.released) != 0 {
		t.Fatalf("moved blind: mac launched %d, devbox released %v", len(mac.launches), r.h.released)
	}
	if got := r.operatorNotes(t, "which could not be read, to release its old session"); len(got) != 1 {
		t.Errorf("wait notices %q", got)
	}
	if got := r.operatorNotes(t, "Recovery hands its session incident"); len(got) != 1 {
		t.Fatalf("escalations %q; incident %+v", got, r.only(t))
	}
	if inc := r.only(t); len(inc.Rounds) != 3 || inc.Actions[0].Status != control.ActionFailed {
		t.Errorf("incident %+v", inc)
	}
	// The host answers: its old session is released, pushing first, and the
	// task resumes on mac.
	r.h.outage = false
	r.c.Recovery[0].(*replaceClass).firing = false
	r.c.Service.Hosts = readHosts(r.c, "devbox", "mac")
	r.until(t, 4, "dispatched on mac once devbox answered", func() bool { return len(mac.launches) == 1 })
}

// A move whose release leaves work origin lacks does not start the task
// elsewhere without it: placement holds it, and the operator is told how to
// send it back or on.
func TestRecoveryHoldsAMoveThatLeftWorkBehind(t *testing.T) {
	t.Parallel()
	r, mac := replaceRig(t, recovery.Move, true)
	r.h.unpushed = "2 commits on engine/p2-t3, as the push failed: rejected"
	r.until(t, 4, "the move applied", func() bool { return r.current(t).State == "ended" })
	r.c.Recovery[0].(*replaceClass).firing = false
	for range 4 {
		r.pass(t)
	}
	if len(mac.launches) != 0 || !r.current(t).MoveReleased {
		t.Fatalf("mac launched %d, attempt %+v", len(mac.launches), r.current(t))
	}
	notes := operatorNotices(t, r.c, r.task.ID)
	if len(notes) != 1 || !strings.Contains(notes[0].Body, "does not resume elsewhere without that work") || !strings.Contains(notes[0].Body, "engine task move "+r.task.ID+" --host devbox") {
		t.Fatalf("notices %+v", notes)
	}
	wantStuck(t, r.c, "while the work is left there", r.task.ID+"/blocked")
	// The operator's move back onto devbox resumes it there, with that work.
	execute(t, r.c.Service, control.Request{Op: "task-move", ID: r.task.ID, Move: &control.MoveRequest{Host: "devbox"}})
	r.until(t, 3, "dispatched on devbox", func() bool { return r.current(t).Host == "devbox" && r.current(t).State == "running" })
}

// An old window seen live after its release holds the replacement until a
// read shows it gone.
func TestALiveOldWindowBlocksTheRestart(t *testing.T) {
	t.Parallel()
	r, _ := replaceRig(t, recovery.Restart, false)
	first := r.current(t)
	r.until(t, 4, "released", func() bool { return r.current(t).MoveReleased })
	r.c.Recovery[0].(*replaceClass).firing = false
	r.h.status.Windows = append(r.h.status.Windows, hostops.Window{Name: "demo-" + r.task.ID[1:], ID: "@1", Alive: true})
	calls := r.h.host.calls
	for range 3 {
		r.pass(t)
	}
	if r.h.host.calls != calls || r.current(t).ID != first.ID {
		t.Fatalf("a replacement launched beside the live old window: %d calls, %+v", r.h.host.calls-calls, r.current(t))
	}
	r.h.status.Windows = nil
	r.until(t, 3, "dispatched once the window is gone", func() bool { return r.current(t).ID != first.ID })
}

// A task waiting on the operator is never restarted or moved: the
// transition refuses, and the session keeps running.
func TestReplaceRefusesATaskWaitingOnTheOperator(t *testing.T) {
	t.Parallel()
	r, _ := replaceRig(t, recovery.Restart, false)
	r.c.Recovery[0].(*replaceClass).firing = false
	at := r.current(t)
	if _, err := r.c.Service.Execute(control.Actor{Name: at.ID, Role: "worker", Attempt: at.ID},
		control.Request{Op: "ask", ID: r.task.ID, Key: "q", Body: "which?", Class: "product"}); err != nil {
		t.Fatal(err)
	}
	d := reconcile.Decision{Action: recovery.Restart, Item: r.task.ID, Attempt: at.ID, Run: at.RunID}
	for _, a := range []recovery.Action{recovery.Restart, recovery.Move} {
		d.Action = a
		if err := r.c.Replace(d, "k-"+string(a)); err == nil {
			t.Errorf("%s of a task with a question", a)
		}
	}
	if err := r.c.Replace(reconcile.Decision{Action: recovery.Wake, Item: r.task.ID}, "w"); err == nil {
		t.Error("Replace took a wake")
	}
	if got := r.current(t); got.State != "running" {
		t.Fatalf("attempt %+v", got)
	}
}

// A planner recovery restarts, having written a card, is released and
// started again as a resume told to reuse its cards: the coordinator
// creates none, and the plan is not marked planned meanwhile.
func TestARestartedPlannerResumesItsCards(t *testing.T) {
	t.Parallel()
	c, h, repo, plan, task := setup(t)
	mutate(t, c.Service.Store, func(tx *control.Tx) error { tx.DeleteItem(task.ID); return nil })
	c.Service.Hosts = readHosts(c, "devbox")
	pass(t, c)
	execute(t, c.Service, control.Request{Op: "create", Item: control.Item{Kind: "task", Title: "Card", Repo: repo.ID, Plan: plan.ID, Body: "## Outcome\nWorks\n## Tests\nProve it"}})
	st, _ := snapshotOf(c.Service.Store)
	at := st.Attempts[st.Items[plan.ID].Attempt]
	if err := c.Replace(reconcile.Decision{Action: recovery.Restart, Item: plan.ID, Attempt: at.ID, Run: at.RunID, Reason: "hung"}, "r"); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		pass(t, c)
	}
	st, _ = snapshotOf(c.Service.Store)
	next := st.Attempts[st.Items[plan.ID].Attempt]
	if next.ID == at.ID || next.Host != "devbox" || st.Items[plan.ID].State != "approved" || !slices.Contains(h.outcomes, hostops.RunStopped) {
		t.Fatalf("plan %+v, planner %+v, releases %v", st.Items[plan.ID], next, h.outcomes)
	}
	kickoff := h.launches[next.RunID].Spawn.Kickoff
	if !strings.Contains(kickoff, "reuse those engine task list "+plan.ID+" shows") || !strings.Contains(kickoff, "recovery restarted this session") || h.launches[next.RunID].Contains != "" {
		t.Errorf("kickoff %s", kickoff)
	}
	cards := 0
	for _, it := range st.Items {
		if it.Kind == "task" && it.Plan == plan.ID {
			cards++
		}
	}
	if cards != 1 {
		t.Errorf("%d cards", cards)
	}
}
