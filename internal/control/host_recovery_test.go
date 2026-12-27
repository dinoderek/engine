package control

import (
	"strings"
	"testing"
	"time"
)

// recoveryPause is recovery's pause or lift of host for incident id, as op
// "recovery-pause" or "recovery-unpause", under key.
func recoveryPause(op, host, id, key string) Request {
	return Request{Op: op, ID: host, Key: key, Transition: &Transition{Reason: "the host stopped answering",
		Pause: &RecoveryPause{Incident: id, Cause: "unreachable", Generation: "1700000000"}}}
}

// fleetIncident opens a host incident of host, its generation gen, and
// returns its ID.
func fleetIncident(t *testing.T, s Service, host, gen string) string {
	t.Helper()
	return call(t, s, coordinator, Request{Op: "incident-open", Key: Secret(), Incident: &IncidentRequest{
		IncidentKey: IncidentKey{Class: "host", Cause: "unreachable", Host: host, Generation: gen}}}).Incident.ID
}

// hostRecord is host's record in s.
func hostRecord(t *testing.T, s Service, host string) HostRecord {
	t.Helper()
	return mustSnapshot(t, s).Hosts[host]
}

// recoveryNotes counts the operator's notes about host that hold text.
func recoveryNotes(t *testing.T, s Service, host, text string) int {
	t.Helper()
	n := 0
	for _, u := range mustSnapshot(t, s).Updates {
		if u.Host == host && u.Recipient == "operator" && strings.Contains(u.Body, text) {
			n++
		}
	}
	return n
}

func TestRecoveryPausesAHostAsItsOwnAndLiftsOnlyThatPause(t *testing.T) {
	t.Parallel()
	s, _ := onHosts(t)
	i1, i2 := fleetIncident(t, s, "devbox", "1"), fleetIncident(t, s, "devbox", "2")
	out := call(t, s, coordinator, recoveryPause("recovery-pause", "devbox", i1, "k1"))
	rec := hostRecord(t, s, "devbox")
	if !out.Host.Paused || !rec.Paused || rec.PausedBy() != PausedByRecovery || rec.Recovery.Incident != i1 || rec.Changes != 1 {
		t.Fatalf("pause: %+v, record %+v", out.Host, rec)
	}
	// Applied again under its key, or a fresh one, it changes nothing more.
	call(t, s, coordinator, recoveryPause("recovery-pause", "devbox", i1, "k1"))
	call(t, s, coordinator, recoveryPause("recovery-pause", "devbox", i2, "k2"))
	if rec := hostRecord(t, s, "devbox"); rec.Recovery.Incident != i1 || rec.Changes != 1 || recoveryNotes(t, s, "devbox", "Recovery paused devbox") != 1 {
		t.Fatalf("a repeated pause: %+v", rec)
	}
	// Another incident's lift leaves it; its own lifts it, once.
	call(t, s, coordinator, recoveryPause("recovery-unpause", "devbox", i2, "l1"))
	if !hostRecord(t, s, "devbox").Paused {
		t.Fatal("another incident lifted the pause")
	}
	call(t, s, coordinator, recoveryPause("recovery-unpause", "devbox", i1, "l2"))
	call(t, s, coordinator, recoveryPause("recovery-unpause", "devbox", i1, "l3"))
	if rec := hostRecord(t, s, "devbox"); rec.Paused || rec.Recovery != nil || rec.PausedBy() != "" || rec.Changes != 2 ||
		recoveryNotes(t, s, "devbox", "Recovery lifted its pause of devbox") != 1 {
		t.Fatalf("lift: %+v", rec)
	}
}

// A host is no item, though its name may end like one.
func TestRecoveryPausesAHostNamedLikeAnItem(t *testing.T) {
	t.Parallel()
	s := service(t)
	for _, host := range []string{"box-n1", "box-p1", "n1"} {
		inc := fleetIncident(t, s, host, "1")
		call(t, s, coordinator, recoveryPause("recovery-pause", host, inc, "p-"+host))
		if !hostRecord(t, s, host).Paused {
			t.Errorf("%s is not paused", host)
		}
		call(t, s, coordinator, recoveryPause("recovery-unpause", host, inc, "l-"+host))
		if hostRecord(t, s, host).Paused {
			t.Errorf("%s stays paused", host)
		}
	}
}

// Closing a fleet incident lifts the pause it set in the same write, so no
// pause outlives its incident, and a closed incident pauses nothing.
func TestClosingAFleetIncidentLiftsItsPause(t *testing.T) {
	t.Parallel()
	s, _ := onHosts(t)
	i1, i2 := fleetIncident(t, s, "devbox", "1"), fleetIncident(t, s, "spare", "1")
	call(t, s, coordinator, recoveryPause("recovery-pause", "devbox", i1, "k1"))
	call(t, s, coordinator, recoveryPause("recovery-pause", "spare", i2, "k2"))
	pause(t, s, "pause", "spare", "p")
	for _, id := range []string{i1, i2} {
		call(t, s, coordinator, Request{Op: "incident-close", ID: id, Key: Secret(), Incident: &IncidentRequest{Reason: "no longer observed"}})
	}
	if rec := hostRecord(t, s, "devbox"); rec.Paused || rec.Recovery != nil || recoveryNotes(t, s, "devbox", "its incident closed: no longer observed") != 1 {
		t.Fatalf("after the close: %+v", rec)
	}
	if rec := hostRecord(t, s, "spare"); !rec.Paused || rec.PausedBy() != PausedByOperator {
		t.Fatalf("the close lifted the operator's pause: %+v", rec)
	}
	reject(t, s, coordinator, recoveryPause("recovery-pause", "devbox", i1, "k3"), 409)
	reject(t, s, coordinator, recoveryPause("recovery-pause", "devbox", i2, "k4"), 409)
	reject(t, s, coordinator, recoveryPause("recovery-pause", "devbox", "i999", "k5"), 409)
	if hostRecord(t, s, "devbox").Paused {
		t.Fatal("a closed incident paused its host")
	}
}

func TestRecoveryNeverTakesOrLiftsTheOperatorsPause(t *testing.T) {
	t.Parallel()
	s, _ := onHosts(t)
	i1, i2 := fleetIncident(t, s, "devbox", "1"), fleetIncident(t, s, "spare", "1")
	pause(t, s, "pause", "devbox", "p")
	call(t, s, coordinator, recoveryPause("recovery-pause", "devbox", i1, "k1"))
	call(t, s, coordinator, recoveryPause("recovery-unpause", "devbox", i1, "k2"))
	if rec := hostRecord(t, s, "devbox"); !rec.Paused || rec.PausedBy() != PausedByOperator {
		t.Fatalf("recovery took over the operator's pause: %+v", rec)
	}
	// The operator's pause of a host recovery paused takes the pause over.
	call(t, s, coordinator, recoveryPause("recovery-pause", "spare", i2, "k3"))
	changes := hostRecord(t, s, "spare").Changes
	pause(t, s, "pause", "spare", "p2")
	call(t, s, coordinator, recoveryPause("recovery-unpause", "spare", i2, "k4"))
	if rec := hostRecord(t, s, "spare"); !rec.Paused || rec.PausedBy() != PausedByOperator || rec.Changes != changes+1 {
		t.Fatalf("after the operator's pause: %+v", rec)
	}
	// Their resume lifts any pause.
	pause(t, s, "resume", "devbox", "r")
	call(t, s, coordinator, recoveryPause("recovery-pause", "devbox", i1, "k5"))
	pause(t, s, "resume", "devbox", "r2")
	if rec := hostRecord(t, s, "devbox"); rec.Paused || rec.Recovery != nil || rec.TakenOver != i1 {
		t.Fatalf("after the operator's resume: %+v", rec)
	}
	// Recovery does not pause it again for that incident, only for another.
	reject(t, s, coordinator, recoveryPause("recovery-pause", "devbox", i1, "k6"), 409)
	call(t, s, coordinator, recoveryPause("recovery-pause", "devbox", fleetIncident(t, s, "devbox", "2"), "k7"))
	if !hostRecord(t, s, "devbox").Paused {
		t.Fatal("another incident could not pause the host")
	}
}

func TestOnlyTheCoordinatorPausesAHostForAnIncident(t *testing.T) {
	t.Parallel()
	s, _ := onHosts(t)
	i1 := fleetIncident(t, s, "devbox", "1")
	reject(t, s, op, recoveryPause("recovery-pause", "devbox", i1, "k"), 403)
	reject(t, s, coordinator, Request{Op: "recovery-pause", ID: "devbox", Key: "k", Transition: &Transition{}}, 400)
	reject(t, s, coordinator, Request{Op: "recovery-pause", ID: "devbox", Key: "k"}, 400)
	reject(t, s, coordinator, recoveryPause("recovery-pause", "", i1, "k"), 400)
	reject(t, s, coordinator, recoveryPause("recovery-pause", "nowhere", fleetIncident(t, s, "nowhere", "1"), "k"), 400)
	// The incident must be the host's own, and of the host class.
	reject(t, s, coordinator, recoveryPause("recovery-pause", "spare", i1, "k"), 409)
	other := call(t, s, coordinator, Request{Op: "incident-open", Key: Secret(), Incident: &IncidentRequest{
		IncidentKey: IncidentKey{Class: "dispatch", Cause: "refused", Host: "devbox", Generation: "1"}}}).Incident.ID
	reject(t, s, coordinator, recoveryPause("recovery-pause", "devbox", other, "k"), 409)
	if hostRecord(t, s, "devbox").Paused || hostRecord(t, s, "spare").Paused {
		t.Fatal("a refused pause paused")
	}
}

func TestAHostWideLossIsKeptOnTheHostRecord(t *testing.T) {
	t.Parallel()
	f := newLossFixture(t)
	if _, err := f.s.SawTmux("devbox", TmuxRead{Known: true, Start: 1000}, windows(f.a1, f.a2)); err != nil {
		t.Fatal(err)
	}
	if rec := hostRecord(t, f.s, "devbox"); !rec.LostAt.IsZero() || len(rec.Lost) != 0 {
		t.Fatalf("no loss yet: %+v", rec)
	}
	if _, err := f.s.SawTmux("devbox", TmuxRead{}, windows()); err != nil {
		t.Fatal(err)
	}
	rec := hostRecord(t, f.s, "devbox")
	if rec.LostAt.IsZero() || len(rec.Lost) != 2 || rec.Lost[0].Item != f.t1.ID || rec.Lost[0].Attempt != f.a1 || rec.Lost[1].Attempt != f.a2 || rec.TmuxStart != 1000 {
		t.Fatalf("the loss: %+v", rec)
	}
}

func TestADeathIsKeptOnItsHostForAnHourAtMostTenAtATime(t *testing.T) {
	t.Parallel()
	s := service(t)
	start := time.Date(2026, 11, 22, 9, 0, 0, 0, time.UTC)
	err := s.write(func(tx *Tx) error {
		for i := range 12 {
			noteDeath(tx, Attempt{ID: "a" + string(rune('a'+i)), Item: "t1", Host: "devbox", Ended: start.Add(time.Duration(i) * time.Minute)})
		}
		noteDeath(tx, Attempt{ID: "elsewhere", Item: "t1"})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	rec := hostRecord(t, s, "devbox")
	if len(rec.Deaths) != 10 || rec.Deaths[0].Attempt != "ac" || rec.Deaths[9].Attempt != "al" {
		t.Fatalf("deaths: %+v", rec.Deaths)
	}
	err = s.write(func(tx *Tx) error {
		noteDeath(tx, Attempt{ID: "late", Item: "t2", Host: "devbox", Ended: start.Add(71 * time.Minute)})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if rec := hostRecord(t, s, "devbox"); len(rec.Deaths) != 2 || rec.Deaths[1].Attempt != "late" {
		t.Fatalf("an hour later: %+v", rec.Deaths)
	}
}

func TestACrashOrEarlyDeathIsNotedOnItsHostAndAHostWideLossIsNot(t *testing.T) {
	t.Parallel()
	f := newLossFixture(t)
	if _, err := f.s.EndDead(f.a1, "t1's session has died", ""); err != nil {
		t.Fatal(err)
	}
	if d := hostRecord(t, f.s, "devbox").Deaths; len(d) != 1 || d[0].Attempt != f.a1 || d[0].Item != f.t1.ID {
		t.Fatalf("deaths after a death: %+v", d)
	}
	if _, err := f.s.SawTmux("devbox", TmuxRead{}, windows()); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.EndDead(f.a2, "t2's session has died", ""); err != nil {
		t.Fatal(err)
	}
	if d := hostRecord(t, f.s, "devbox").Deaths; len(d) != 1 {
		t.Fatalf("a host-wide loss was noted as a death: %+v", d)
	}
}

func TestQuietHoldsBackTheUnreachableQuestion(t *testing.T) {
	t.Parallel()
	s, _ := onHosts(t)
	now := stretch
	s.Now = func() time.Time { return now }
	quiet := true
	saw := func() {
		err := s.SawReachQuiet("devbox", false, everyWindowAlive, func(_ *Tx, rec HostRecord) bool {
			if !rec.UnreachableSince.Equal(stretch) {
				t.Fatalf("quiet read %+v", rec)
			}
			return quiet
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	saw()
	now = stretch.Add(UnreachableAsk)
	saw()
	if got := fleetQuestions(mustSnapshot(t, s)); len(got) != 0 {
		t.Fatalf("asked while quiet: %+v", got)
	}
	quiet = false
	saw()
	if got := fleetQuestions(mustSnapshot(t, s)); len(got) != 1 {
		t.Fatalf("not asked once quiet ended: %+v", got)
	}
}
