package controlrun

import (
	"slices"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/reconcile"
	"github.com/dinoderek/engine/internal/session"
)

func TestStopReleasesTheWindowKeepingItsWorkAndNoPassDispatchesTheHeldTask(t *testing.T) {
	t.Parallel()
	c, h, _, _, task := setup(t)
	pass(t, c)
	pass(t, c)
	claim(t, c, task)
	st, _ := snapshotOf(c.Service.Store)
	first := st.Items[task.ID].Attempt
	launches := h.calls
	stopped := execute(t, c.Service, control.Request{Op: "task-stop", ID: task.ID})
	if stopped.State != "todo" || !stopped.Held {
		t.Fatalf("stop: %+v", stopped)
	}
	// The very next pass already skips the task, window still open or not.
	pass(t, c)
	if h.calls != launches {
		t.Fatalf("a pass dispatched the held task: %d launches, want %d", h.calls, launches)
	}
	if want := []hostops.Outcome{hostops.RunMoved}; !slices.Equal(h.outcomes, want) || !slices.Equal(h.released, []string{"demo-" + task.ID[1:]}) {
		t.Fatalf("released %v with %v, want its window with %v", h.released, h.outcomes, want)
	}
	for range 3 {
		pass(t, c)
	}
	st, _ = snapshotOf(c.Service.Store)
	at := st.Attempts[first]
	if h.calls != launches || st.Items[task.ID].Attempt != first || at.State != "ended" || at.Reason != control.EndStopped || len(h.released) != 1 {
		t.Fatalf("held task: %d launches, attempt %s %+v, %d releases", h.calls, st.Items[task.ID].Attempt, at, len(h.released))
	}
	for _, u := range st.Updates {
		if u.Item == task.ID && u.Recipient == "operator" {
			t.Errorf("a stop raised a notice: %s", u.Body)
		}
	}
}

func TestAStopWhoseReleaseFailedIsRetriedEachPass(t *testing.T) {
	t.Parallel()
	c, h, _, _, task := setup(t)
	pass(t, c)
	pass(t, c)
	execute(t, c.Service, control.Request{Op: "task-stop", ID: task.ID})
	h.outage = true
	pass(t, c)
	if len(h.released) != 0 {
		t.Fatalf("released during an outage: %v", h.released)
	}
	h.outage = false
	pass(t, c)
	if len(h.released) != 1 || h.outcomes[0] != hostops.RunMoved {
		t.Fatalf("released %v with %v", h.released, h.outcomes)
	}
}

func TestResumeDispatchesAgainAsAResumeOfTheKeptBranch(t *testing.T) {
	t.Parallel()
	c, h, repo, _, task := setup(t)
	initial := "Use the simulator.\nKeep fixtures local."
	repo = execute(t, c.Service, control.Request{Op: "edit", ID: repo.ID, Version: repo.Version, Item: control.Item{Instructions: &initial}})
	pass(t, c)
	pass(t, c)
	claim(t, c, task)
	st, _ := snapshotOf(c.Service.Store)
	first := st.Items[task.ID].Attempt
	execute(t, c.Service, control.Request{Op: "task-stop", ID: task.ID})
	pass(t, c)
	pass(t, c)
	updated := "Run the repo's full suite."
	execute(t, c.Service, control.Request{Op: "edit", ID: repo.ID, Version: repo.Version, Item: control.Item{Instructions: &updated}})
	resumed := execute(t, c.Service, control.Request{Op: "task-resume", ID: task.ID})
	if resumed.Held || resumed.State != "todo" {
		t.Fatalf("resume: %+v", resumed)
	}
	pass(t, c)
	st, _ = snapshotOf(c.Service.Store)
	second := st.Items[task.ID].Attempt
	if second == first || st.Attempts[second].State != "running" || st.Items[task.ID].State != "running" {
		t.Fatalf("the task was not dispatched again: attempt %s, %+v", second, st.Items[task.ID])
	}
	req := h.launches[st.Attempts[second].RunID].Spawn
	checkReviewKickoff(t, req, task, second, "Reviewer model: reviewer, effort high. Reviewer harness: claude.")
	original := h.launches[st.Attempts[first].RunID].Spawn.Kickoff
	if strings.Count(original, initial) != 1 || strings.Count(req.Kickoff, updated) != 1 || strings.Contains(req.Kickoff, initial) {
		t.Errorf("wrong repository instructions on launch %q or resume %q", original, req.Kickoff)
	}
	if got := st.Items[task.ID]; got.Body != task.Body || got.Instructions != nil {
		t.Errorf("dispatch modified the task card: %+v", got)
	}
	if last := h.outcomes[len(h.outcomes)-1]; last != hostops.RunStopped {
		t.Errorf("the redispatch released the stopped session as %q, which removes its worktree", last)
	}
	if !req.Resume {
		t.Error("the spawn did not ask to resume the kept branch")
	}
	if !strings.Contains(req.Kickoff, "This is a resume") || !strings.Contains(req.Kickoff, "Execution: "+second) {
		t.Errorf("the kickoff does not say it is a resume: %s", req.Kickoff)
	}
	if first := h.launches[st.Attempts[first].RunID].Spawn; first.Resume || strings.Contains(first.Kickoff, "resume") {
		t.Errorf("the first dispatch was a resume: %+v", first)
	}
}

// stopRun has the seeded task run on devbox, with mac beside it, and the
// operator stop it; before runs just ahead of the pass that releases it.
func stopRun(t *testing.T, before func(p *parked)) *parked {
	t.Helper()
	c, devbox, _, _, task := setup(t)
	p := &parked{c: c, devbox: devbox, mac: twoHosts(c, devbox), task: task}
	p.mac.status.FreeSlots, p.mac.status.FreeHeavySlots = 0, 0
	pass(t, c)
	pass(t, c)
	claim(t, c, task)
	execute(t, c.Service, control.Request{Op: "task-stop", ID: task.ID})
	p.first = triesOf(t, c, task.ID)[0]
	before(p)
	pass(t, c)
	return p
}

// resume lifts the hold, with only mac's slots free, and passes.
func (p *parked) resume(t *testing.T) {
	t.Helper()
	execute(t, p.c.Service, control.Request{Op: "task-resume", ID: p.task.ID})
	p.mac.status.FreeSlots, p.mac.status.FreeHeavySlots, p.devbox.status.FreeSlots = 1, 1, 0
	for range 3 {
		pass(t, p.c)
	}
}

// Once its release is recorded, a stopped task resumes on whichever host has
// room, though its old one is gone.
func TestAReleasedStopResumesOnAnyHost(t *testing.T) {
	t.Parallel()
	p := stopRun(t, func(*parked) {})
	p.devbox.outage = true
	p.resume(t)
	p.wantResumed(t, p.mac, "mac")
}

// A host lost before it released the session holds the resume; the operator
// is told, and can move the task on once it is resumed, but not while held.
func TestAnUnreleasedStopOnALostHostIsToldAndCanBeMoved(t *testing.T) {
	t.Parallel()
	p := stopRun(t, func(p *parked) { p.devbox.outage = true })
	move := control.Request{Op: "task-move", ID: p.task.ID, Move: &control.MoveRequest{Confirm: true}}
	if _, err := p.c.Service.Execute(control.Actor{Name: "operator", Role: "operator"}, move); err == nil {
		t.Fatal("a held task was moved")
	}
	p.resume(t)
	p.wantHeld(t)
	p.move(t)
	p.wantResumed(t, p.mac, "mac")
}

// Uncommitted changes a stop left resume on the host that has them, though
// the operator stopped a dispatch refused there since, and another has room.
func TestAStopThatLeftChangesResumesOnItsHostAfterARefusedDispatch(t *testing.T) {
	t.Parallel()
	p := stopRun(t, func(p *parked) { p.devbox.unpushed, p.devbox.onlyUncommitted = "uncommitted changes in /wt", true })
	if notes := operatorNotices(t, p.c, p.task.ID); len(notes) != 1 || !strings.Contains(notes[0].Body, "is stopped") || !strings.Contains(notes[0].Body, "/wt") {
		t.Fatalf("notices %+v, want one naming the changes", notes)
	}
	p.devbox.refuse, p.devbox.refuseCause = "origin's branch moved on", hostops.CauseTransient
	execute(t, p.c.Service, control.Request{Op: "task-resume", ID: p.task.ID})
	pass(t, p.c)
	execute(t, p.c.Service, control.Request{Op: "task-stop", ID: p.task.ID})
	pass(t, p.c)
	p.devbox.refuse = ""
	p.resume(t)
	if at := triesOf(t, p.c, p.task.ID); len(at) != 2 {
		t.Fatalf("attempts %+v, want none started on mac", at)
	}
	p.devbox.status.FreeSlots = 1
	pass(t, p.c)
	if at := triesOf(t, p.c, p.task.ID); len(at) != 3 || at[2].Host != "devbox" || at[2].State != "running" {
		t.Fatalf("attempts %+v, want the last on devbox", at)
	}
}

// A stopped attempt is still to be released, pushing its branch, only while
// nothing after it went on from that branch, or may have.
func TestAStopIsReleasedOnlyWhileNothingFollowedIt(t *testing.T) {
	t.Parallel()
	next := func(change func(*control.Attempt)) *control.Attempt {
		at := control.Attempt{ID: "a4", Item: "t3", Host: "devbox", State: "dispatching", Refusals: 3}
		change(&at)
		return &at
	}
	for name, c := range map[string]struct {
		next *control.Attempt
		want int
	}{
		"nothing since":            {nil, 1},
		"a refused dispatch":       {next(func(*control.Attempt) {}), 1},
		"one ended refused":        {next(func(at *control.Attempt) { at.State, at.Reason = "ended", control.EndRefused }), 1},
		"one ended unlaunched":     {next(func(at *control.Attempt) { at.State, at.Reason = "ended", control.EndVanished }), 1},
		"a launch in flight":       {next(func(at *control.Attempt) { at.Launching = true }), 0},
		"an unresolved launch":     {next(func(at *control.Attempt) { at.Unresolved = true }), 0},
		"a running session":        {next(func(at *control.Attempt) { at.State, at.Window = "running", "@2" }), 0},
		"a session since ended":    {next(func(at *control.Attempt) { at.State, at.Window = "ended", "@2" }), 0},
		"a refused dispatch moved": {next(func(at *control.Attempt) { at.Ending = control.EndMoved }), 0},
	} {
		attempts := []control.Attempt{{ID: "a2", Item: "t3", Host: "devbox", Window: "@1", RunID: "demo-3-a2", State: "ended", Reason: control.EndStopped}}
		if c.next != nil {
			attempts = append(attempts, *c.next)
		}
		store := seeded(t, []control.Item{{ID: "r1", Kind: "repo", Slug: "owner/demo"}}, attempts)
		fleet := reconcile.Fleet{Hosts: []reconcile.HostLoad{{Name: "devbox",
			Status: hostops.Status{Runs: []hostops.Run{{Name: "demo-3", Record: session.Record{RunID: "demo-3-a2"}}}}}}}
		inTx(t, store, func(tx *control.Tx) {
			if out, _ := strays(tx, control.Item{ID: "t3", Kind: "task", Repo: "r1"}, fleet); len(out) != c.want {
				t.Errorf("%s: %d to release, want %d", name, len(out), c.want)
			}
		})
	}
}

// Through dispatches that opened no window, the work a stop or wait set aside
// still constrains the next one; an earlier move no longer does.
func TestOnlyShelvedWorkConstrainsPastAnUnopenedDispatch(t *testing.T) {
	t.Parallel()
	ended := func(id, window, reason, ending string) control.Attempt {
		return control.Attempt{ID: id, Item: "t3", Host: "devbox", Window: window, State: "ended", Reason: reason, Ending: ending}
	}
	stop, move := ended("a2", "@1", control.EndStopped, ""), ended("a2", "@1", control.EndMoved, "")
	refused, lost := ended("a4", "", control.EndRefused, control.EndStopped), ended("a4", "", control.EndVanished, "")
	for name, c := range map[string]struct {
		attempts []control.Attempt
		want     string
	}{
		"a stop, then a stopped refusal":   {[]control.Attempt{stop, refused}, "a2"},
		"a stop, then a lost launch":       {[]control.Attempt{stop, lost}, "a2"},
		"a wait, then a lost launch":       {[]control.Attempt{ended("a2", "@1", control.EndWaiting, ""), lost}, "a2"},
		"both, then a config refusal":      {[]control.Attempt{stop, lost, ended("a5", "", control.EndRefused, "")}, "a2"},
		"a move, then a stopped refusal":   {[]control.Attempt{move, refused}, ""},
		"a move, then a lost launch":       {[]control.Attempt{move, lost}, ""},
		"a move, then a config refusal":    {[]control.Attempt{move, ended("a4", "", control.EndRefused, "")}, "a2"},
		"a stop, then a moved refusal":     {[]control.Attempt{stop, ended("a4", "", control.EndRefused, control.EndMoved)}, "a4"},
		"a stop, then a session that died": {[]control.Attempt{stop, ended("a4", "@2", control.EndVanished, "")}, ""},
	} {
		store := seeded(t, []control.Item{{ID: "r1", Kind: "repo", Slug: "owner/demo"}}, c.attempts)
		inTx(t, store, func(tx *control.Tx) {
			item := control.Item{ID: "t3", Kind: "task", Repo: "r1", Attempt: c.attempts[len(c.attempts)-1].ID}
			if got := record(tx, item).Moved.ID; got != c.want {
				t.Errorf("%s: constrained by %q, want %q", name, got, c.want)
			}
		})
	}
}

// A redispatch releases the newest session its host still holds, so a stop
// after a death there keeps its worktree, and a death after a stop does not.
func TestARedispatchReleasesTheNewestEndedSessionOfItsHost(t *testing.T) {
	t.Parallel()
	for want, reasons := range map[hostops.Outcome][2]string{
		hostops.RunStopped: {control.EndVanished, control.EndStopped},
		hostops.RunEnded:   {control.EndStopped, control.EndVanished},
	} {
		c, h, _, _, _ := setup(t)
		item := control.Item{ID: "t3", Kind: "task", Repo: "r1"}
		store := seeded(t, []control.Item{{ID: "r1", Kind: "repo", Slug: "owner/demo"}}, []control.Attempt{
			{ID: "a4", Item: "t3", Host: "devbox", Window: "@1", State: "ended", Reason: reasons[0]},
			{ID: "a5", Item: "t3", Host: "devbox", Window: "@2", State: "ended", Reason: reasons[1]},
		})
		inTx(t, store, func(tx *control.Tx) {
			c.releaseEnded(tx, item, control.Attempt{ID: "a6", Item: "t3", Host: "devbox", RunID: "demo-3-a6"}, h)
		})
		if !slices.Equal(h.outcomes, []hostops.Outcome{want}) {
			t.Errorf("after %v: released as %v, want %s", reasons, h.outcomes, want)
		}
	}
}
