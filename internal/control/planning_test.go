package control

import (
	"encoding/hex"
	"testing"
	"time"
)

func startPlanning(t *testing.T, s Service, by Actor, in, p Item) Actor {
	t.Helper()
	call(t, s, by, Request{Op: OpPlanningOpen, ID: p.ID})
	if err := s.ReserveSession(p.ID, "devbox", "devbox", "claude", "second"); err != nil {
		t.Fatal(err)
	}
	for _, k := range show(t, s, op, in.ID).Planning {
		if k.Plan != p.ID {
			continue
		}
		o, err := s.BeginOpening(k.Attempt, false, 0, false)
		if err != nil {
			t.Fatal(err)
		}
		a, err := s.Authenticate(o.Credential, "other")
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	t.Fatal("missing planning session")
	return Actor{}
}

func TestPlanningApprovalUsesOnlyThisWindow(t *testing.T) {
	t.Parallel()
	c := newRoundCase(t)
	p := newIdea(t, c.s, c.in, "First")
	a := startPlanning(t, c.s, c.a, c.in, p)
	reject(t, c.s, op, Request{Op: OpPlanningOpen, ID: p.ID}, 409)
	if err := c.s.SessionOpened(a.Attempt, "@2", hex.EncodeToString(c.key[32:])); err != nil {
		t.Fatal(err)
	}
	c.pass(time.Minute)
	say := func() { call(t, c.s, a, entered(c.key, a.Attempt, goAhead, *c.now, *c.now)) }
	say()
	c.pass(time.Minute)
	call(t, c.s, a, Request{Op: "create", Item: Item{Kind: "task", Repo: c.repo.ID, Plan: p.ID, Title: "Card", Body: "Build it"}})
	c.pass(time.Minute)
	c.say(goAhead, *c.now)
	reject(t, c.s, a, quoting(p.ID, goAhead), 409)
	say()
	if err := c.s.SessionAlive(a.Attempt, "@2", "third", false); err != nil {
		t.Fatal(err)
	}
	reject(t, c.s, a, quoting(p.ID, goAhead), 409)
	c.pass(time.Minute)
	say()
	if out := call(t, c.s, a, quoting(p.ID, goAhead)); !out.Item.Coordinating || out.Updates[0].Quote.Attempt != a.Attempt {
		t.Fatalf("approval: %+v", out)
	}
	reject(t, c.s, a, quoting(p.ID, goAhead), 403)
	call(t, c.s, a, Request{Op: OpFinding, ID: c.in.ID, Body: "Keep this"})
	closeReq := Request{Op: OpPlanningClose, Key: Secret()}
	for range 2 {
		if out := call(t, c.s, a, closeReq); out.Attempt.State != "ended" {
			t.Fatal(out)
		}
	}
	reject(t, c.s, a, Request{Op: OpLoad, ID: c.in.ID}, 403)
	if v := show(t, c.s, c.a, c.in.ID); len(v.Planning) != 0 || v.Kept.Attempt != c.a.Attempt {
		t.Fatal(v)
	}
}

func TestPlanningScopeAndLifetime(t *testing.T) {
	t.Parallel()
	c := newRoundCase(t)
	other := newInitiative(t, c.s, c.repo.ID)
	foreign := newIdea(t, c.s, other, "Elsewhere")
	across := startPlanning(t, c.s, c.a, other, foreign)
	call(t, c.s, c.a, Request{Op: OpPlanningClose, ID: foreign.ID})
	reject(t, c.s, across, Request{Op: OpLoad, ID: other.ID}, 403)
	unlinked := call(t, c.s, op, Request{Op: "create", Item: Item{Kind: "plan", Title: "Loose", Repo: c.repo.ID}}).Item
	reject(t, c.s, op, Request{Op: OpPlanningOpen, ID: unlinked.ID}, 403)
	p := newIdea(t, c.s, c.in, "First")
	a := startPlanning(t, c.s, op, c.in, p)
	reject(t, c.s, a, Request{Op: OpRoundSaved, ID: c.in.ID}, 403)
	if err := c.s.Store.Read(bg, func(tx *Tx) error { storeListsLeaveOut(t, tx, c.in, a.Attempt); return tx.Err() }); err != nil {
		t.Fatal(err)
	}
	call(t, c.s, op, Request{Op: OpPlanningClose, ID: p.ID})
	if got := itemOf(t, c.s, p.ID); got.State != "prepare" || !got.Initiative.Idea {
		t.Fatal(got)
	}
	a = startPlanning(t, c.s, c.a, c.in, p)
	c.drop(p.ID)
	reject(t, c.s, op, Request{Op: OpPlanningOpen, ID: p.ID}, 409)
	reject(t, c.s, a, Request{Op: OpLoad, ID: c.in.ID}, 403)
	if v := show(t, c.s, c.a, c.in.ID); len(v.Planning) != 0 || v.Kept.Attempt != c.a.Attempt {
		t.Fatal(v)
	}
}

func TestPlanningHoldBelongsToItsWindow(t *testing.T) {
	t.Parallel()
	q := quietOn(t)
	p := newIdea(t, q.Service, q.in, "Timing")
	a := startPlanning(t, q.Service, op, q.in, p)
	h := q.quiet(t, a, quietFor("devbox", time.Hour))
	if h.Quiet.Planning != p.ID || len(h.Kept) != 1 {
		t.Fatal(h)
	}
	reject(t, q.Service, q.a, Request{Op: OpHostQuietEnd, ID: "devbox"}, 403)
	call(t, q.Service, op, Request{Op: OpSessionClose, ID: q.in.ID})
	if h := q.quiet(t, a, Request{Op: OpHostQuietShow, ID: "devbox"}); h.Quiet == nil {
		t.Fatal(h)
	}
	call(t, q.Service, a, Request{Op: OpPlanningClose})
	if h := q.quiet(t, op, Request{Op: OpHostQuietShow, ID: "devbox"}); h.Quiet != nil {
		t.Fatal(h)
	}
}

func TestUpgradeKeepsLegacyAndPlanningSessions(t *testing.T) {
	t.Parallel()
	c := newRoundCase(t)
	p := newIdea(t, c.s, c.in, "First")
	a := startPlanning(t, c.s, c.a, c.in, p)
	if err := c.s.SessionOpened(a.Attempt, "@2", "key"); err != nil {
		t.Fatal(err)
	}
	if err := c.s.write(func(tx *Tx) error {
		// A main session stored without any planning fields.
		tx.exec("UPDATE initiative_sessions SET data=? WHERE initiative=?", `{"initiative":"`+c.in.ID+`","name":"legacy","open":true,"conversation":"original"}`, c.in.ID)
		return tx.Err()
	}); err != nil {
		t.Fatal(err)
	}
	call(t, c.s, op, Request{Op: "upgrade", State: UpgradeStart})
	call(t, c.s, op, Request{Op: "upgrade", State: UpgradeEnd})
	path := c.s.Store.path
	if err := c.s.Store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	c.s.Store = store
	v := show(t, c.s, a, c.in.ID)
	if !v.Kept.Opened() || v.Kept.Conversation != "original" || v.Kept.Attempt != c.a.Attempt || len(v.Planning) != 1 || !v.Planning[0].Opened() || v.Planning[0].Attempt != a.Attempt {
		t.Fatal(v)
	}
	call(t, c.s, op, Request{Op: "delete", ID: c.in.ID})
	reject(t, c.s, a, Request{Op: OpLoad, ID: c.in.ID}, 403)
	call(t, c.s, op, Request{Op: "restore", ID: c.in.ID})
	if v := show(t, c.s, op, c.in.ID); len(v.Planning) != 0 || v.Kept.Open {
		t.Fatal(v)
	}
}

func TestPlanningEndCannotBeUndoneByImmediateReopen(t *testing.T) {
	t.Parallel()
	q := quietOn(t)
	p := newPlanIn(t, q.Service, q.a, q.in, false)
	a := startPlanning(t, q.Service, q.a, q.in, p)
	q.quiet(t, a, quietFor("devbox", time.Hour))
	call(t, q.Service, op, overrideTo(p.ID, "done"))
	call(t, q.Service, op, overrideTo(p.ID, "prepare"))
	reject(t, q.Service, a, Request{Op: OpLoad, ID: q.in.ID}, 403)
	if v := show(t, q.Service, q.a, q.in.ID); len(v.Planning) != 0 || !v.Kept.Open {
		t.Fatal(v)
	}
	if h := q.quiet(t, op, Request{Op: OpHostQuietShow, ID: "devbox"}); h.Quiet != nil {
		t.Fatal(h)
	}
}

func TestAnySessionRestartsWhatAnotherStopped(t *testing.T) {
	t.Parallel()
	c := newRoundCase(t)
	p := c.plan()
	runPlan(t, c.s, p.ID)
	first := startPlanning(t, c.s, c.a, c.in, newIdea(t, c.s, c.in, "One"))
	second := startPlanning(t, c.s, c.a, c.in, newIdea(t, c.s, c.in, "Two"))
	for _, by := range []Actor{c.a, first, second} {
		call(t, c.s, by, Request{Op: "stop", ID: p.ID, Body: "Pause to measure"})
		other := first
		if by == first {
			other = second
		}
		if got := call(t, c.s, other, Request{Op: "run", ID: p.ID}).Item; !got.Coordinating || got.SessionStop != nil {
			t.Errorf("restarted: %+v", got)
		}
	}
}

func TestCloseReplyRetiresPlanningBeforeSavingReceipt(t *testing.T) {
	t.Parallel()
	c := newRoundCase(t)
	p := newIdea(t, c.s, c.in, "Later")
	a := startPlanning(t, c.s, c.a, c.in, p)
	r := closing(c.in.ID, true)
	r.Key = Secret()
	for range 2 {
		v := call(t, c.s, op, r).Initiative
		if len(v.Planning) != 0 || v.Kept.Open || v.Item.State != InitiativeClosed {
			t.Fatal(v)
		}
	}
	if v := show(t, c.s, op, c.in.ID); len(v.Planning) != 0 || v.Kept.Open {
		t.Fatal(v)
	}
	reject(t, c.s, a, Request{Op: OpLoad, ID: c.in.ID}, 403)
}
