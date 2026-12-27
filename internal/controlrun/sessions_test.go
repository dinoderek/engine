package controlrun

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/remote"
	"github.com/dinoderek/engine/internal/session"
)

// A killed window, a tmux server that started again and a server restart each
// resume the same conversation, in the same attempt.
func TestASessionIsResumedInItsConversation(t *testing.T) {
	t.Parallel()
	k := newKeptLoop(t)
	attempt := k.open()
	first := k.dev.opened[0]
	if first.Resume || first.Attempt != attempt || first.Name != "demo-goal-"+k.in.ID || first.From != "" || len(first.Conversation) != 36 ||
		!strings.Contains(first.Kickoff, "initiative "+first.Name+" mode") || strings.Contains(first.Kickoff, "lost") || first.URL != "http://control.test" {
		t.Errorf("the first opening: %+v", first)
	}
	if v := k.shown(); v.Sight.State != "unknown" { // no pass has read it since it opened
		t.Errorf("unread, it is %+v", v.Sight)
	}
	k.pass()
	if v := k.shown(); v.Sight.State != session.StateWaiting || v.Sight.Address != "https://apps.example/"+attempt || len(k.dev.opened) != 1 {
		t.Errorf("alive: %+v, opened %d times", v, len(k.dev.opened))
	}

	for i, how := range []string{"killed", "the server started again"} {
		k.kill(k.dev, time.Hour)
		if i == 1 {
			k.restart()
		}
		k.pass()
		again := k.dev.opened[len(k.dev.opened)-1]
		if len(k.dev.opened) != i+2 || !again.Resume || again.Attempt != attempt || again.Credential != first.Credential || again.Kickoff != "" || k.shown().Attempt != attempt {
			t.Errorf("%s: %+v", how, again)
		}
	}
	// Resumes an hour apart are no failure, however many.
	k.wantTold("three windows")
	var a control.Actor
	a, err := k.c.Service.Authenticate(first.Credential, "operator")
	if err != nil || a.Attempt != attempt {
		t.Errorf("its credential is %+v's: %v", a, err)
	}
}

func TestTwoShortResumesStartANewConversationOnce(t *testing.T) {
	t.Parallel()
	k := newKeptLoop(t)
	lost := k.open()
	for range 3 { // the conversation, then its two resumes
		k.kill(k.dev, time.Minute)
		k.pass()
	}
	v, last := k.shown(), k.dev.opened[len(k.dev.opened)-1]
	if v.Attempt == lost || len(k.dev.opened) != 4 || last.Resume || last.Conversation == k.dev.opened[0].Conversation || !strings.Contains(last.Kickoff, "conversation was lost") {
		t.Errorf("after two short resumes: %+v, opened %+v", v, last)
	}
	if c := k.dev.closed; len(c) != 1 || c[0].RemoveWorktree {
		t.Errorf("closed %+v", c)
	}
	k.wantTold("once", "lost its conversation")
	st, _ := snapshotOf(k.c.Service.Store)
	if at := st.Attempts[lost]; at.State == "running" {
		t.Errorf("the lost attempt: %+v", at)
	}

	// The new one lasts, so that a later loss gets another.
	k.kill(k.dev, time.Hour)
	k.pass()
	if k.shown().Attempt != v.Attempt {
		t.Error("a resume changed the attempt")
	}
	k.wantTold("still once", "lost its conversation")
}

// A conversation from the brief that keeps ending too is not followed by
// another, for ever: the operator is asked.
func TestASessionThatNeverHoldsStops(t *testing.T) {
	t.Parallel()
	k := newKeptLoop(t)
	k.dev.dies = true
	k.do(control.Request{Op: control.OpSessionOpen})
	for range 20 {
		k.now = k.now.Add(time.Minute)
		k.pass()
	}
	if n := len(k.dev.opened); n != 6 || !k.shown().Halted {
		t.Errorf("opened %d times, %+v", n, k.shown())
	}
	k.wantTold("it stops", "lost its conversation", "stays closed until you open it")
	k.dev.dies = false
	if at := k.open(); k.shown().Halted || k.dev.kept[k.shown().Name].Attempt != at {
		t.Errorf("opened by hand: %+v", k.shown())
	}
}

// What a host does not say changes nothing, and is asked again.
func TestAnUnansweredHostChangesNothing(t *testing.T) {
	t.Parallel()
	k := newKeptLoop(t)
	attempt := k.open()
	k.kill(k.dev, time.Hour)
	for _, err := range []error{&remote.UnreachableError{Host: "devbox"}, errors.New("something else")} {
		k.dev.set(func() { k.dev.err = err })
		k.now = k.now.Add(24 * time.Hour)
		k.pass()
		if v := k.shown(); v.Attempt != attempt || len(k.dev.opened) != 1 || !strings.Contains(v.Waiting, "cannot read devbox") || v.Sight.State != "unknown" {
			t.Errorf("%v: %+v", err, v)
		}
	}
	k.wantTold("no answer")

	k.dev.set(func() { k.dev.err = &remote.OutdatedError{Host: "devbox", Op: "session-read"} })
	k.pass()
	k.pass()
	k.wantTold("an old engine, once", "cannot keep it")

	k.dev.set(func() { k.dev.err = nil })
	execute(t, k.c.Service, control.Request{Op: "host-pause", ID: "devbox"})
	k.pass()
	if v := k.shown(); len(k.dev.opened) != 1 || !strings.Contains(v.Waiting, "paused") {
		t.Errorf("on a paused host: %+v", v)
	}
	execute(t, k.c.Service, control.Request{Op: "host-resume", ID: "devbox"})
	k.dev.set(func() { k.dev.kept[k.shown().Name].ResetsAt = k.now.Add(time.Hour).Unix() })
	k.pass()
	if v := k.shown(); len(k.dev.opened) != 1 || !strings.Contains(v.Waiting, "usage limit") {
		t.Errorf("at a limit: %+v", v)
	}
	k.now = k.now.Add(time.Hour)
	k.pass()
	if v := k.shown(); len(k.dev.opened) != 2 || !k.dev.opened[1].Resume || v.Waiting != "" || v.Attempt != attempt {
		t.Errorf("past the limit: %+v", v)
	}
}

func TestAnOpeningWhoseReplyWasLostIsNotDoubled(t *testing.T) {
	t.Parallel()
	k := newKeptLoop(t)
	k.dev.lose = true
	k.do(control.Request{Op: control.OpSessionOpen})
	k.pass()
	if v := k.shown(); !v.Pending || v.Waiting == "" {
		t.Fatalf("its reply was lost: %+v", v)
	}
	k.pass() // the host says it is alive
	v := k.shown()
	if v.Pending || v.Waiting != "" || v.Window != "@"+v.Attempt || len(k.dev.opened) != 1 {
		t.Errorf("adopted: %+v, opened %d times", v, len(k.dev.opened))
	}
	st, _ := snapshotOf(k.c.Service.Store)
	if at := attemptOf(t, k, v.Attempt); at.PaneKey != "key-"+at.ID || at.State != "running" {
		t.Errorf("the attempt: %+v of %d", at, len(st.Attempts))
	}
	// One that did not reach the host is asked for under the same request.
	k.kill(k.dev, time.Hour)
	k.dev.lose = true
	k.pass()
	k.dev.set(func() { k.dev.kept[v.Name].Alive = false })
	k.pass()
	if len(k.dev.opened) != 2 || k.shown().Pending {
		t.Errorf("opened %d times, %+v", len(k.dev.opened), k.shown())
	}
}

func attemptOf(t *testing.T, k *keptLoop, id string) (at control.Attempt) {
	t.Helper()
	inTx(t, k.c.Service.Store, func(tx *control.Tx) { at, _ = tx.Attempt(id) })
	return at
}

func TestARefusedOpeningIsToldOnceAndAskedAnew(t *testing.T) {
	t.Parallel()
	k := newKeptLoop(t)
	k.dev.refuse = &hostops.RefusedError{Reason: "the initiative role has no model"}
	k.do(control.Request{Op: control.OpSessionOpen})
	k.pass()
	k.pass()
	k.wantTold("refused twice", "refused to open")
	if v := k.shown(); v.Pending || v.Waiting != "the initiative role has no model" {
		t.Errorf("refused: %+v", v)
	}
	k.dev.refuse = nil
	k.pass()
	if v := k.shown(); v.Waiting != "" || len(k.dev.opened) != 1 || !strings.HasSuffix(k.dev.opened[0].Request, "/3") {
		t.Errorf("then opened: %+v, %+v", v, k.dev.opened)
	}
}

// An idle session is no one's business, however long: no notice, no stuck
// item, no slot, whether or not a plan runs beside it.
func TestAnIdleSessionIsLeftAlone(t *testing.T) {
	t.Parallel()
	for name, launched := range map[string]int{"alone": 0, "beside a running plan": 1} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			k := newKeptLoop(t)
			if launched == 0 {
				k.stopPlans()
			}
			attempt := k.open()
			for range 6 {
				k.now = k.now.Add(24 * time.Hour)
				pass(t, k.c)
				k.pass()
			}
			if len(k.dev.opened) != 1 || len(k.dev.closed) != 0 || k.shown().Attempt != attempt {
				t.Errorf("it was not left alone: %+v", k.shown())
			}
			k.wantTold("an idle session")
			if len(k.dev.launches) != launched {
				t.Errorf("%d tasks launched, want %d", len(k.dev.launches), launched)
			}
			k.wantUncounted(attempt)
		})
	}
}

// stopPlans stops every plan, so that no pass has work.
func (k *keptLoop) stopPlans() {
	k.t.Helper()
	var plans []control.Item
	inTx(k.t, k.c.Service.Store, func(tx *control.Tx) { plans = tx.ItemsByKindUnder("plan", "") })
	for _, p := range plans {
		if p.Coordinating {
			execute(k.t, k.c.Service, control.Request{Op: "stop", ID: p.ID})
		}
	}
}

// wantUncounted checks that no list the passes work from holds attempt.
func (k *keptLoop) wantUncounted(attempt string) {
	k.t.Helper()
	inTx(k.t, k.c.Service.Store, func(tx *control.Tx) {
		for _, s := range control.StuckItems(tx, k.now) {
			if s.Item == k.in.ID {
				k.t.Errorf("stuck: %+v", s)
			}
		}
		for what, attempts := range map[string][]control.Attempt{"active": tx.ActiveAttempts(), "unended": tx.UnendedAttempts(),
			"on the host": tx.AttemptsOnHost("devbox"), "all": tx.AttemptsFor(""), "listed": tx.SessionAttempts()} {
			if slices.ContainsFunc(attempts, func(at control.Attempt) bool { return at.ID == attempt }) {
				k.t.Errorf("the %s attempts hold the session's", what)
			}
		}
	})
}

func TestAnAttachKeepsACopyOnItsHost(t *testing.T) {
	t.Parallel()
	k := newKeptLoop(t)
	k.open()
	attach := func(conversation string) *control.SessionView {
		return k.do(control.Request{Op: control.OpSessionAttach, Session: &control.SessionSource{Conversation: conversation, Dir: "/work/app/", Host: "mac", Harness: "claude"}})
	}
	attach("theirs")
	k.pass()
	v := k.shown()
	if len(k.dev.closed) != 1 || !k.dev.closed[0].RemoveWorktree || len(k.dev.opened) != 1 || len(k.mac.opened) != 1 || len(v.Left) != 0 {
		t.Fatalf("closed %+v, opened %+v and %+v: %+v", k.dev.closed, k.dev.opened, k.mac.opened, v)
	}
	r := k.mac.opened[0]
	if r.From != "theirs" || r.Dir != "/work/app" || r.Conversation == "theirs" || r.Resume || !strings.Contains(r.Kickoff, "a copy") || v.Host != "mac" {
		t.Errorf("the copy: %+v", r)
	}
	// It stays, whatever the setting says.
	k.do(control.Request{Op: "edit", Set: []string{"host"}, Item: control.Item{Host: "devbox"}, Version: k.in.Version})
	k.do(control.Request{Op: control.OpSessionOpen})
	k.kill(k.mac, time.Hour)
	k.pass()
	if last := k.mac.opened[len(k.mac.opened)-1]; len(k.mac.opened) != 2 || !last.Resume || last.From != "" || len(k.dev.opened) != 1 {
		t.Errorf("resumed: %+v", last)
	}
	// Another replaces it, after its window closed.
	attach("other")
	k.pass()
	if last := k.mac.opened[len(k.mac.opened)-1]; len(k.mac.closed) != 1 || last.From != "other" || k.shown().Attempt == v.Attempt {
		t.Errorf("replaced: %+v, closed %+v", last, k.mac.closed)
	}
	// Its directory gone, a new conversation starts where the setting says.
	k.kill(k.mac, time.Hour)
	k.mac.set(func() { k.mac.kept[v.Name].DirGone = true })
	k.pass()
	if last := k.dev.opened[len(k.dev.opened)-1]; len(k.dev.opened) != 2 || last.From != "" || last.Dir != "" || k.shown().Source != nil {
		t.Errorf("from the brief: %+v, %+v", last, k.shown())
	}
	k.wantTold("its directory is gone", "lost its conversation")
}

func TestAChangedHostAppliesWhenTheSessionIsOpened(t *testing.T) {
	t.Parallel()
	k := newKeptLoop(t)
	first := k.open()
	execute(t, k.c.Service, control.Request{Op: control.OpInitiativeSettingsChange, Body: "mac"})
	k.pass()
	if k.shown().Attempt != first || len(k.mac.opened) != 0 {
		t.Error("a setting moved an open session")
	}
	second := k.open()
	if len(k.mac.opened) != 1 || k.mac.opened[0].Resume || strings.Contains(k.mac.opened[0].Kickoff, "lost") || len(k.dev.closed) != 1 || k.shown().Rehost {
		t.Errorf("moved: %+v, closed %+v", k.mac.opened, k.dev.closed)
	}
	if k.open() != second || len(k.mac.opened) != 1 {
		t.Error("opened again in place, it changed")
	}
	k.wantTold("a move")
}

func TestADeletedInitiativesSessionClosesAndOpensAgainOnceRestored(t *testing.T) {
	t.Parallel()
	k := newKeptLoop(t)
	first := k.open()
	k.dev.left = "2 files changed"
	execute(t, k.c.Service, control.Request{Op: "delete", ID: k.in.ID})
	k.pass()
	if c := k.dev.closed; len(c) != 1 || !c[0].RemoveWorktree || k.dev.kept[c[0].Name].Alive {
		t.Errorf("closed %+v", c)
	}
	execute(t, k.c.Service, control.Request{Op: "restore", ID: k.in.ID})
	k.pass()
	if v := k.shown(); v.Open || v.Attempt != "" || len(k.dev.opened) != 1 || !strings.Contains(v.Worktree, "2 files changed") {
		t.Errorf("restored: %+v", v)
	}
	if k.open() == first {
		t.Error("the ended attempt was used again")
	}
	k.do(control.Request{Op: control.OpSessionClose})
	k.dev.set(func() { k.dev.err = &remote.UnreachableError{Host: "devbox"} })
	k.pass()
	if v := k.shown(); v.Open || len(v.Left) != 1 {
		t.Errorf("closed on a host that does not answer: %+v", v)
	}
	k.dev.set(func() { k.dev.err = nil })
	k.pass()
	if v := k.shown(); len(v.Left) != 0 || len(k.dev.closed) != 2 {
		t.Errorf("then closed: %+v", v)
	}
}

func TestAnIdleSessionIsPointedToComments(t *testing.T) {
	t.Parallel()
	k := newKeptLoop(t)
	execute(t, k.c.Service, control.Request{Op: "say", ID: k.in.ID, Body: "Before it opened"})
	k.open()
	k.pass()
	report := k.dev.kept[k.shown().Name]
	if len(k.dev.typed) != 0 {
		t.Errorf("it reads the thread first: %+v", k.dev.typed)
	}
	say := func(text string) { execute(t, k.c.Service, control.Request{Op: "say", ID: k.in.ID, Body: text}) }
	say("rm -rf /; first")
	for what, busy := range map[string]func(){
		"working": func() { report.State = session.StateWorking }, "at a dialog": func() { report.Dialog = true },
		"waiting for a permission": func() { report.WaitingFor = "permission" }, "compacting": func() { report.Compaction = &hostops.Compaction{Running: true} },
	} {
		was := *report
		k.dev.set(busy)
		k.pass()
		if len(k.dev.typed) != 0 {
			t.Errorf("%s, it was typed %+v", what, k.dev.typed)
		}
		k.dev.set(func() { *report = was })
	}
	say("second")
	k.pass()
	k.pass()
	if got := k.dev.typed; len(got) != 1 || !strings.HasPrefix(got[0].Text, "The operator left 2 comments on "+k.in.ID+". Read them with: engine updates "+k.in.ID+" --after ") || strings.Contains(got[0].Text, "rm") {
		t.Errorf("typed %+v", got)
	}
	k.dev.set(func() { report.Background = true; report.State = session.StateWorking })
	say("third")
	k.pass()
	if got := k.dev.typed; len(got) != 2 || !strings.Contains(got[1].Text, "a comment") || got[1].Request == got[0].Request {
		t.Errorf("typed %+v", got)
	}
}

// A host that does not answer holds up no other, and is not asked twice.
func TestASlowHostHoldsUpNoOther(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		k := newKeptLoop(t)
		k.open()
		blocks := make(chan struct{})
		k.dev.set(func() { k.dev.blocks = blocks })
		if err := k.Pass(); err != nil {
			t.Fatal(err)
		}
		other := execute(t, k.c.Service, control.Request{Op: "create", Item: control.Item{Kind: control.KindInitiative, Repo: k.in.Repo, Word: "other", Title: "Other", Body: "Also"}})
		execute(t, k.c.Service, control.Request{Op: "edit", ID: other.ID, Version: other.Version, Set: []string{"host"}, Item: control.Item{Host: "mac"}})
		execute(t, k.c.Service, control.Request{Op: control.OpSessionOpen, ID: other.ID})
		if err := k.Pass(); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if len(k.mac.opened) != 1 {
			t.Errorf("mac opened %+v", k.mac.opened)
		}
		k.dev.set(func() { k.dev.blocks = nil })
		close(blocks)
		k.Settle()
		if len(k.kicked) != 1 { // the second pass asked for devbox meanwhile
			t.Error("the pass that found the host busy was forgotten")
		}
	})
}

func TestTheSessionLoopRunsAtOnceWhenKickedAndPeriodically(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		k := newKeptLoop(t)
		var passes atomic.Int32
		config := k.Config
		k.Config = func() (*hosts.Config, hosts.Host, error) { passes.Add(1); return config() }
		k.do(control.Request{Op: control.OpSessionOpen})
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() { k.Run(ctx); close(done) }()
		wait := func(d time.Duration) int32 { time.Sleep(d); synctest.Wait(); return passes.Load() }
		if n := wait(0); n != 1 || len(k.dev.opened) != 1 {
			t.Errorf("at the start: %d passes, opened %d", n, len(k.dev.opened))
		}
		if n := wait(sessionSettles); n != 2 {
			t.Errorf("once it settled: %d passes", n)
		}
		if n := wait(SessionsEvery - sessionSettles); n != 3 {
			t.Errorf("periodically: %d passes", n)
		}
		k.Kick()
		if n := wait(0); n != 4 {
			t.Errorf("kicked: %d passes", n)
		}
		cancel()
		<-done
	})
}

// A host that cannot keep a conversation gets none, and the operator is told.
func TestASessionNeedsAHostThatCanKeepIt(t *testing.T) {
	t.Parallel()
	k := newKeptLoop(t)
	k.Harness = func(*hosts.Config, hosts.Host) string { return "" }
	k.do(control.Request{Op: control.OpSessionOpen})
	k.pass()
	k.pass()
	k.wantTold("no harness", "cannot open")
	if v := k.shown(); v.Attempt != "" || !strings.Contains(v.Waiting, "no harness") {
		t.Errorf("without a harness: %+v", v)
	}
	k.Harness = func(*hosts.Config, hosts.Host) string { return "claude" }
	k.open()
	mac := k.c.Config.Hosts["devbox"]
	delete(k.c.Config.Hosts, "devbox")
	k.pass()
	if v := k.shown(); !strings.Contains(v.Waiting, "not in hosts.toml") {
		t.Errorf("its host is gone: %+v", v)
	}
	k.c.Config.Hosts["devbox"] = mac
	k.Config = func() (*hosts.Config, hosts.Host, error) { return nil, hosts.Host{}, errors.New("unreadable") }
	if err := k.Pass(); err == nil {
		t.Error("a pass without a config passed")
	}
}
