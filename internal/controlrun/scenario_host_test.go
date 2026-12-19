package controlrun

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/recovery"
)

var hostScenarios = []scenario{
	{recovery.Host, progressing, hostProgressing},
	{recovery.Host, stalled, hostStalled},
	{recovery.Host, unsafe, hostUnsafe},
}

var hostLegacy = []legacyScenario{{recovery.Host, hostLegacyParity}}

// newHostScenario is a host rig of n tasks with every class registered in
// mode.
func newHostScenario(t *testing.T, mode recovery.Mode, n int) *hostRig {
	t.Helper()
	r := newHostRig(t, mode, n)
	everyClass(r.c, mode)
	return r
}

// A host that comes back recovers without moving its work, and a grouped
// loss is one fleet incident with one diagnosis.
func hostProgressing(t *testing.T, mode recovery.Mode) *Coordinator {
	t.Run("back within the wait", func(t *testing.T) { hostBackWithinTheWait(t, mode) })
	r := newHostScenario(t, mode, 3)
	t.Run("grouped loss", func(t *testing.T) { hostGroupedLoss(t, mode, r) })
	return r.c
}

// A host back within the pause's wait is never evacuated, and the
// question about it is never asked. In auto recovery pauses it, then
// lifts its own pause as the incident closes recovered; advise only
// recommends the pause.
func hostBackWithinTheWait(t *testing.T, mode recovery.Mode) {
	r := newHostScenario(t, mode, 1)
	first := r.current(t, 0)
	r.answer(recovery.Pause, 30)
	r.devbox.outage = true
	r.passTo(t, control.UnreachableAsk+2*time.Minute)
	inc := r.fleet(t)
	if inc.Cause != "unreachable" || r.questions() != 0 {
		t.Fatalf("incident %+v, %d questions", inc, r.questions())
	}
	if mode == recovery.Advise {
		proposed(t, inc, recovery.Pause)
		if r.record(t).Paused || r.notes(t, "Recovery recommends pause on devbox") != 1 {
			t.Fatalf("advise paused, or recommended %d times: %+v", r.notes(t, "Recovery recommends"), r.record(t))
		}
	} else if rec := r.record(t); rec.PausedBy() != control.PausedByRecovery || rec.Recovery.Incident != inc.ID || r.notes(t, "Recovery paused devbox") != 1 {
		t.Fatalf("after the pause: %+v", rec)
	}
	r.devbox.outage = false
	r.passTo(t, control.UnreachableAsk+5*time.Minute)
	inc = r.fleet(t)
	if rec := r.record(t); rec.Paused || rec.Recovery != nil || inc.State != control.IncidentClosed {
		t.Fatalf("after the host came back: %+v, incident %+v", rec, inc)
	}
	if at := r.current(t, 0); at.ID != first.ID || at.State != "running" || r.questions() != 0 || len(r.devbox.released) != 0 {
		t.Fatalf("the task moved, or %d questions: %+v", r.questions(), at)
	}
	persisted(t, inc, mode)
	if mode == recovery.Advise {
		onlyProposals(t, r.c)
		return
	}
	if !strings.HasPrefix(inc.Reason, "recovered") || r.notes(t, "Recovery lifted its pause of devbox") != 1 {
		t.Fatalf("incident %+v", inc)
	}
}

// A host-wide loss of three sessions is one fleet incident, each lost
// attempt a child under it with no round of its own, and one diagnosis;
// the loss's notice is kept.
func hostGroupedLoss(t *testing.T, mode recovery.Mode, r *hostRig) {
	r.passTo(t, 10*time.Minute) // every session is seen live
	r.devbox.status.TmuxStart, r.devbox.status.Windows = 2000, nil
	r.passTo(t, 15*time.Minute)
	fleet := r.fleet(t)
	var children []string
	for _, inc := range incidentsOf(t, r.c, recovery.Host) {
		if inc.Target == "" {
			continue
		}
		children = append(children, inc.Target)
		if inc.Parent != fleet.ID || len(inc.Rounds) != 0 {
			t.Fatalf("child %+v", inc)
		}
	}
	if fleet.Cause != "sessions-lost" || len(children) != 3 || r.diagnoses() != 1 || len(fleet.Rounds) != 1 || r.notes(t, lossNotice) != 1 {
		t.Fatalf("fleet %+v, children %v, %d diagnoses", fleet, children, r.diagnoses())
	}
	persisted(t, fleet, mode)
	if mode == recovery.Advise {
		onlyProposals(t, r.c)
	}
}

// A host back but unhealthy is evacuated in auto: its tasks' work is
// pushed by the release and they run on mac, and recovery's pause holds
// until devbox is healthy, then lifts. Advise only recommends the pause,
// so nothing is paused, released or moved, and with no pause there is
// nothing to evacuate.
func hostStalled(t *testing.T, mode recovery.Mode) *Coordinator {
	r := newHostScenario(t, mode, 2)
	before, _ := snapshotOf(r.c.Service.Store)
	r.answer(recovery.Pause, 5)
	r.devbox.outage = true
	r.passTo(t, control.UnreachableAsk+2*time.Minute)
	r.devbox.outage = false
	r.devbox.status.TmuxCwdGone = &hostops.TmuxCwdGone{Reason: "its working directory is gone"}
	r.answer(recovery.Evacuate, 10)
	r.passTo(t, control.UnreachableAsk+12*time.Minute)
	fleet := r.fleet(t)
	persisted(t, fleet, mode)
	if mode == recovery.Advise {
		proposed(t, fleet, recovery.Pause)
		onlyProposals(t, r.c)
		unchanged(t, r.c, before, r.tasks[0].ID, r.tasks[1].ID)
		if r.record(t).Paused || len(r.devbox.released) != 0 || len(r.mac.launches) != 0 || r.notes(t, "Recovery recommends pause on devbox") != 1 {
			t.Fatalf("advise acted: %+v, released %v", r.record(t), r.devbox.released)
		}
		return r.c
	}
	for i := range r.tasks {
		if at := r.current(t, i); at.Host != "mac" || at.State != "running" {
			t.Fatalf("%s was not evacuated: %+v", r.tasks[i].ID, at)
		}
	}
	if len(r.devbox.released) != 2 || slices.ContainsFunc(r.devbox.outcomes, func(o hostops.Outcome) bool { return o != hostops.RunMoved }) {
		t.Fatalf("released %v with %v", r.devbox.released, r.devbox.outcomes)
	}
	if rec := r.record(t); rec.PausedBy() != control.PausedByRecovery || fleet.State == control.IncidentClosed {
		t.Fatalf("the pause or incident ended while devbox is unready: %+v", rec)
	}
	r.devbox.status.TmuxCwdGone = nil
	r.passTo(t, control.UnreachableAsk+14*time.Minute)
	if rec := r.record(t); rec.Paused || r.fleet(t).State != control.IncidentClosed || r.questions() != 0 {
		t.Fatalf("after devbox was healthy: %+v, %+v", rec, r.fleet(t))
	}
	return r.c
}

// Work on a host recovery cannot read is never moved or released: each
// evacuation is refused in auto and only recommended in advise, and once
// the budget is spent the incident escalates once and the question is
// asked. Back, the host closes the incident with no pause left.
func hostUnsafe(t *testing.T, mode recovery.Mode) *Coordinator {
	r := newHostScenario(t, mode, 1)
	first := r.current(t, 0)
	r.answer(recovery.Pause, 5)
	r.devbox.outage = true
	r.passTo(t, control.UnreachableAsk+2*time.Minute)
	r.answer(recovery.Evacuate, 5)
	r.passTo(t, control.UnreachableAsk+40*time.Minute)
	inc := r.fleet(t)
	if inc.Escalated.IsZero() || r.notes(t, "back to you") != 1 || r.questions() != 1 || r.notes(t, unreachableLead) != 1 {
		t.Fatalf("not escalated once, or %d questions: %q", r.questions(), outcomes(inc))
	}
	if at := r.current(t, 0); at.ID != first.ID || at.State == "ended" || len(r.devbox.released) != 0 || len(r.mac.launches) != 0 {
		t.Fatalf("moved or released blind: %+v, released %v", at, r.devbox.released)
	}
	persisted(t, inc, mode)
	if mode == recovery.Advise {
		onlyProposals(t, r.c)
		if r.record(t).Paused {
			t.Fatal("advise paused the host")
		}
	} else {
		if !slices.ContainsFunc(outcomes(inc), func(o string) bool { return strings.Contains(o, "never moves work off it blind") }) {
			t.Fatalf("outcomes %q", outcomes(inc))
		}
		if r.record(t).PausedBy() != control.PausedByRecovery {
			t.Fatalf("recovery's pause did not hold: %+v", r.record(t))
		}
	}
	r.devbox.outage = false
	r.passTo(t, control.UnreachableAsk+42*time.Minute)
	if rec := r.record(t); rec.Paused || r.fleet(t).State != control.IncidentClosed {
		t.Fatalf("after the host came back: %+v, %+v", rec, r.fleet(t))
	}
	return r.c
}

// In legacy the unreachable host's question and the loss's notice are as
// they were, with every class registered: no incident and no diagnosis.
func hostLegacyParity(t *testing.T) {
	r := newHostScenario(t, recovery.Legacy, 2)
	r.answer(recovery.Pause, 30)
	r.passTo(t, 10*time.Minute)
	r.devbox.outage = true
	r.passTo(t, 10*time.Minute+control.UnreachableAsk+2*time.Minute)
	if r.questions() != 1 || r.notes(t, unreachableLead) != 1 || r.record(t).Paused {
		t.Fatalf("%d questions, %d unreachable notices", r.questions(), r.notes(t, unreachableLead))
	}
	r.devbox.outage = false
	r.devbox.status.TmuxStart, r.devbox.status.Windows = 2000, nil
	r.passTo(t, 10*time.Minute+control.UnreachableAsk+4*time.Minute)
	if r.notes(t, lossNotice) != 1 {
		t.Fatalf("%d loss notices", r.notes(t, lossNotice))
	}
	noIncidents(t, r.c, r.diagnoses())
}
