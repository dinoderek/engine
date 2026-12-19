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
	"github.com/dinoderek/engine/internal/session"
)

// The legacy handling's texts that recovery holds back or keeps.
const (
	unreachableLead = "devbox has been unreachable since"
	lossNotice      = "devbox's tmux restarted"
)

// A host back within the pause's wait needs no evacuation: the pause is
// verified by the host's return and lifted as the incident closes, and the
// question about the host is never asked.
func TestAHostBackWithinTheWaitIsNotEvacuatedAndItsPauseIsLifted(t *testing.T) {
	t.Parallel()
	r := newHostRig(t, recovery.Auto, 1)
	first := r.current(t, 0)
	r.answer(recovery.Pause, 30)
	r.devbox.outage = true
	r.passTo(t, control.UnreachableAsk+2*time.Minute)
	rec, inc := r.record(t), r.fleet(t)
	if rec.PausedBy() != control.PausedByRecovery || rec.Recovery.Incident != inc.ID || inc.Cause != "unreachable" || inc.State != control.IncidentVerifying {
		t.Fatalf("after the pause: %+v, incident %+v", rec, inc)
	}
	if r.questions() != 0 || r.notes(t, "Recovery paused devbox") != 1 {
		t.Fatalf("%d questions, %d pause notes", r.questions(), r.notes(t, "Recovery paused devbox"))
	}
	r.devbox.outage = false
	r.passTo(t, control.UnreachableAsk+5*time.Minute)
	inc = r.fleet(t)
	if rec := r.record(t); rec.Paused || rec.Recovery != nil || inc.State != control.IncidentClosed || !strings.HasPrefix(inc.Reason, "recovered") {
		t.Fatalf("after the host came back: %+v, incident %+v", rec, inc)
	}
	if at := r.current(t, 0); at.ID != first.ID || at.State != "running" || r.diagnoses() != 1 || r.questions() != 0 || r.notes(t, "Recovery lifted its pause of devbox") != 1 {
		t.Fatalf("the task moved, or %d diagnoses, %d questions: %+v", r.diagnoses(), r.questions(), at)
	}
}

// A host back but unhealthy keeps its pause; evacuated, its tasks' work
// is pushed by the release and they resume elsewhere, then the pause is
// lifted once the host is healthy.
func TestAHostBackUnhealthyIsEvacuatedAfterThePause(t *testing.T) {
	t.Parallel()
	r := newHostRig(t, recovery.Auto, 2)
	r.answer(recovery.Pause, 5)
	r.devbox.outage = true
	r.passTo(t, control.UnreachableAsk+2*time.Minute)
	r.devbox.outage = false
	r.devbox.status.TmuxCwdGone = &hostops.TmuxCwdGone{Reason: "its working directory is gone"}
	r.answer(recovery.Evacuate, 10)
	r.c.Board = &HostBoard{}
	r.passTo(t, control.UnreachableAsk+12*time.Minute)
	if row := r.c.Board.Status().Hosts[0]; row.Name != "devbox" || row.PausedBy != control.PausedByRecovery {
		t.Fatalf("host status %+v", row)
	}
	for i := range r.tasks {
		at := r.current(t, i)
		if at.Host != "mac" || at.State != "running" {
			t.Fatalf("%s was not evacuated: %+v", r.tasks[i].ID, at)
		}
	}
	if len(r.devbox.released) != 2 || slices.ContainsFunc(r.devbox.outcomes, func(o hostops.Outcome) bool { return o != hostops.RunMoved }) {
		t.Fatalf("released %v with %v", r.devbox.released, r.devbox.outcomes)
	}
	if rec := r.record(t); rec.PausedBy() != control.PausedByRecovery || r.fleet(t).State == control.IncidentClosed {
		t.Fatalf("the pause or incident ended while devbox is unready: %+v", rec)
	}
	r.devbox.status.TmuxCwdGone = nil
	r.passTo(t, control.UnreachableAsk+14*time.Minute)
	if rec := r.record(t); rec.Paused || r.fleet(t).State != control.IncidentClosed || r.questions() != 0 {
		t.Fatalf("after devbox was healthy: %+v, %+v", rec, r.fleet(t))
	}
}

func TestEvacuationLeavesTheRejectedKeyInPlace(t *testing.T) {
	t.Parallel()
	r := newHostRig(t, recovery.Auto, 2)
	r.c.Recovery = append(r.c.Recovery, LimitRecovery())
	r.c.Board = &HostBoard{}
	r.c.Service.Hosts = r.c.Board.Status
	r.c.Config.APIKeys = map[string]hosts.APIKey{
		"project": {Hosts: []string{"devbox", "mac"}, Harnesses: []string{"claude"}},
	}
	r.c.Service.CheckAPIKeyHost = r.c.Config.CheckAPIKeyHost
	r.mac.status.APIKeys = []hostops.KeyStatus{{Name: "project", Harness: "claude", Ready: true}}
	first := r.current(t, 0)
	setEvacuationKeyRejection(t, r, first)

	r.answer(recovery.Pause, 5)
	r.devbox.outage = true
	r.passTo(t, control.UnreachableAsk+2*time.Minute)
	r.devbox.outage = false
	r.devbox.status.TmuxCwdGone = &hostops.TmuxCwdGone{Reason: "its working directory is gone"}
	r.answer(recovery.Evacuate, 10)
	r.passTo(t, control.UnreachableAsk+12*time.Minute)

	if at := r.current(t, 0); at.ID != first.ID || at.State != "running" || !at.APIKeyRejected {
		t.Fatalf("evacuation replaced the rejected execution: %+v", at)
	}
	if at := r.current(t, 1); at.Host != "mac" || at.State != "running" || len(r.mac.launches) != 1 {
		t.Fatalf("evacuation did not move the eligible execution: %+v, %d launches", at, len(r.mac.launches))
	}
}

func setEvacuationKeyRejection(t *testing.T, r *hostRig, at control.Attempt) {
	t.Helper()
	mutate(t, r.c.Service.Store, func(tx *control.Tx) error {
		item, _ := tx.Item(at.Item)
		item.APIKeyName, item.Harness = "project", at.Harness
		at.APIKeyName, at.APIKeyRejected = "project", true
		tx.PutItem(item)
		tx.PutAttempt(at)
		return nil
	})
	for i := range r.devbox.status.Runs {
		run := &r.devbox.status.Runs[i]
		if run.Record.RunID == at.RunID {
			run.Record.APIKeyName, run.KeyAuth = "project", session.KeyAuthRejected
		}
	}
}

// Recovery never moves work off a host it cannot read: each evacuation is
// refused, the tasks are held where they are, and once the budget is spent
// the incident escalates, the question is asked, and recovery's pause holds
// until the host is back.
func TestWorkOnAnUnreadHostIsHeldAndEscalated(t *testing.T) {
	t.Parallel()
	r := newHostRig(t, recovery.Auto, 1)
	first := r.current(t, 0)
	r.answer(recovery.Pause, 5)
	r.devbox.outage = true
	r.passTo(t, control.UnreachableAsk+2*time.Minute)
	r.answer(recovery.Evacuate, 5)
	r.passTo(t, control.UnreachableAsk+40*time.Minute)
	inc := r.fleet(t)
	if inc.Escalated.IsZero() || r.notes(t, "back to you") != 1 || r.questions() != 1 || r.notes(t, unreachableLead) != 1 {
		t.Fatalf("not escalated, or %d questions: %+v", r.questions(), outcomes(inc))
	}
	if !slices.ContainsFunc(outcomes(inc), func(o string) bool { return strings.Contains(o, "never moves work off it blind") }) {
		t.Fatalf("outcomes %v", outcomes(inc))
	}
	if at := r.current(t, 0); at.ID != first.ID || at.State == "ended" || len(r.devbox.released) != 0 || r.record(t).PausedBy() != control.PausedByRecovery {
		t.Fatalf("moved or released blind: %+v, released %v", at, r.devbox.released)
	}
	r.devbox.outage = false
	r.passTo(t, control.UnreachableAsk+42*time.Minute)
	if rec := r.record(t); rec.Paused || r.fleet(t).State != control.IncidentClosed {
		t.Fatalf("after the host came back: %+v, %+v", rec, r.fleet(t))
	}
}

// A host-wide loss of several tasks is one fleet incident, each lost
// attempt a child under it, and one diagnosis; the loss's notice is kept.
func TestAGroupedLossIsOneIncidentAndOneDiagnosis(t *testing.T) {
	t.Parallel()
	r := newHostRig(t, recovery.Auto, 3)
	r.passTo(t, 10*time.Minute) // every session is seen live
	r.devbox.status.TmuxStart, r.devbox.status.Windows = 2000, nil
	r.passTo(t, 15*time.Minute)
	all, fleet := r.incidents(t), r.fleet(t)
	var children []string
	for _, inc := range all {
		if inc.Target != "" {
			children = append(children, inc.Target)
			if inc.Parent != fleet.ID || inc.Class != "host" || len(inc.Rounds) != 0 {
				t.Fatalf("child %+v", inc)
			}
		}
	}
	if fleet.Cause != "sessions-lost" || len(children) != 3 || r.diagnoses() != 1 || len(fleet.Rounds) != 1 || r.notes(t, lossNotice) != 1 {
		t.Fatalf("fleet %+v, children %v, %d diagnoses", fleet, children, r.diagnoses())
	}
}

// An operator's pause of the host while recovery's holds becomes theirs,
// and is kept after recovery.
func TestTheOperatorsPauseDuringAnIncidentIsKept(t *testing.T) {
	t.Parallel()
	r := newHostRig(t, recovery.Auto, 1)
	r.answer(recovery.Pause, 30)
	r.devbox.outage = true
	r.passTo(t, control.UnreachableAsk+2*time.Minute)
	execute(t, r.c.Service, control.Request{Op: "host-pause", ID: "devbox"})
	r.devbox.outage = false
	r.passTo(t, control.UnreachableAsk+5*time.Minute)
	if rec := r.record(t); !rec.Paused || rec.PausedBy() != control.PausedByOperator || r.fleet(t).State != control.IncidentClosed {
		t.Fatalf("after recovery: %+v, %+v", rec, r.fleet(t))
	}
}

// Advise recommends through a notice, in place of the question, and
// changes nothing.
func TestAdviseRecommendsAHostActionAndMutatesNothing(t *testing.T) {
	t.Parallel()
	r := newHostRig(t, recovery.Advise, 1)
	first := r.current(t, 0)
	r.answer(recovery.Evacuate, 30)
	r.devbox.outage = true
	r.passTo(t, control.UnreachableAsk+2*time.Minute)
	if rec := r.record(t); rec.Paused || r.current(t, 0).ID != first.ID || r.notes(t, "Recovery recommends evacuate on devbox") != 1 || r.questions() != 0 {
		t.Fatalf("advise changed %+v, or recommended %d times", rec, r.notes(t, "Recovery recommends"))
	}
}

// In legacy the question and the loss's notice are as they were, and no
// incident opens.
func TestLegacyKeepsTheQuestionAndTheLossNotice(t *testing.T) {
	t.Parallel()
	r := newHostRig(t, recovery.Legacy, 2)
	r.answer(recovery.Pause, 30)
	r.passTo(t, 10*time.Minute)
	r.devbox.outage = true
	r.passTo(t, 10*time.Minute+control.UnreachableAsk+2*time.Minute)
	if r.questions() != 1 || r.notes(t, unreachableLead) != 1 || len(r.incidents(t)) != 0 || r.diagnoses() != 0 || r.record(t).Paused {
		t.Fatalf("%d questions, incidents %+v", r.questions(), r.incidents(t))
	}
	r.devbox.outage = false
	r.devbox.status.TmuxStart, r.devbox.status.Windows = 2000, nil
	r.passTo(t, 10*time.Minute+control.UnreachableAsk+4*time.Minute)
	if r.notes(t, lossNotice) != 1 || len(r.incidents(t)) != 0 {
		t.Fatalf("the loss notice, or incidents %+v", r.incidents(t))
	}
}

// Another class's incident on a task of a host in a fleet incident is
// correlated under it, and waits for it with no round of its own.
func TestAnItemIncidentOnAHostInAFleetIncidentWaitsForIt(t *testing.T) {
	t.Parallel()
	r := newHostRig(t, recovery.Auto, 1)
	probe := &probeClass{class: recovery.Merge, causes: []string{"stuck"}}
	r.c.Recovery = append(r.c.Recovery, probe)
	r.devbox.outage = true
	r.passTo(t, control.UnreachableAsk+2*time.Minute)
	probe.firing = true
	r.passTo(t, control.UnreachableAsk+4*time.Minute)
	fleet := r.fleet(t)
	i := slices.IndexFunc(r.incidents(t), func(inc control.Incident) bool { return inc.Class == string(recovery.Merge) })
	if i < 0 {
		t.Fatal("no merge incident")
	}
	if inc := r.incidents(t)[i]; inc.Parent != fleet.ID || len(inc.Rounds) != 0 || r.diagnoses() != 1 {
		t.Fatalf("the merge incident %+v under %s; %d diagnoses", inc, fleet.ID, r.diagnoses())
	}
	// Once the host is back and its incident closed, the merge incident
	// diagnoses on its own.
	r.devbox.outage = false
	r.passTo(t, control.UnreachableAsk+7*time.Minute)
	if inc := r.incidents(t)[i]; r.fleet(t).State != control.IncidentClosed || len(inc.Rounds) != 1 || r.diagnoses() != 2 {
		t.Fatalf("after the fleet incident closed: %+v; %d diagnoses", inc, r.diagnoses())
	}
}

// Sessions dying in a burst on one host are a fleet incident too.
func TestABurstOfDeathsOnAHostIsAFleetIncident(t *testing.T) {
	t.Parallel()
	r := newHostRig(t, recovery.Auto, 2)
	r.passTo(t, 10*time.Minute)
	for i := range r.devbox.status.Windows {
		r.devbox.status.Windows[i].Alive = false
	}
	r.passTo(t, 12*time.Minute)
	fleet := r.fleet(t)
	if fleet.Cause != "failures" || fleet.Host != "devbox" || r.diagnoses() != 1 {
		t.Fatalf("fleet %+v, %d diagnoses", fleet, r.diagnoses())
	}
}

// A diagnosis's unpause lifts only its incident's pause; the class takes
// no item action, and probes what the pass read.
func TestTheHostClassAppliesOnlyHostActions(t *testing.T) {
	t.Parallel()
	r := newHostRig(t, recovery.Auto, 1)
	open := func(gen string) string {
		out, err := r.c.Service.Execute(coordinatorActor, control.Request{Op: "incident-open", Key: control.Secret(), Incident: &control.IncidentRequest{
			IncidentKey: control.IncidentKey{Class: "host", Cause: reconcile.CauseUnreachable, Host: "devbox", Generation: gen}}})
		if err != nil {
			t.Fatal(err)
		}
		return out.Incident.ID
	}
	own, other := open("1"), open("2")
	d := reconcile.Decision{Incident: own, Cause: reconcile.CauseUnreachable, Generation: "1", Host: "devbox", Reason: "it is back"}
	class := HostRecovery()
	d.Action = recovery.Pause
	if err := class.Apply(r.c, d, "k1", reconcile.View{}, nil); err != nil || r.record(t).PausedBy() != control.PausedByRecovery {
		t.Fatalf("pause: %v, %+v", err, r.record(t))
	}
	d.Action, d.Incident = recovery.Unpause, other
	if err := class.Apply(r.c, d, "k2", reconcile.View{}, nil); err != nil || !r.record(t).Paused {
		t.Fatalf("another incident's unpause: %v, %+v", err, r.record(t))
	}
	d.Incident = own
	if err := class.Apply(r.c, d, "k3", reconcile.View{}, nil); err != nil || r.record(t).Paused {
		t.Fatalf("unpause: %v, %+v", err, r.record(t))
	}
	d.Action = recovery.Restart
	if err := class.Apply(r.c, d, "k4", reconcile.View{}, nil); err == nil {
		t.Fatal("the host class restarted a task")
	}
	if class.Class() != recovery.Host {
		t.Fatalf("class %s", class.Class())
	}
	v := reconcile.View{Fleet: reconcile.Fleet{Hosts: []reconcile.HostLoad{{Name: "devbox", Unreachable: "ssh: exit 255"}}}}
	if got := class.Probe(r.c, v, reconcile.Decision{Probe: recovery.HostStatus, Target: recovery.NewTarget(recovery.HostTarget, "devbox")}); got.OK {
		t.Fatalf("probe %+v", got)
	}
}
