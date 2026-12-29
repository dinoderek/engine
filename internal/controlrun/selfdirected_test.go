package controlrun

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/reconcile"
	"github.com/dinoderek/engine/internal/remote"
	"github.com/dinoderek/engine/internal/session"
)

const card = "## Outcome\nWorks\n## Tests\nProve it"

// clean is a host whose runs hold work, by the check of whether they hold a
// change.
type clean struct {
	*merger
	work hostops.Work
	err  error
	// asked are the branch and base of each check.
	asked [][2]string
}

func (h *clean) Unchanged(_, branch, base string) (hostops.Work, error) {
	h.asked = append(h.asked, [2]string{branch, base})
	return h.work, h.err
}

// checks has c's service ask a host with no change, which merges what it is
// asked to.
func checks(c *Coordinator, h *host) *clean {
	on := &clean{merger: &merger{host: h, reply: reply(hostops.CodeMerged, "merged at "+reviewedHead)}, work: hostops.Work{Head: strings.Repeat("e", 40)}}
	c.Client = func(hosts.Host) remote.Client { return on }
	c.Service.CheckUnchanged = c.CheckUnchanged
	c.Wake = func(reconcile.Session, string) error { return nil }
	return on
}

// sessionOf is the credential of id's current session on h.
func sessionOf(t *testing.T, c *Coordinator, h *host, id string) control.Actor {
	t.Helper()
	st, _ := snapshotOf(c.Service.Store)
	r, ok := h.launches[st.Attempts[st.Items[id].Attempt].RunID]
	if !ok {
		t.Fatalf("%s has no session: %+v", id, st.Items[id])
	}
	a, err := c.Service.Authenticate(r.Credential, "operator")
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// An idea is planned in its own session and approved there. Its research task
// adds the task that builds what it found, and finishes without a change. That
// task starts without another approval and merges, the plan ends, and the
// initiative's round begins in a new conversation, with both results.
func TestAPlanDirectsItselfFromIdeaToTheNextRound(t *testing.T) {
	t.Parallel()
	k := neverOpened(t)
	k.stopPlans()
	s := &k.c.Service
	h := checks(k.c, k.dev.host)
	idea := execute(t, *s, control.Request{Op: "create", Item: control.Item{Kind: "plan", Title: "A faster start", Repo: k.in.Repo,
		Body: "What makes the start slow? Add at most two tasks.", Initiative: &control.InitiativeLink{ID: k.in.ID, Idea: true}}})
	execute(t, *s, control.Request{Op: control.OpPlanningOpen, ID: idea.ID})
	k.pass()
	window := k.dev.opened[0]
	if !strings.Contains(window.Kickoff, "planning "+idea.ID+" mode") {
		t.Fatalf("the planning session: %+v", window)
	}
	planInWindow(t, k.keptLoop, window.Attempt, window.Credential, idea)
	k.pass()

	// The research task: it adds one, and changes nothing.
	pass(t, k.c)
	pass(t, k.c)
	do := func(a control.Actor, r control.Request) control.Response {
		t.Helper()
		r.Key = control.Secret()
		out, err := s.Execute(a, r)
		if err != nil {
			t.Fatal(r.Op, err)
		}
		return out
	}
	research := only(t, k.c, idea.ID, "running")
	w := sessionOf(t, k.c, k.dev.host, research.ID)
	build := *do(w, control.Request{Op: "create", Item: control.Item{Kind: "task", Title: "Cache the index", Plan: idea.ID, Repo: idea.Repo, Body: card}}).Item
	do(w, control.Request{Op: control.OpTaskFinish, ID: research.ID, Result: "The index is read twice"})
	sessionWindow(k.dev.host, research).State = session.StateWaiting
	do(w, control.Request{Op: "cleaned", ID: research.ID})
	k.now = k.now.Add(time.Minute)
	pass(t, k.c)
	pass(t, k.c)
	if !slices.Equal(k.dev.outcomes, []hostops.Outcome{hostops.RunDone}) {
		t.Fatalf("the finished task's session was released as %v", k.dev.outcomes)
	}

	// The task it added: no approval stands between it and its session.
	if got := only(t, k.c, idea.ID, "running"); got.ID != build.ID {
		t.Fatalf("running: %+v, want %s", got, build.ID)
	}
	w = sessionOf(t, k.c, k.dev.host, build.ID)
	st, _ := snapshotOf(s.Store)
	do(w, control.Request{Op: "state", ID: build.ID, Version: st.Items[build.ID].Version, State: "in-review", Item: control.Item{PR: reviewedPR}})
	do(w, control.Request{Op: "merge-request", ID: build.ID, Result: "The start is twice as fast",
		Merge: &control.MergeRequest{PR: reviewedPR, Head: reviewedHead, Method: "squash", Verdict: "APPROVED"}})
	pass(t, k.c)
	sessionWindow(k.dev.host, build).State = session.StateWaiting
	do(w, control.Request{Op: "cleaned", ID: build.ID})
	pass(t, k.c)
	pass(t, k.c)
	st, _ = snapshotOf(s.Store)
	if p := st.Items[idea.ID]; p.State != "done" || p.Coordinating || p.NoChange != nil || len(h.merges()) != 1 {
		t.Fatalf("the plan: %+v, after %d merges", p, len(h.merges()))
	}

	k.opensOne("the plan ended")
	outcomes := do(control.Actor{Name: "operator", Role: "operator"}, control.Request{Op: control.OpOutcomes, ID: k.in.ID}).Initiative.Outcomes
	if len(outcomes) != 1 || outcomes[0].ID != idea.ID || len(outcomes[0].Tasks) != 2 {
		t.Fatalf("outcomes: %+v", outcomes)
	}
	for i, want := range []string{"The index is read twice", "The start is twice as fast"} {
		if got := outcomes[0].Tasks[i].Result; got != want {
			t.Errorf("outcome %d: %q, want %q", i, got, want)
		}
	}
	// The plan's thread tells the operator of the one task added.
	var added []string
	for _, u := range st.Updates {
		if u.Item == idea.ID && u.Recipient == "operator" && strings.Contains(u.Lead, " added ") {
			added = append(added, u.Lead)
		}
	}
	if len(added) != 1 || !strings.Contains(added[0], research.ID+" added "+build.ID) {
		t.Errorf("the operator was told %q", added)
	}
}

// only is plan's one task in state.
func only(t *testing.T, c *Coordinator, plan, state string) control.Item {
	t.Helper()
	st, _ := snapshotOf(c.Service.Store)
	var found []control.Item
	for _, i := range st.Items {
		if i.Kind == "task" && i.Plan == plan && i.State == state {
			found = append(found, i)
		}
	}
	if len(found) != 1 {
		t.Fatalf("%s's %s tasks: %+v, want one", plan, state, found)
	}
	return found[0]
}

// The host that holds the task's worktree confirms that there is no change. A
// host that cannot say refuses the finish, whatever keeps it from answering.
func TestTheTasksHostConfirmsThereIsNoChange(t *testing.T) {
	t.Parallel()
	c, h, _, _, task := setup(t)
	on := checks(c, h)
	h.branch = "task/demo-3"
	pass(t, c)
	pass(t, c)
	w := sessionOf(t, c, h, task.ID)
	finish := func() error {
		_, err := c.Service.Execute(w, control.Request{Op: control.OpTaskFinish, ID: task.ID, Result: "Nothing to do", Key: control.Secret()})
		return err
	}
	refused := func(why string) {
		t.Helper()
		if err := finish(); err == nil || !strings.Contains(err.Error(), why) {
			t.Fatalf("%v, want %q", err, why)
		}
	}
	on.work.Problem = hostops.IssueDirty
	refused(hostops.IssueDirty)
	on.work, on.err = hostops.Work{}, errors.New("no route")
	refused("host devbox could not confirm that its worktree holds none")
	on.err = &remote.OutdatedError{Host: "devbox", Op: "unchanged"}
	refused("devbox")
	configured := c.Config.Hosts["devbox"]
	delete(c.Config.Hosts, "devbox")
	refused("its worktree on devbox could not be read")
	c.Config.Hosts["devbox"] = configured
	on.work, on.err = hostops.Work{Head: reviewedHead}, nil
	if err := finish(); err != nil {
		t.Fatal(err)
	}
	if got := on.asked[len(on.asked)-1]; got != [2]string{"task/demo-3", ""} {
		t.Errorf("checked %v", got)
	}
	h.status.Windows[0].State = session.StateWaiting
	reportCleaned(t, c, w, task.ID, "a scratch database")
	pass(t, c)
	pass(t, c)
	if !slices.Equal(h.heads, []string{reviewedHead}) || !slices.Equal(h.outcomes, []hostops.Outcome{hostops.RunDone}) {
		t.Errorf("released with heads %v, outcomes %v", h.heads, h.outcomes)
	}
	st, _ := snapshotOf(c.Service.Store)
	if p := st.Items[task.Plan]; p.State != "done" || p.Coordinating {
		t.Errorf("the plan did not end: %+v", p)
	}
	if !slices.ContainsFunc(st.Updates, func(u control.Update) bool {
		return u.Item == task.ID && strings.Contains(u.Lead, "cleaned up after "+task.ID+" finished, but left something")
	}) {
		t.Error("its thread does not say what it left")
	}
}
