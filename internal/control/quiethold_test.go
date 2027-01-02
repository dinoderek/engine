package control

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"
)

// quietRig is onHosts with a clock, an initiative and its open session, whose
// attempt is on devbox.
type quietRig struct {
	Service
	tasks []Item
	in    Item
	a     Actor
	at    Attempt
	clock *time.Time
}

func quietOn(t *testing.T) quietRig {
	t.Helper()
	s, tasks := onHosts(t)
	clock := time.Date(2026, 11, 22, 9, 0, 0, 0, time.UTC)
	q := quietRig{Service: s, tasks: tasks, clock: &clock}
	q.Now = func() time.Time { return *q.clock }
	q.in = newInitiative(t, q.Service, tasks[0].Repo)
	q.a, q.at = openSession(t, q.Service, q.in)
	return q
}

func quietFor(host string, d time.Duration) Request {
	return Request{Op: OpHostQuiet, ID: host, Body: "Time the gate", QuietSeconds: int(d / time.Second)}
}

func (q quietRig) quiet(t *testing.T, a Actor, r Request) HostChange {
	t.Helper()
	return *call(t, q.Service, a, r).Host
}

// claims stops the first task and reports whether devbox takes it again.
func (q quietRig) claims(t *testing.T) bool {
	t.Helper()
	id := q.tasks[0].ID
	if at := itemOf(t, q.Service, id).Attempt; mustSnapshot(t, q.Service).Attempts[at].State != "ended" {
		call(t, q.Service, op, Request{Op: "task-stop", ID: id})
		call(t, q.Service, op, Request{Op: "task-resume", ID: id})
	}
	_, err := q.Execute(op, Request{Op: "claim", ID: id, Body: "devbox", State: "claude", Key: Secret()})
	if err != nil && !strings.Contains(err.Error(), "host devbox is held quiet until ") {
		t.Fatalf("the claim failed for another reason: %v", err)
	}
	return err == nil
}

func (q quietRig) notices(t *testing.T) []Update {
	t.Helper()
	return slices.DeleteFunc(call(t, q.Service, op, Request{Op: "updates", ID: q.in.ID}).Updates, func(u Update) bool {
		return !strings.Contains(u.Body, "quiet")
	})
}

func TestASessionStartsReadsExtendsAndEndsItsOwnQuietHold(t *testing.T) {
	t.Parallel()
	q := quietOn(t)
	t0 := *q.clock
	got := q.quiet(t, q.a, quietFor("devbox", time.Hour))
	want := QuietHold{KnownHost: true, Initiative: q.in.ID, By: "demo-goal-" + q.in.ID, Why: "Time the gate", Since: t0, Until: t0.Add(time.Hour)}
	if got.Name != "devbox" || got.Quiet == nil || *got.Quiet != want || got.Paused {
		t.Fatalf("the new hold: %+v, %+v", got, got.Quiet)
	}
	if told := q.notices(t); len(told) != 1 || told[0].Recipient != "operator" ||
		!strings.Contains(told[0].Body, "holds host devbox quiet until 10:00 UTC") || !strings.Contains(told[0].Body, "Time the gate") ||
		!strings.Contains(told[0].Body, "engine host quiet devbox --end") {
		t.Errorf("the operator's notice: %+v", told)
	}
	*q.clock = t0.Add(30 * time.Minute)
	if got = q.quiet(t, q.a, quietFor("devbox", 150*time.Minute)); !got.Quiet.Since.Equal(t0) || !got.Quiet.Until.Equal(t0.Add(QuietLimit)) {
		t.Errorf("a repeat: %+v", got.Quiet)
	}
	reject(t, q.Service, q.a, quietFor("devbox", 151*time.Minute), 400)
	if got = q.quiet(t, q.a, Request{Op: OpHostQuietShow, ID: "devbox"}); got.Quiet == nil || !got.Quiet.Until.Equal(t0.Add(QuietLimit)) {
		t.Errorf("a refused repeat moved the end: %+v", got.Quiet)
	}
	if len(q.notices(t)) != 1 {
		t.Errorf("a repeat told the operator again")
	}
	if got = q.quiet(t, q.a, Request{Op: OpHostQuietEnd, ID: "devbox"}); got.Quiet != nil || got.QuietEnded == nil {
		t.Errorf("its end: %+v", got)
	}
	if got = q.quiet(t, q.a, Request{Op: OpHostQuietEnd, ID: "devbox"}); got.QuietEnded != nil {
		t.Errorf("a second end ended %+v", got.QuietEnded)
	}
	q.quiet(t, op, quietFor("spare", time.Hour))
	if len(q.notices(t)) != 1 {
		t.Error("the operator is told of their own hold")
	}
}

func TestAQuietHoldIsRefusedWhereItIsNotTheSessions(t *testing.T) {
	t.Parallel()
	q := quietOn(t)
	other := newInitiative(t, q.Service, q.tasks[0].Repo)
	b, _ := openSession(t, q.Service, other)
	q.quiet(t, q.a, quietFor("devbox", time.Hour))
	q.quiet(t, op, quietFor("spare", time.Hour))

	_, err := q.Execute(b, Request{Op: OpHostQuiet, ID: "devbox", Body: "Mine", QuietSeconds: 60, Key: "b"})
	if err == nil || !strings.Contains(err.Error(), "already held quiet for demo-goal-"+q.in.ID+" until 10:00 UTC") {
		t.Errorf("a second holder: %v", err)
	}
	reject(t, q.Service, b, Request{Op: OpHostQuietEnd, ID: "devbox"}, 403)
	reject(t, q.Service, q.a, quietFor("spare", time.Minute), 409)
	reject(t, q.Service, q.a, Request{Op: OpHostQuietEnd, ID: "spare"}, 403)
	reject(t, q.Service, op, quietFor("devbox", time.Minute), 409)

	noReason, noLength := quietFor("mac", time.Hour), quietFor("mac", 0)
	noReason.Body = "  "
	huge := quietFor("mac", 0)
	huge.QuietSeconds = int(^uint(0) >> 1)
	for _, r := range []Request{quietFor("nowhere", time.Hour), {Op: OpHostQuietShow, ID: "nowhere"}, {Op: OpHostQuietEnd, ID: "nowhere"}, quietFor("", time.Hour),
		quietFor("mac", QuietLimit+time.Second), quietFor("mac", -time.Second), noReason, noLength, huge, {Op: OpHostQuietEnd, ID: "devbox", QuietSeconds: 60}} {
		reject(t, q.Service, q.a, r, 400)
	}
	for _, name := range []string{"host-pause", "host-resume", "host-move", "host-status", "host-log"} {
		reject(t, q.Service, q.a, Request{Op: name, ID: "devbox"}, 403)
	}
	if got := q.quiet(t, op, Request{Op: OpHostQuietEnd, ID: "devbox"}); got.QuietEnded == nil {
		t.Error("the operator cannot end a session's hold")
	}
}

func TestATasksQuietHoldEndsWithItsAttempt(t *testing.T) {
	t.Parallel()
	q := quietOn(t)
	call(t, q.Service, op, Request{Op: "task-stop", ID: q.tasks[0].ID})
	call(t, q.Service, op, Request{Op: "task-resume", ID: q.tasks[0].ID})
	worker, err := q.Authenticate(call(t, q.Service, op, Request{Op: "claim", ID: q.tasks[0].ID, Body: "spare", State: "claude"}).Credential, "the-operator's")
	if err != nil {
		t.Fatal(err)
	}
	if err := q.SetAttempt(worker.Attempt, "running", "@3"); err != nil {
		t.Fatal(err)
	}
	for _, r := range []Request{quietFor("devbox", time.Hour), {Op: OpHostQuietShow, ID: "devbox"}, {Op: OpHostQuietEnd, ID: "devbox"}} {
		reject(t, q.Service, coordinatorActor, r, 403)
	}
	for _, host := range []string{"devbox", "spare"} {
		got := q.quiet(t, worker, quietFor(host, time.Hour))
		if got.Quiet.Attempt != worker.Attempt || host == "spare" && slices.ContainsFunc(got.Running, func(r HostSession) bool { return r.Name == got.Quiet.By }) {
			t.Fatal(got)
		}
		reject(t, q.Service, q.a, Request{Op: OpHostQuietEnd, ID: host}, 403)
	}
	call(t, q.Service, op, Request{Op: "task-stop", ID: q.tasks[0].ID})
	for _, host := range []string{"devbox", "spare"} {
		if held := hostRec(t, q.Service, host).Quiet; held != nil {
			t.Fatalf("%s still held: %+v", host, held)
		}
	}
}

// The end is applied when the record is read: nothing runs, and the server
// restarts, between the hold and its end.
func TestAQuietHoldRefusesADispatchUntilItsEndAcrossARestart(t *testing.T) {
	t.Parallel()
	q := quietOn(t)
	q.quiet(t, q.a, quietFor("devbox", time.Hour))
	if q.claims(t) {
		t.Fatal("a held host took a dispatch")
	}
	rec := hostRec(t, q.Service, "devbox")
	if !rec.LaunchPaused("key", *q.clock) || rec.LaunchPaused("", q.clock.Add(time.Hour)) {
		t.Errorf("the hold does not apply to a keyed launch until its end: %+v", rec.Quiet)
	}
	path := q.Store.path
	if err := q.Store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	q.Store = reopened
	*q.clock = q.clock.Add(time.Hour - time.Second)
	if q.claims(t) {
		t.Error("the restart ended the hold")
	}
	*q.clock = q.clock.Add(time.Second)
	if got := q.quiet(t, q.a, Request{Op: OpHostQuietShow, ID: "devbox"}); got.Quiet != nil {
		t.Errorf("an ended hold is shown: %+v", got.Quiet)
	}
	if !q.claims(t) {
		t.Error("the host takes nothing after the end")
	}
	// A new hold begins its own three hours, and is told of.
	if got := q.quiet(t, q.a, quietFor("devbox", QuietLimit)); !got.Quiet.Since.Equal(*q.clock) || len(q.notices(t)) != 2 {
		t.Errorf("a hold after an ended one: %+v", got.Quiet)
	}
}

func TestAQuietHoldLeavesPausesAndUpgradeHoldsAsTheyWere(t *testing.T) {
	t.Parallel()
	recovery := func(t *testing.T, q quietRig) {
		storeWrite(t, q.Service, func(tx *Tx) {
			rec := tx.Host("devbox")
			rec.Paused, rec.PausedAt, rec.Recovery = true, *q.clock, &RecoveryPause{Incident: "i1", Cause: "deaths"}
			tx.PutHost("devbox", rec)
		})
	}
	others := map[string]func(*testing.T, quietRig){
		"the operator's pause": func(t *testing.T, q quietRig) { pause(t, q.Service, "pause", "devbox", "") },
		"recovery's pause":     recovery,
		"an upgrade's hold": func(t *testing.T, q quietRig) {
			if err := q.HoldForUpgrade("run-a", holdCommit, []string{"devbox"}); err != nil {
				t.Fatal(err)
			}
		},
	}
	for name, set := range others {
		for _, end := range []string{"ends", "expires"} {
			t.Run(name+", set first, "+end, func(t *testing.T) {
				t.Parallel()
				q := quietOn(t)
				set(t, q)
				before := besidesQuiet(t, q)
				q.quiet(t, q.a, quietFor("devbox", time.Hour))
				if got := besidesQuiet(t, q); got != before {
					t.Errorf("the start changed %s to %s", before, got)
				}
				q.finishes(t, end)
			})
			t.Run(name+", set later, "+end, func(t *testing.T) {
				t.Parallel()
				q := quietOn(t)
				q.quiet(t, q.a, quietFor("devbox", time.Hour))
				set(t, q)
				if hostRec(t, q.Service, "devbox").QuietAt(*q.clock) == nil {
					t.Error("the other one ended the quiet hold")
				}
				q.finishes(t, end)
			})
		}
	}
}

// besidesQuiet is devbox's record without its quiet hold.
func besidesQuiet(t *testing.T, q quietRig) string {
	t.Helper()
	rec := hostRec(t, q.Service, "devbox")
	rec.Quiet = nil
	return Encode(rec)
}

// finishes has devbox's quiet hold end or expire, which changes nothing else
// that keeps the host from work.
func (q quietRig) finishes(t *testing.T, how string) {
	t.Helper()
	before := besidesQuiet(t, q)
	shown, rec := q.quiet(t, q.a, Request{Op: OpHostQuietShow, ID: "devbox"}), hostRec(t, q.Service, "devbox")
	if shown.Paused != rec.Paused || (shown.Upgrade != nil) != (rec.Upgrade != nil) {
		t.Errorf("the reply shows pause %t and upgrade hold %+v of %s", shown.Paused, shown.Upgrade, before)
	}
	if how == "ends" {
		q.quiet(t, q.a, Request{Op: OpHostQuietEnd, ID: "devbox"})
	} else {
		*q.clock = q.clock.Add(time.Hour)
	}
	rec = hostRec(t, q.Service, "devbox")
	if got := besidesQuiet(t, q); got != before || rec.QuietAt(*q.clock) != nil || !rec.LaunchPaused("", *q.clock) {
		t.Errorf("after the hold: %s, was %s", got, before)
	}
}

func TestTheOperatorsResumeEndsAQuietHold(t *testing.T) {
	t.Parallel()
	q := quietOn(t)
	q.quiet(t, q.a, quietFor("devbox", time.Hour))
	if got := pause(t, q.Service, "pause", "devbox", ""); !got.Paused || got.Quiet == nil || got.QuietEnded != nil {
		t.Errorf("a pause on a held host: %+v", got)
	}
	// So it does on a host hosts.toml no longer has.
	q.Hosts = func() HostStatus { return HostStatus{At: *q.clock, Hosts: []HostRow{{Name: "spare"}}} }
	pause(t, q.Service, "resume", "devbox", "")
	reject(t, q.Service, op, Request{Op: "host-resume", ID: "devbox"}, 400)
	storeWrite(t, q.Service, func(tx *Tx) { setQuiet(tx, "devbox", &QuietHold{By: "x", Until: q.clock.Add(time.Hour)}) })
	if got := pause(t, q.Service, "resume", "devbox", ""); got.Quiet != nil || got.QuietEnded == nil || hostRec(t, q.Service, "devbox").Quiet != nil {
		t.Errorf("resume: %+v", got)
	}
}

func TestClosingTheInitiativeOrItsSessionEndsItsQuietHold(t *testing.T) {
	t.Parallel()
	yes := true
	for name, c := range map[string]struct {
		do   func(t *testing.T, q quietRig)
		ends bool
	}{
		"the session is closed": {func(t *testing.T, q quietRig) { call(t, q.Service, op, Request{Op: OpSessionClose, ID: q.in.ID}) }, true},
		"the initiative is closed": {func(t *testing.T, q quietRig) {
			call(t, q.Service, op, Request{Op: OpClose, ID: q.in.ID, Change: &InitiativeChange{Yes: yes}})
		}, true},
		"the initiative is deleted": {func(t *testing.T, q quietRig) { call(t, q.Service, op, Request{Op: "delete", ID: q.in.ID}) }, true},
		"the session is resumed": {func(t *testing.T, q quietRig) {
			if err := q.SessionOpened(q.at.ID, "@1", ""); err != nil {
				t.Fatal(err)
			}
			if _, err := q.BeginOpening(q.at.ID, true, 0, true); err != nil {
				t.Fatal(err)
			}
			if err := q.SessionOpened(q.at.ID, "@2", ""); err != nil {
				t.Fatal(err)
			}
		}, false},
		"its lost conversation is replaced": {func(t *testing.T, q quietRig) {
			if err := q.ReplaceSession(q.at.ID, "lost", true, nil); err != nil {
				t.Fatal(err)
			}
		}, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			q := quietOn(t)
			q.quiet(t, q.a, quietFor("devbox", time.Hour))
			q.quiet(t, op, quietFor("spare", time.Hour))
			c.do(t, q)
			if got := hostRec(t, q.Service, "devbox").QuietAt(*q.clock) == nil; got != c.ends {
				t.Errorf("the hold ended: %t", got)
			}
			if hostRec(t, q.Service, "spare").QuietAt(*q.clock) == nil {
				t.Error("the operator's hold ended with it")
			}
		})
	}
}

// The holder's own session may resume on the host it holds; another's waits,
// as on a paused host.
func TestAQuietHoldKeepsOnlyOtherInitiativesSessionsFromResuming(t *testing.T) {
	t.Parallel()
	q := quietOn(t)
	other := newInitiative(t, q.Service, q.tasks[0].Repo)
	openSession(t, q.Service, other)
	q.quiet(t, q.a, quietFor("devbox", time.Hour))
	held := func() map[string]bool {
		out := map[string]bool{}
		storeWrite(t, q.Service, func(tx *Tx) {
			for _, w := range tx.SessionWork(*q.clock) {
				out[w.Item.ID] = w.Held
			}
		})
		return out
	}
	if got := held(); got[q.in.ID] || !got[other.ID] {
		t.Errorf("held: %v", got)
	}
	pause(t, q.Service, "pause", "devbox", "")
	if got := held(); !got[q.in.ID] {
		t.Error("a pause does not hold the holder's session")
	}
	pause(t, q.Service, "resume", "devbox", "")
	if got := held(); got[other.ID] {
		t.Error("the other's session is held after the hold")
	}
}

func TestAQuietHoldListsOnlyThatHostsSessionsAndNothingOfThem(t *testing.T) {
	t.Parallel()
	q := quietOn(t)
	first := itemOf(t, q.Service, q.tasks[0].ID).Attempt
	q.Observe = func(at string) Observation {
		if at == first {
			return Observation{State: "waiting"}
		}
		return Observation{State: "unknown"}
	}
	got := q.quiet(t, q.a, quietFor("devbox", time.Hour)).Running
	if len(got) != 2 || got[0].Name != "demo-"+q.tasks[0].ID || got[0].State != "waiting" || got[1].State != "running" || got[1].Since.IsZero() {
		t.Fatalf("running on devbox: %+v", got)
	}
	var rows []map[string]any
	if err := json.Unmarshal([]byte(Encode(got)), &rows); err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if len(row) != 3 {
			t.Errorf("a session's row says more than its name, state and start: %v", row)
		}
	}
	for _, task := range q.tasks[:2] {
		call(t, q.Service, op, Request{Op: "task-stop", ID: task.ID})
	}
	// None running is said, not left out.
	if show := q.quiet(t, q.a, Request{Op: OpHostQuietShow, ID: "devbox"}); !strings.Contains(Encode(show), `"running":[]`) {
		t.Errorf("a quiet host: %s", Encode(show))
	}
}

func TestStatusShowsAQuietHoldOnlyWhileItIsInForce(t *testing.T) {
	t.Parallel()
	q := quietOn(t)
	q.StatusPass = func() StatusPass { return StatusPass{Fleet: q.Hosts()} }
	shown := func() (n int) {
		t.Helper()
		for _, h := range call(t, q.Service, op, Request{Op: "host-status"}).Fleet.Hosts {
			if h.Quiet != nil && h.Name == "devbox" {
				n++
			}
		}
		for _, h := range call(t, q.Service, op, Request{Op: OpStatus}).Status.Hosts {
			if h.Quiet != nil && h.Name == "devbox" {
				n++
			}
		}
		return n
	}
	q.quiet(t, q.a, quietFor("devbox", time.Hour))
	if shown() != 2 {
		t.Error("host status and the status report do not both show the hold")
	}
	*q.clock = q.clock.Add(time.Hour)
	if shown() != 0 {
		t.Error("an ended hold is still shown")
	}
}

// Neither a session's own move nor recovery sends a task to a held host.
func TestNothingMovesToAQuietHost(t *testing.T) {
	t.Parallel()
	q := quietOn(t)
	q.quiet(t, q.a, quietFor("devbox", time.Hour))
	storeWrite(t, q.Service, func(tx *Tx) {
		if why := landing(tx, q.Hosts(), "devbox", Attempt{APIKeyName: "k"}, *q.clock); why != "its host is held quiet until 10:00 UTC" {
			t.Errorf("landing: %q", why)
		}
		if why := landing(tx, q.Hosts(), "devbox", Attempt{APIKeyName: "k"}, q.clock.Add(time.Hour)); why != "" {
			t.Errorf("landing after the end: %q", why)
		}
	})
}

// Other initiatives' sessions may build on the host too, so the reply shows
// them, apart from those that end; the asker's own is no news to it.
func TestAQuietHoldListsOtherInitiativesSessionsApart(t *testing.T) {
	t.Parallel()
	q := quietOn(t)
	other, away := newInitiative(t, q.Service, q.tasks[0].Repo), newInitiative(t, q.Service, q.tasks[0].Repo)
	openSession(t, q.Service, other)
	call(t, q.Service, op, Request{Op: "edit", ID: away.ID, Version: away.Version, Set: []string{"host"}, Item: Item{Host: "spare"}})
	call(t, q.Service, op, Request{Op: OpSessionOpen, ID: away.ID})
	reserveOn(t, q.Service, away, "spare")
	q.Sight = func(string) Sight { return Sight{State: "working", Dir: "/secret"} }
	got := q.quiet(t, q.a, quietFor("devbox", time.Hour))
	if len(got.Running) != 2 || len(got.Kept) != 1 || got.Kept[0].Name != "demo-goal-"+other.ID || got.Kept[0].State != "working" || strings.Contains(Encode(got), "secret") {
		t.Errorf("the sessions on devbox: %s", Encode(got))
	}
	if got := q.quiet(t, op, Request{Op: OpHostQuietShow, ID: "devbox"}); len(got.Kept) != 2 {
		t.Errorf("the operator sees %+v", got.Kept)
	}
}

func TestMovingToAQuietHostDoesNotNameAnotherRepository(t *testing.T) {
	t.Parallel()
	s, _, task, worker := selfMovable(t)
	repo, _ := repoPlan2(t, s)
	other, _ := openSession(t, s, newInitiative(t, s, repo))
	hold := call(t, s, other, quietFor("mac", time.Hour)).Host.Quiet
	r := moveSelf(task.ID, "mac")
	r.Key = Secret()
	if _, err := s.Execute(worker, r); err == nil || !strings.Contains(err.Error(), hold.WaitText()) || strings.Contains(err.Error(), hold.By) {
		t.Errorf("move to a quiet host: %v", err)
	}
}
