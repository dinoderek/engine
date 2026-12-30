package control

import (
	"cmp"
	"slices"
	"strings"
	"testing"
	"time"
)

// assistWorld is stuckWorld where recovery gave up on t3, with a clock.
func assistWorld(t *testing.T) (Service, *time.Time) {
	t.Helper()
	s, now := service(t), stuckAt.Add(time.Hour)
	s.Now = func() time.Time { return now }
	mutate(t, s, func(tx *Tx) {
		stuckWorld(tx)
		repo := tx.item("r1")
		repo.Remote = "ssh://example.test/demo"
		tx.PutItem(repo)
		escalated(tx)
	})
	return s, &now
}

func mutate(t *testing.T, s Service, change func(*Tx)) {
	t.Helper()
	if err := s.Store.Write(bg, func(tx *Tx) error { change(tx); return tx.Err() }); err != nil {
		t.Fatal(err)
	}
}

func settleI1(tx *Tx) {
	for _, inc := range tx.OpenIncidents() {
		inc.Closed = stuckAt
		tx.PutIncident(inc)
	}
}

const t3Stuck = "t3/recovery"

func startAssist(t *testing.T, s Service, id, generation string) AssistView {
	t.Helper()
	return *call(t, s, op, Request{Op: OpAssistStart, Assist: &AssistRequest{Intervention: id, Generation: generation}}).Assist
}

func assistOf(t *testing.T, s Service, id string) AssistView {
	t.Helper()
	for _, a := range call(t, s, op, Request{Op: OpAssists}).Assists.Assists {
		if a.ID == id {
			return a
		}
	}
	t.Fatalf("no helper %s", id)
	return AssistView{}
}

// ok fails the test on a store error.
func ok(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

var onDevbox = AssistPlace{Host: "devbox", Harness: "h", Conversation: "c", Kickoff: "k", Seen: stuckAt.Add(time.Hour)}

// openedAssist is a helper of t3 whose window is open on devbox.
func openedAssist(t *testing.T, s Service) AssistView {
	t.Helper()
	a := startAssist(t, s, t3Stuck, "")
	if _, err := s.BeginAssist(a.ID, onDevbox); err != nil {
		t.Fatal(err)
	}
	ok(t, s.SawAssist(a.ID, AssistSight{Window: "@1", Dir: "/w/h", Unknown: true}))
	return assistOf(t, s, a.ID)
}

// refuseAssist has o's host refuse it, for good if config; gone is whether the
// host is given up.
func refuseAssist(t *testing.T, s Service, o AssistOpening, config bool) (gone bool) {
	t.Helper()
	gone, err := s.AssistRefused(o, "signed out", config)
	ok(t, err)
	return gone
}

func TestAnInterventionHasOneHelper(t *testing.T) {
	t.Parallel()
	s, _ := assistWorld(t)
	kicks := 0
	s.SessionChanged = func() { kicks++ }
	ok(t, s.SawInterventions())
	list := call(t, s, op, Request{Op: OpAssists}).Assists
	if len(list.Interventions) != 1 || len(list.Assists) != 0 {
		t.Fatalf("what stands: %+v", list)
	}
	iv := list.Interventions[0]
	if iv.ID != t3Stuck || iv.Generation == "" || iv.Item != "t3" || iv.Repo != "r1" || iv.Host != "devbox" {
		t.Errorf("the intervention: %+v", iv)
	}
	a := startAssist(t, s, iv.ID, iv.Generation)
	if a.State != AssistWaiting || a.Affected != "devbox" || a.Item != "t3" {
		t.Errorf("the helper: %+v", a)
	}
	if again := startAssist(t, s, iv.ID, ""); again.ID != a.ID {
		t.Errorf("another request opened %s beside %s", again.ID, a.ID)
	}
	if kicks != 2 {
		t.Errorf("the loop was kicked %d times", kicks)
	}
	err := s.Store.Write(bg, func(tx *Tx) error {
		tx.putAssist(Assist{ID: "h99", Generation: iv.Generation})
		return tx.Err()
	})
	if err == nil {
		t.Error("the store took a second open helper of one generation")
	}
}

func TestAHelperIsOnlyTheOperatorsToRunAndNeedsAStandingProblem(t *testing.T) {
	t.Parallel()
	s, _ := assistWorld(t)
	for _, a := range []Actor{{Name: "a4", Role: "worker", Attempt: "a4"}, coordinatorActor} {
		reject(t, s, a, Request{Op: OpAssistStart, Assist: &AssistRequest{Intervention: t3Stuck}}, 403)
		reject(t, s, a, Request{Op: OpAssists}, 403)
	}
	for _, r := range []Request{
		{Op: OpAssistStart}, {Op: OpAssistClose}, {Op: OpAssistClose, Assist: &AssistRequest{Intervention: t3Stuck}},
		{Op: OpAssistStart, Assist: &AssistRequest{ID: "h1", Intervention: t3Stuck}}, {Op: "summary", Assist: &AssistRequest{ID: "h1"}},
	} {
		reject(t, s, op, r, 400)
	}
	reject(t, s, op, Request{Op: OpAssistClose, Assist: &AssistRequest{ID: "h1"}}, 404)
	reject(t, s, op, Request{Op: OpAssistStart, Assist: &AssistRequest{Intervention: "t5/blocked"}}, 409)
	mutate(t, s, func(tx *Tx) { change(tx.PutItem, tx.item("r1"), func(r *Item) { r.Remote = "" }) })
	reject(t, s, op, Request{Op: OpAssistStart, Assist: &AssistRequest{Intervention: t3Stuck}}, 409)
}

// An incident that takes over from another between two looks is a problem anew,
// and one that joins it is not.
func TestAnotherIncidentIsAnotherProblem(t *testing.T) {
	t.Parallel()
	s, _ := assistWorld(t)
	first := startAssist(t, s, t3Stuck, "")
	joins := func(id string) func(tx *Tx) {
		return func(tx *Tx) {
			tx.PutIncident(Incident{ID: id, IncidentKey: IncidentKey{Class: "session", Cause: "idle-" + id, Target: "t3"}, Escalated: stuckAt, Escalation: "again"})
		}
	}
	ends := func(tx *Tx, id string) {
		for _, inc := range tx.OpenIncidents() {
			if inc.ID == id {
				inc.Closed = stuckAt
				tx.PutIncident(inc)
			}
		}
	}
	mutate(t, s, joins("i2"))
	ok(t, s.SawInterventions())
	mutate(t, s, func(tx *Tx) { ends(tx, "i1") })
	ok(t, s.SawInterventions())
	if same := startAssist(t, s, t3Stuck, first.Generation); same.ID != first.ID || !same.Resolved.IsZero() {
		t.Errorf("while one of its incidents stands: %+v", same)
	}
	mutate(t, s, func(tx *Tx) {
		ends(tx, "i2")
		joins("i3")(tx)
	})
	reject(t, s, op, Request{Op: OpAssistStart, Assist: &AssistRequest{Intervention: t3Stuck, Generation: first.Generation}}, 409)
	ok(t, s.SawInterventions())
	if got := assistOf(t, s, first.ID); got.State != AssistClosed {
		t.Errorf("the helper that waited for the first: %+v", got)
	}
	if next := startAssist(t, s, t3Stuck, ""); next.Generation == first.Generation {
		t.Errorf("the next has the generation of the first: %+v", next)
	}
}

// A problem that ends and comes back is another one: the request shown for the
// first starts nothing, and its helper is not the second's.
func TestAProblemThatComesBackIsAnother(t *testing.T) {
	t.Parallel()
	s, _ := assistWorld(t)
	first := openedAssist(t, s)
	mutate(t, s, settleI1)
	ok(t, s.SawInterventions())
	if got := assistOf(t, s, first.ID); got.State != AssistRunning || got.Resolved.IsZero() {
		t.Errorf("the helper of a problem that ended: %+v", got)
	}
	reject(t, s, op, Request{Op: OpAssistStart, Assist: &AssistRequest{Intervention: t3Stuck, Generation: first.Generation}}, 409)
	mutate(t, s, func(tx *Tx) {
		tx.PutIncident(Incident{ID: "i2", IncidentKey: IncidentKey{Class: "session", Cause: "idle", Target: "t3"}, Escalated: stuckAt, Escalation: "again"})
	})
	reject(t, s, op, Request{Op: OpAssistStart, Assist: &AssistRequest{Intervention: t3Stuck, Generation: first.Generation}}, 409)
	if second := startAssist(t, s, t3Stuck, ""); second.ID == first.ID || second.Generation == first.Generation {
		t.Errorf("the second is the first: %+v", second)
	}
}

func TestAnEndedProblemOpensNothingMore(t *testing.T) {
	t.Parallel()
	s, now := assistWorld(t)
	waits := startAssist(t, s, t3Stuck, "")
	mutate(t, s, settleI1)
	if _, err := s.BeginAssist(waits.ID, onDevbox); err == nil {
		t.Error("a host was to be asked for a problem that ended")
	}
	if got := assistOf(t, s, waits.ID); got.State != AssistClosed || got.Why != assistOver {
		t.Errorf("the helper that waited: %+v", got)
	}
	// One that a host was asked for stays until that is settled.
	mutate(t, s, escalated)
	asked := startAssist(t, s, t3Stuck, "")
	o, err := s.BeginAssist(asked.ID, onDevbox)
	ok(t, err)
	mutate(t, s, settleI1)
	ok(t, s.SawInterventions())
	if got := assistOf(t, s, asked.ID); got.State != AssistStarting || got.Resolved.IsZero() {
		t.Errorf("the helper that was asked for: %+v", got)
	}
	if _, err := s.BeginAssist(asked.ID, AssistPlace{}); err == nil {
		t.Error("its host was to be asked again")
	}
	*now = now.Add(time.Minute)
	if !refuseAssist(t, s, o, false) {
		t.Error("its host was not given up")
	}
	if got := assistOf(t, s, asked.ID); got.State != AssistClosed {
		t.Errorf("once refused: %+v", got)
	}
}

func TestAHostIsAskedAgainForTheSame(t *testing.T) {
	t.Parallel()
	s, now := assistWorld(t)
	a := startAssist(t, s, t3Stuck, "")
	first, err := s.BeginAssist(a.ID, onDevbox)
	ok(t, err)
	*now = now.Add(time.Minute)
	other := onDevbox
	other.Host, other.Kickoff = "mac", "else"
	again, err := s.BeginAssist(a.ID, other)
	ok(t, err)
	if again.Assist.Request != first.Assist.Request || again.Assist.Host != "devbox" || again.Assist.Kickoff != "k" || !again.Asked.Equal(first.Assist.Asked) || again.Repo.ID != "r1" {
		t.Errorf("asked %+v, then %+v", first, again)
	}
	// The first may still open it, so its host is not given up yet.
	if refuseAssist(t, s, again, true) {
		t.Error("its host was given up")
	}
	if got := assistOf(t, s, a.ID); got.Host != "devbox" || !got.Pending || len(got.Skipped) != 0 || got.Waiting != "signed out" {
		t.Errorf("refused at once: %+v", got)
	}
	*now = now.Add(AssistSettle)
	ok(t, s.AssistUnopened(Assist{ID: a.ID, Request: "another"}, true, ""))
	if got := assistOf(t, s, a.ID); got.Host != "devbox" {
		t.Errorf("another opening was given up: %+v", got)
	}
	ok(t, s.AssistUnopened(again.Assist, true, ""))
	if got := assistOf(t, s, a.ID); got.Host != "" || got.State != AssistWaiting || len(got.Skipped) != 1 || got.Skipped[0] != (AssistSkip{Host: "devbox", Why: "signed out"}) {
		t.Errorf("once it is closed there: %+v", got)
	}
	next, err := s.BeginAssist(a.ID, other)
	if err != nil || next.Assist.Request == first.Assist.Request || !next.Asked.IsZero() {
		t.Errorf("the next host: %+v %v", next, err)
	}
}

func TestAHeldHostIsNotAsked(t *testing.T) {
	t.Parallel()
	for name, hold := range map[string]func(*Tx){
		"paused":  func(tx *Tx) { tx.PutHost("devbox", HostRecord{Paused: true}) },
		"quiet":   func(tx *Tx) { tx.PutHost("devbox", HostRecord{Quiet: &QuietHold{Until: stuckAt.Add(2 * time.Hour)}}) },
		"upgrade": func(tx *Tx) { tx.PutHost("devbox", HostRecord{Upgrade: &UpgradeHold{}}) },
		"just taken, not up yet": func(tx *Tx) {
			dispatchingT3(func(at *Attempt) { at.Started = onDevbox.Seen.Add(time.Second) })(tx)
		},
		"just taken": func(tx *Tx) {
			changeAttempt(tx, "a4", func(at *Attempt) { at.Started = onDevbox.Seen.Add(time.Second) })
		},
		"just woken": func(tx *Tx) {
			changeAttempt(tx, "a4", func(at *Attempt) { at.Woke = onDevbox.Seen.Add(time.Second) })
		},
		"its harness just taken elsewhere": func(tx *Tx) {
			changeAttempt(tx, "a4", func(at *Attempt) { at.Started, at.Host = onDevbox.Seen.Add(time.Second), "mac" })
		},
	} {
		s, _ := assistWorld(t)
		a := startAssist(t, s, t3Stuck, "")
		mutate(t, s, hold)
		if _, err := s.BeginAssist(a.ID, onDevbox); err == nil {
			t.Errorf("%s: it was asked", name)
		}
		if got := assistOf(t, s, a.ID); got.State != AssistWaiting {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

func TestAHelperHoldsItsSlotUntilItRests(t *testing.T) {
	t.Parallel()
	s, now := assistWorld(t)
	charged := func(want bool, what string) {
		t.Helper()
		n := 0
		mutate(t, s, func(tx *Tx) { n = len(tx.ChargedAssists(*now)) })
		if n == 1 != want {
			t.Errorf("%s: %d charged", what, n)
		}
	}
	a := startAssist(t, s, t3Stuck, "")
	charged(false, "with no host")
	_, err := s.BeginAssist(a.ID, onDevbox)
	ok(t, err)
	charged(true, "asked for")
	see := func(sight AssistSight) AssistView { ok(t, s.SawAssist(a.ID, sight)); return assistOf(t, s, a.ID) }
	see(AssistSight{Window: "@1", Resting: true, Active: now.Add(-time.Hour)})
	if got := see(AssistSight{Window: "@1", Resting: true}); !got.Idle.Equal(*now) {
		t.Errorf("idle since %s, before it opened", got.Idle)
	}
	*now = now.Add(AssistPark)
	charged(false, "idle")
	see(AssistSight{Window: "@1", Unknown: true})
	charged(false, "unknown after it was idle")
	if got := see(AssistSight{Window: "@1", Resting: true, Active: now.Add(-time.Minute)}); !got.Idle.Equal(now.Add(-time.Minute)) {
		t.Errorf("idle since %s, though it worked a minute ago", got.Idle)
	}
	charged(true, "worked meanwhile")
	if got := see(AssistSight{Window: "@1", Address: "https://apps.example/h"}); !got.Idle.IsZero() || got.Address == "" {
		t.Errorf("working: %+v", got)
	}
	if got := see(AssistSight{Window: "@1"}); got.Address == "" {
		t.Error("an address that one read misses is forgotten")
	}
	on := call(t, s, op, Request{Op: OpHostQuiet, ID: "devbox", QuietSeconds: 60, Body: "measure"}).Host
	if on == nil || !slices.ContainsFunc(on.Kept, func(h HostSession) bool { return h.Name == "assist-"+a.ID && h.State == "working" }) {
		t.Errorf("a quiet hold does not show it: %+v", on)
	}
}

func TestAClosedHelperIsReplacedByAnother(t *testing.T) {
	t.Parallel()
	s, now := assistWorld(t)
	shut := func(id string) AssistView {
		return *call(t, s, op, Request{Op: OpAssistClose, Assist: &AssistRequest{ID: id}}).Assist
	}
	waits := startAssist(t, s, t3Stuck, "")
	if got := shut(waits.ID); got.State != AssistClosed {
		t.Errorf("closed before it was asked for: %+v", got)
	}
	a := openedAssist(t, s)
	if got := shut(a.ID); got.State != AssistClosing || got.Why == "" || got.Kickoff != "" {
		t.Errorf("closing: %+v", got)
	}
	if next := startAssist(t, s, t3Stuck, ""); next.ID == a.ID {
		t.Error("a start found the one that closes")
	}
	ok(t, s.AssistClosed(a.ID, "uncommitted changes: 2"))
	ok(t, s.SawAssist(a.ID, AssistSight{Window: "@9"}))
	if got := shut(a.ID); got.State != AssistClosed || got.Left != "uncommitted changes: 2" || got.Window != "@1" {
		t.Errorf("closed: %+v", got)
	}
	if told := helperNotices(t, s, "t3"); len(told) != 1 || !strings.Contains(told[0], "/w/h holds uncommitted changes: 2") {
		t.Errorf("told %q", told)
	}
	*now = now.Add(assistRetention + time.Hour)
	mutate(t, s, func(tx *Tx) { settleI1(tx); escalated(tx) })
	ok(t, s.SawInterventions())
	mutate(t, s, func(tx *Tx) { settleI1(tx) })
	ok(t, s.SawInterventions())
	mutate(t, s, escalated)
	startAssist(t, s, t3Stuck, "")
	for _, v := range call(t, s, op, Request{Op: OpAssists}).Assists.Assists {
		if v.ID == a.ID {
			t.Error("its record outlived its retention")
		}
	}
}

func TestAFailedHelperSaysWhyAndMayBeAskedForAgain(t *testing.T) {
	t.Parallel()
	s, _ := assistWorld(t)
	a := startAssist(t, s, t3Stuck, "")
	ok(t, s.AssistWaits(a.ID, "no slot"))
	ok(t, s.SkipAssistHost(a.ID, "mac", "it is old"))
	ok(t, s.SkipAssistHost(a.ID, "mac", "it is old"))
	if got := assistOf(t, s, a.ID); got.Waiting != "no slot" || len(got.Skipped) != 1 {
		t.Errorf("waiting: %+v", got)
	}
	ok(t, s.FailAssist(a.ID, "no host can"))
	if got := assistOf(t, s, a.ID); got.State != AssistFailed || got.Why != "no host can" {
		t.Errorf("failed: %+v", got)
	}
	if startAssist(t, s, t3Stuck, "").ID == a.ID {
		t.Error("a start found the one that failed")
	}
}

func TestIdleWorkIsToldOnce(t *testing.T) {
	t.Parallel()
	s, _ := assistWorld(t)
	a := openedAssist(t, s)
	for _, holds := range []string{"uncommitted changes: 1", "uncommitted changes: 1", "uncommitted changes: 2"} {
		ok(t, s.KeepAssist(a.ID, holds))
	}
	if told := helperNotices(t, s, "t3"); len(told) != 2 {
		t.Errorf("told %q", told)
	}
}

// Work that is deleted needs no one: its helper opens no more.
func TestDeletedWorkGetsNoHelper(t *testing.T) {
	t.Parallel()
	s, _ := assistWorld(t)
	a := startAssist(t, s, t3Stuck, "")
	mutate(t, s, func(tx *Tx) { changeAttempt(tx, "a4", func(at *Attempt) { at.State = "ended" }) })
	call(t, s, op, Request{Op: "delete", IDs: []string{"p2"}})
	ok(t, s.SawInterventions())
	if got := assistOf(t, s, a.ID); got.State != AssistClosed || got.Name != "" || got.Item != "" {
		t.Errorf("the helper of deleted work: %+v", got)
	}
	reject(t, s, op, Request{Op: OpAssistStart, Assist: &AssistRequest{Intervention: t3Stuck}}, 409)
}

// The host whose repair ends a problem is the one it is about.
func TestAProblemIsAboutTheHostToRepair(t *testing.T) {
	t.Parallel()
	for way, want := range map[string]string{"refused/mac/h": "mac", "signed-out/mac/h": "mac", "unready/mac": "mac", "slots": "", "capability/gpu": ""} {
		if got := (Stuck{causes: []stuckCause{{}, {ways: []string{way}}}}).host(); got != want {
			t.Errorf("%s: %q, want %q", way, got, want)
		}
	}
}

// Questions and hosts that recovery gave up on need the operator too.
func TestWhatStands(t *testing.T) {
	t.Parallel()
	s, _ := assistWorld(t)
	mutate(t, s, func(tx *Tx) {
		settleI1(tx)
		tx.PutIncident(Incident{ID: "i7", IncidentKey: IncidentKey{Class: "host", Cause: "unreachable", Host: "devbox"}, Escalated: stuckAt, Escalation: "it never answered"})
		tx.PutIncident(Incident{ID: "i8", IncidentKey: IncidentKey{Class: "host", Cause: "unreachable", Host: "mac"}})
	})
	call(t, s, Actor{Name: "a4", Role: "worker", Attempt: "a4"}, Request{Op: "ask", ID: "t3", Body: "Which one?"})
	got := map[string]Intervention{}
	for _, iv := range call(t, s, op, Request{Op: OpAssists}).Assists.Interventions {
		got[cmp.Or(iv.Item, "host")+"/"+iv.Reason] = iv
	}
	if q := got["t3/"+StuckQuestion]; q.Host != "devbox" || !strings.Contains(q.Text, "Which one?") {
		t.Errorf("the question: %+v", q)
	}
	if h := got["host/"+StuckRecovery]; h.ID != "incident/i7" || h.Host != "devbox" || h.Repo != "r1" || !strings.Contains(h.Text, "it never answered") {
		t.Errorf("the host: %+v", h)
	}
	if n := len(got); n < 2 {
		t.Errorf("what stands: %+v", got)
	}
}

func helperNotices(t *testing.T, s Service, item string) []string {
	t.Helper()
	var out []string
	mutate(t, s, func(tx *Tx) {
		for u := range tx.UpdatesAfter(0, "") {
			if u.Item == item && u.Recipient == "operator" && u.Notice == NoticeCleanup {
				out = append(out, u.Body)
			}
		}
	})
	return out
}
