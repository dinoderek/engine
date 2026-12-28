package control

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestLoadIsTheBriefAndNothingMore(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, plan := repoPlan(t, s)
	in := newInitiative(t, s, repo.ID)
	call(t, s, op, Request{Op: OpFinding, ID: in.ID, Body: "It is slow"})
	v := call(t, s, op, Request{Op: OpLoad, ID: strings.ToUpper(in.ID)}).Initiative
	if v.Brief == nil || v.Brief.Body != "The goal" || v.Item.Version != in.Version || v.Item.Name != "demo-goal-"+in.ID || v.Item.Body != "" || len(v.Findings) != 0 {
		t.Errorf("loaded %+v, brief %+v", v, v.Brief)
	}
	bare := *call(t, s, op, Request{Op: "create", Item: Item{Kind: KindInitiative, Repo: repo.ID, Word: "bare", Title: "Bare"}}).Item
	if v := call(t, s, op, Request{Op: OpLoad, ID: bare.ID}).Initiative; v.Brief != nil {
		t.Errorf("a brief from nothing: %+v", v.Brief)
	}
	reject(t, s, op, Request{Op: OpLoad, ID: plan.ID}, 404)

	// A session of one of its plans loads it, another's sees nothing of it, and
	// a closed one still loads.
	link(t, s, plan.ID, InitiativeLink{ID: in.ID}, fieldInitiative)
	task := newTask(t, s, repo.ID, plan.ID)
	approve(t, s, itemOf(t, s, plan.ID))
	worker, _ := dispatch(t, s, task)
	for _, name := range []string{OpLoad, OpOutcomes} {
		call(t, s, worker, Request{Op: name, ID: in.ID})
		reject(t, s, worker, Request{Op: name, ID: bare.ID}, 403)
	}
	storeWrite(t, s, func(tx *Tx) {
		it := tx.item(bare.ID)
		it.State = InitiativeClosed
		tx.PutItem(it)
	})
	call(t, s, op, Request{Op: OpLoad, ID: bare.ID})
	call(t, s, op, Request{Op: OpOutcomes, ID: bare.ID})
}

// A long index arrives in pages, each file once.
func TestTheIndexIsPaged(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, _ := repoPlan(t, s)
	id := newInitiative(t, s, repo.ID).ID
	const files = recordBatch + 3
	storeWrite(t, s, func(tx *Tx) {
		for n := range files {
			tx.addInitiativeFile(id, InitiativeFile{Name: fmt.Sprintf("f%04d", n), Version: 1, About: "One of many"})
		}
	})
	first := call(t, s, op, Request{Op: OpLoad, ID: id})
	if len(first.Files) != recordBatch || first.RecordNext == nil {
		t.Fatalf("the first page: %d files, then %+v", len(first.Files), first.RecordNext)
	}
	second := call(t, s, op, Request{Op: OpLoad, ID: id, RecordAfter: first.RecordNext})
	if len(second.Files) != 3 || second.RecordNext != nil || second.Initiative.Brief != nil || second.Files[0].Name != "f0512" {
		t.Errorf("the second page: %+v", second)
	}
}

func TestOutcomesAreEndedPlansAndFinishedTasks(t *testing.T) {
	t.Parallel()
	c := newRoundCase(t)
	outcomes := func() []PlanOutcome {
		t.Helper()
		return call(t, c.s, op, Request{Op: OpOutcomes, ID: c.in.ID}).Initiative.Outcomes
	}
	if got := outcomes(); len(got) != 0 {
		t.Errorf("at first: %+v", got)
	}
	ended, runs := c.plan(), newPlanIn(t, c.s, op, c.in, false)
	done, open := newTask(t, c.s, c.repo.ID, runs.ID), newTask(t, c.s, c.repo.ID, runs.ID)
	approve(t, c.s, itemOf(t, c.s, runs.ID))
	storeWrite(t, c.s, func(tx *Tx) {
		it := tx.item(done.ID)
		it.State, it.Result, it.PR = "done", "Reads are cached", "https://example.test/change"
		tx.PutItem(it)
	})
	c.drop(ended.ID)
	c.learn(ended.ID)
	newPlanIn(t, c.s, op, c.in, true)             // an idea gave nothing yet
	c.drop(newPlanIn(t, c.s, op, c.in, false).ID) // nor did a draft
	got := outcomes()
	if len(got) != 2 || got[0].ID != ended.ID || !got[0].Ended || got[0].Result != "Faster" || got[0].Lesson != "Measure first" || got[0].Dropped != "not needed" || len(got[0].Tasks) != 0 {
		t.Fatalf("the ended plan: %+v", got)
	}
	want := []TaskOutcome{{ID: done.ID, Name: "demo-" + done.ID, Title: done.Title, Result: "Reads are cached", PR: "https://example.test/change"}}
	if got[1].Ended || got[1].Order != 2 || !slices.Equal(got[1].Tasks, want) {
		t.Errorf("the plan that goes on, whose task %s is open: %+v", open.ID, got[1])
	}
}

// restartable is a round case whose session has been open since yesterday.
func restartable(t *testing.T) *roundCase {
	t.Helper()
	c := newRoundCase(t)
	c.pass(24 * time.Hour)
	return c
}

func (c *roundCase) kept() KeptSession {
	c.t.Helper()
	var k KeptSession
	inTx(c.t, c.s, func(tx *Tx) { k, _ = tx.KeptSession(c.in.ID) })
	return k
}

func (c *roundCase) restart(step string) {
	c.t.Helper()
	if err := c.s.RoundStep(c.a.Attempt, *c.kept().Restart, step, nil); err != nil {
		c.t.Fatal(err)
	}
}

func TestARestartWaitsForASaveAndEndsWithTheNewConversation(t *testing.T) {
	t.Parallel()
	c := restartable(t)
	ask := Request{Op: OpSessionRestart, ID: c.in.ID}
	saved := Request{Op: OpRoundSaved, ID: c.in.ID, Round: &RoundRequest{}}
	reject(t, c.s, c.a, ask, 403) // the operator's alone
	call(t, c.s, op, ask)
	reject(t, c.s, op, ask, 409)
	was := *c.kept().Restart
	c.restart(RoundSaving)
	reject(t, c.s, c.a, saved, 409) // the brief is as it was
	saved.Round.Unchanged = true
	call(t, c.s, c.a, saved)
	if k := c.kept(); k.Restart == nil || k.Restart.Saved.IsZero() || k.Restart.Attempt != c.a.Attempt {
		t.Fatalf("saved: %+v", k.Restart)
	}
	if r := c.round(); r.Number != 0 {
		t.Errorf("a restart made a round: %+v", r)
	}
	c.restart(RoundClearing)
	c.restart(RoundBegun)
	if k := c.kept(); k.Restart != nil || !k.Fresh.Equal(*c.now) || !k.Open {
		t.Errorf("restarted: %+v", k)
	}
	reject409(t, c.s.RoundStep(c.a.Attempt, was, RoundBegun, nil), "a step of a restart that is over")

	// The operator is told of one that never saved, once.
	call(t, c.s, op, ask)
	told := func() (n int) {
		t.Helper()
		for _, u := range call(t, c.s, op, Request{Op: "updates", ID: c.in.ID}).Updates {
			if u.Recipient == "operator" && strings.Contains(u.Body, "keeps its conversation") {
				n++
			}
		}
		return n
	}
	for range 2 {
		if err := c.s.RestartUnsaved(c.a.Attempt); err != nil {
			t.Fatal(err)
		}
	}
	if k := c.kept(); k.Restart != nil || told() != 1 {
		t.Errorf("given up: %+v, told %d times", k.Restart, told())
	}
}

// What the operator said after a save is not in it.
func TestAnOldSaveDoesNotCountOnceTheOperatorSpoke(t *testing.T) {
	t.Parallel()
	c := restartable(t)
	call(t, c.s, op, Request{Op: OpSessionRestart, ID: c.in.ID})
	c.restart(RoundSaving)
	call(t, c.s, c.a, Request{Op: OpRoundSaved, ID: c.in.ID, Round: &RoundRequest{Unchanged: true}})
	c.restart(RoundSaving)
	if c.kept().Restart.Saved.IsZero() {
		t.Error("a save made just now was forgotten")
	}
	// The host's clock may run behind: what counts is that it came later.
	call(t, c.s, c.a, vouched(c.key, c.a.Attempt, "One more thing", c.now.Add(-time.Minute)))
	if !c.kept().Restart.Spoken {
		t.Error("it is not known that they spoke")
	}
	c.restart(RoundSaving)
	if r := c.kept().Restart; !r.Saved.IsZero() || r.Spoken {
		t.Errorf("the save from before they spoke counts: %+v", r)
	}
}

func TestARestartNeedsAnOpenConversationAndLeavesRoundsToStart(t *testing.T) {
	t.Parallel()
	c := restartable(t)
	ask := Request{Op: OpSessionRestart, ID: c.in.ID}
	c.drop(c.plan().ID)
	reject(t, c.s, op, ask, 409) // the round starts a new one by itself
	c.step(RoundBegun)
	call(t, c.s, op, ask)
	c.restart(RoundBegun)
	if r := c.round(); !r.Again {
		t.Errorf("the new conversation is not pointed to the round it prepares: %+v", r)
	}
	call(t, c.s, op, ask)
	call(t, c.s, op, Request{Op: OpSessionClose, ID: c.in.ID})
	if k := c.kept(); k.Restart != nil {
		t.Errorf("closed: %+v", k)
	}
	reject(t, c.s, op, ask, 409)
	call(t, c.s, op, Request{Op: OpSessionOpen, ID: c.in.ID})
	reject(t, c.s, op, ask, 409) // it is about to open
	other := newInitiative(t, c.s, c.repo.ID)
	reject(t, c.s, op, Request{Op: OpSessionRestart, ID: other.ID}, 409)
}
