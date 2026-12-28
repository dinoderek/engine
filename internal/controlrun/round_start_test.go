package controlrun

import (
	"errors"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/session"
)

// neverOpened is a session loop whose initiative never had a session.
func neverOpened(t *testing.T) *roundLoop {
	t.Helper()
	return &roundLoop{keptLoop: newKeptLoop(t)}
}

// opensOne is a session, one however many passes run, that starts the round.
func (k *roundLoop) opensOne(what string) {
	k.t.Helper()
	before := len(k.dev.opened)
	k.pass()
	k.attempt = k.shown().Attempt
	k.wantTyped(what, "round 1 of "+k.in.ID+" is due")
	k.wantTyped(what + ", once")
	if v := k.shown(); !v.Open || len(k.dev.opened) != before+1 || k.dev.opened[before].Resume {
		k.t.Errorf("%s: %+v, opened %+v", what, v, k.dev.opened)
	}
	if r := k.round(); r.Step != control.RoundBegun || r.Attempt != k.attempt {
		k.t.Errorf("%s: the round: %+v", what, r)
	}
}

func TestADueRoundOpensASessionWhereThereIsNone(t *testing.T) {
	t.Parallel()
	t.Run("never opened", func(t *testing.T) {
		t.Parallel()
		k := neverOpened(t)
		k.pass()
		if len(k.dev.opened) != 0 {
			t.Fatalf("opened with no round due: %+v", k.dev.opened)
		}
		k.end()
		k.opensOne("never opened")
	})
	t.Run("closed", func(t *testing.T) {
		t.Parallel()
		k := neverOpened(t)
		k.open()
		k.now = k.now.Add(time.Hour)
		k.do(control.Request{Op: control.OpSessionClose})
		k.pass()
		k.end()
		k.opensOne("closed before it was due")
		// They close it with the round due: this round opens no other.
		k.now = k.now.Add(time.Hour)
		k.do(control.Request{Op: control.OpSessionClose})
		k.pass()
		if v := k.shown(); v.Open {
			t.Errorf("opened over the operator's close: %+v", v)
		}
		k.end()
		k.now = k.now.Add(time.Minute)
		k.pass()
		if v := k.shown(); !v.Open || v.Attempt == k.attempt {
			t.Errorf("another plan ended, yet %+v", v)
		}
		// So does the operator's ask, also for a re-evaluation it is already.
		for range 2 {
			k.do(control.Request{Op: control.OpSessionClose})
			k.pass()
			k.do(control.Request{Op: control.OpRound, Round: &control.RoundRequest{Kind: control.RoundReview}})
			k.now = k.now.Add(time.Minute)
			k.pass()
			if v := k.shown(); !v.Open {
				t.Errorf("they asked, yet %+v", v)
			}
		}
	})
	t.Run("open", func(t *testing.T) {
		t.Parallel()
		k := newRoundLoop(t)
		k.pass()
		if len(k.dev.opened) != 1 {
			t.Errorf("opened beside an open one: %+v", k.dev.opened)
		}
	})
}

// A session whose conversations kept ending is the operator's to open, also
// once they have closed it.
func TestADueRoundWaitsForASessionEngineGaveUp(t *testing.T) {
	t.Parallel()
	k := newRoundLoop(t)
	k.kill(k.dev, 0)
	if err := k.c.Service.HaltSession(k.attempt, "it ended three times", nil); err != nil {
		t.Fatal(err)
	}
	k.pass()
	k.do(control.Request{Op: control.OpSessionClose})
	k.end()
	k.pass()
	if v := k.shown(); v.Open || len(k.dev.opened) != 1 {
		t.Fatalf("opened though given up: %+v", v)
	}
	k.do(control.Request{Op: control.OpSessionOpen})
	k.opensOne("the operator opened it")
}

func TestAClosedInitiativeOrARoundCalledOffOpensNone(t *testing.T) {
	t.Parallel()
	k := neverOpened(t)
	k.end()
	execute(t, k.c.Service, control.Request{Op: control.OpClose, ID: k.in.ID, Change: &control.InitiativeChange{Yes: true}})
	k.pass()
	if len(k.dev.opened) != 0 {
		t.Errorf("a closed initiative opened %+v", k.dev.opened)
	}

	// The plan is back before the host could be reached.
	k = neverOpened(t)
	plan := k.end()
	k.dev.set(func() { k.dev.refuse = &hostops.RefusedError{Reason: "it is full"} })
	k.pass()
	if v := k.shown(); !v.Open {
		t.Fatalf("the round asked for no session: %+v", v)
	}
	execute(t, k.c.Service, control.Request{Op: "reopen", ID: plan})
	k.dev.set(func() { k.dev.refuse = nil })
	k.now = k.now.Add(time.Hour)
	k.pass()
	if v := k.shown(); v.Open || len(k.dev.opened) != 0 {
		t.Errorf("the round is called off, yet %+v, opened %+v", v, k.dev.opened)
	}
}

func TestARestartGoesOnInANewConversation(t *testing.T) {
	t.Parallel()
	k := &roundLoop{keptLoop: newKeptLoop(t)}
	k.attempt = k.open()
	k.now = k.now.Add(24 * time.Hour)
	k.as(control.Request{Op: "pane-input", Body: "Start afresh, please"}) // they are here
	k.do(control.Request{Op: control.OpSessionRestart})
	k.wantTyped("asked", "the operator wants a new conversation for "+k.in.ID)
	k.do(control.Request{Op: "say", Body: "How is it going?"})
	k.saved()
	k.wantTyped("saved", "/clear")
	k.wantTyped("a comment waits for the new one")
	k.report(func(r *hostops.SessionReport) { r.Conversation = "c-new" })
	k.wantTyped("cleared", "engine initiative load "+k.in.ID)
	k.wantTyped("then the comment", "left a comment")
	if v := k.shown(); v.Restart != nil || v.Attempt != k.attempt || len(k.dev.opened) != 1 {
		t.Errorf("restarted: %+v", v)
	}
	// A round due right after it has nothing to save.
	k.now = k.now.Add(2 * time.Hour)
	k.do(control.Request{Op: control.OpSessionRestart})
	k.wantTyped("again", "a new conversation")
	k.now = k.now.Add(31 * time.Minute)
	k.wantTyped("it never saved")
	k.wantTyped("nothing is cleared")
	k.wantTold("a restart that never saved", "may not be the operator's", "keeps its conversation")
	if v := k.shown(); v.Restart != nil {
		t.Errorf("given up: %+v", v)
	}
}

// A plan that ends while the session restarts starts its round in the new
// conversation, which has nothing to save.
func TestARoundThatFallsDueInARestartFollowsIt(t *testing.T) {
	t.Parallel()
	k := &roundLoop{keptLoop: newKeptLoop(t)}
	k.attempt = k.open()
	k.now = k.now.Add(24 * time.Hour)
	k.do(control.Request{Op: control.OpSessionRestart})
	k.wantTyped("asked", "a new conversation")
	k.end()
	k.wantTyped("the restart goes first")
	k.saved()
	k.wantTyped("saved", "/clear")
	k.now = k.now.Add(time.Minute)
	k.report(func(r *hostops.SessionReport) { r.Conversation = "c-new" })
	k.wantTyped("the new conversation is told what it is", "to start again from the brief")
	k.wantTyped("then of the round", "round 1 of")
}

// The operator speaks after the loop read what to do, and before it does it:
// nothing is cleared, for a round or a restart.
func TestWhatTheOperatorJustSaidIsNotCleared(t *testing.T) {
	t.Parallel()
	for name, due := range map[string]func(*roundLoop){
		"a round":   func(k *roundLoop) { k.end() },
		"a restart": func(k *roundLoop) { k.do(control.Request{Op: control.OpSessionRestart}) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			k := neverOpened(t)
			k.attempt = k.open()
			k.now = k.now.Add(24 * time.Hour)
			due(k)
			k.wantTyped("due", "engine initiative saved")
			k.saved()
			answers := make(chan struct{})
			k.dev.set(func() { k.dev.blocks = answers })
			if err := k.Pass(); err != nil {
				t.Fatal(err)
			}
			k.dev.waitRead()
			k.as(control.Request{Op: "pane-input", Body: "One more thing"})
			k.dev.set(func() { k.dev.blocks = nil })
			close(answers)
			k.Settle()
			if got := k.typedNow(); len(got) != 0 {
				t.Errorf("typed %q over what they said", got)
			}
		})
	}
}

// What the operator says after the save is saved too, however long ago it was
// once the session is idle again, or its host answers.
func TestWhatIsSaidAfterTheSaveIsSavedFirst(t *testing.T) {
	t.Parallel()
	for name, away := range map[string]func(*roundLoop){
		// The second ask is typed, and its answer lost: the save it led to counts.
		"a lost answer": func(k *roundLoop) {
			k.now = k.now.Add(70 * time.Minute)
			k.dev.set(func() { k.dev.loseTyped = true })
		},
		"a long turn": func(k *roundLoop) {
			k.report(func(r *hostops.SessionReport) { r.State = session.StateWorking })
			k.wantTyped("working")
			k.now = k.now.Add(70 * time.Minute)
			k.report(func(r *hostops.SessionReport) { r.State = session.StateWaiting })
		},
		"a host out of reach": func(k *roundLoop) {
			k.dev.set(func() { k.dev.err = errors.New("no route") })
			k.wantTyped("unreachable")
			k.now = k.now.Add(70 * time.Minute)
			k.dev.set(func() { k.dev.err = nil })
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			k := newRoundLoop(t)
			k.wantTyped("due", "engine initiative saved")
			k.saved()
			k.as(control.Request{Op: "pane-input", Body: "/engine plan the cache"})
			away(k)
			k.wantTyped("it saves again", "engine initiative saved")
			k.now = k.now.Add(time.Minute)
			k.saved()
			k.wantTyped("then it is cleared", "/clear")
		})
	}
}
