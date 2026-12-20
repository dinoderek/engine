package controlrun

import (
	"context"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/hosts"
)

// refusedTwice is setup's task with its dispatch on devbox refused, for a
// transient reason, on two passes in a row.
func refusedTwice(t *testing.T) (*Coordinator, *host, control.Item, control.Attempt) {
	t.Helper()
	c, h, _, _, task := setup(t)
	h.refuse, h.refuseCause = "the worktree is locked", hostops.CauseTransient
	pass(t, c) // the plan is planned
	pass(t, c)
	pass(t, c)
	st, _ := snapshotOf(c.Service.Store)
	at := st.Attempts[st.Items[task.ID].Attempt]
	if at.State != "dispatching" || at.Refusals != 2 || h.calls != 2 || !control.RefusedDispatch(at) {
		t.Fatalf("the refused dispatch is %+v after %d calls", at, h.calls)
	}
	return c, h, st.Items[task.ID], at
}

// A stop that lands between two refusals ends the dispatch on the next pass,
// refused, with no further launch, and the held task is never dispatched;
// once resumed it is dispatched again on the same pair at once, as its
// refusals were transient.
func TestAStoppedRefusedDispatchEndsWithNoFurtherLaunch(t *testing.T) {
	t.Parallel()
	c, h, task, at := refusedTwice(t)
	execute(t, c.Service, control.Request{Op: "task-stop", ID: task.ID})
	h.refuse = ""
	for range 3 {
		pass(t, c)
	}
	st, _ := snapshotOf(c.Service.Store)
	ended := st.Attempts[at.ID]
	if ended.State != "ended" || ended.Reason != control.EndRefused || ended.Ending != control.EndStopped || h.calls != 2 || len(h.launches) != 0 {
		t.Fatalf("after the stop: %+v, %d calls, launches %v", ended, h.calls, h.launches)
	}
	if item := st.Items[task.ID]; item.Attempt != at.ID || !item.Held || item.State != "todo" {
		t.Fatalf("the stopped task was dispatched again: %+v", item)
	}
	if ends := updatesOf(t, c, task.ID, "execution-ended"); len(ends) != 1 || !strings.Contains(ends[0].Body, "without launching it again") {
		t.Errorf("end updates %+v", ends)
	}

	execute(t, c.Service, control.Request{Op: "task-resume", ID: task.ID})
	pass(t, c)
	st, _ = snapshotOf(c.Service.Store)
	next := st.Attempts[st.Items[task.ID].Attempt]
	if next.ID == at.ID || next.State != "running" || next.Host != "devbox" || h.calls != 3 {
		t.Errorf("after the resume: %+v, %d calls", next, h.calls)
	}
}

// A move of a refused dispatch ends it on the next pass with no further
// launch, though its host can no longer be read, and the task is then
// dispatched where the move sends it, its kickoff saying so.
func TestAMovedRefusedDispatchEndsAndGoesToItsTarget(t *testing.T) {
	t.Parallel()
	c, devbox, task, at := refusedTwice(t)
	mac := twoHosts(c, devbox)
	execute(t, c.Service, control.Request{Op: "task-move", ID: task.ID, Move: &control.MoveRequest{Host: "mac"}})
	devbox.outage = true
	pass(t, c)
	pass(t, c)
	st, _ := snapshotOf(c.Service.Store)
	ended := st.Attempts[at.ID]
	if ended.State != "ended" || ended.Reason != control.EndRefused || !ended.Moved() || devbox.calls != 2 {
		t.Fatalf("after the move: %+v, %d devbox calls", ended, devbox.calls)
	}
	next := st.Attempts[st.Items[task.ID].Attempt]
	if next.ID == at.ID || next.Host != "mac" || next.State != "running" || len(mac.launches) != 1 {
		t.Fatalf("not dispatched to mac: %+v, mac launches %d", next, len(mac.launches))
	}
	if kickoff := mac.launches[next.RunID].Spawn.Kickoff; !strings.Contains(kickoff, "The operator moved this task here from host devbox.") {
		t.Errorf("kickoff %q", kickoff)
	}
	if ends := updatesOf(t, c, task.ID, "execution-ended"); len(ends) != 1 || !strings.Contains(ends[0].Body, "dispatched again on host mac") {
		t.Errorf("end updates %+v", ends)
	}
}

// A move of a refused dispatch to another harness on the same host is
// followed though no pair is refused for the host's own setup: the moved
// dispatch is no such refusal, and the harness is the move's.
func TestAMovedRefusedDispatchKeepsItsHostForAnotherHarness(t *testing.T) {
	t.Parallel()
	c, h, task, at := refusedTwice(t)
	c.Config.Harnesses["codex"] = c.Config.Harnesses["claude"]
	c.Config.Hosts["devbox"] = hosts.Host{Name: "devbox", Harnesses: []string{"claude", "codex"}, MaxSessions: 2}
	c.Host = c.Config.Hosts["devbox"]
	execute(t, c.Service, control.Request{Op: "task-move", ID: task.ID, Move: &control.MoveRequest{Host: "devbox", Harness: "codex"}})
	h.refuse = ""
	pass(t, c)
	pass(t, c)
	st, _ := snapshotOf(c.Service.Store)
	next := st.Attempts[st.Items[task.ID].Attempt]
	if next.ID == at.ID || next.Host != "devbox" || next.Harness != "codex" || next.State != "running" {
		t.Fatalf("not dispatched to codex on devbox: %+v", next)
	}
	if got := updatesOf(t, c, task.ID, "dispatch"); !strings.HasSuffix(got[len(got)-1].Body, "on devbox, codex (move)") {
		t.Errorf("dispatch updates %+v", got)
	}
}

// A refused dispatch stopped while its plan's coordination is stopped still
// ends on the next pass, with no launch: the stop's promise holds.
func TestAStoppedRefusedDispatchEndsWhileCoordinationIsStopped(t *testing.T) {
	t.Parallel()
	c, h, task, at := refusedTwice(t)
	plan, _ := snapshotOf(c.Service.Store)
	execute(t, c.Service, control.Request{Op: "stop", ID: task.Plan, Version: plan.Items[task.Plan].Version})
	execute(t, c.Service, control.Request{Op: "task-stop", ID: task.ID})
	pass(t, c)
	st, _ := snapshotOf(c.Service.Store)
	if ended := st.Attempts[at.ID]; ended.State != "ended" || ended.Reason != control.EndRefused || ended.Ending != control.EndStopped || h.calls != 2 {
		t.Fatalf("with coordination stopped: %+v, %d calls", ended, h.calls)
	}
}

// A retry that fails before it reaches the host, here on a tier hosts.toml
// no longer has, leaves the dispatch refused, not in flight: the operator
// can still stop or move it.
func TestARetryThatNeverReachesTheHostLeavesTheDispatchRefused(t *testing.T) {
	t.Parallel()
	c, h, task, at := refusedTwice(t)
	harness := c.Config.Harnesses["claude"]
	harness.Tiers = map[hosts.Tier]hosts.TierModel{hosts.Deep: harness.Tiers[hosts.Deep]}
	c.Config.Harnesses["claude"] = harness
	_ = c.Pass(context.Background())
	st, _ := snapshotOf(c.Service.Store)
	if got := st.Attempts[at.ID]; got.State != "dispatching" || got.Launching || !control.RefusedDispatch(got) || h.calls != 2 {
		t.Fatalf("after a retry that failed before its spawn: %+v, %d calls", got, h.calls)
	}
	execute(t, c.Service, control.Request{Op: "task-stop", ID: task.ID})
}
