package controlrun

import (
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
)

// updatesOf are item's updates of kind.
func updatesOf(t *testing.T, c *Coordinator, item, kind string) []control.Update {
	t.Helper()
	st, err := snapshotOf(c.Service.Store)
	if err != nil {
		t.Fatal(err)
	}
	var out []control.Update
	for _, u := range st.Updates {
		if u.Item == item && u.Kind == kind {
			out = append(out, u)
		}
	}
	return out
}

// A launch refused for the host's own setup ends its attempt refused, with
// one update and no notice, and the next pass dispatches the task to another
// eligible host and harness; each dispatch update names its host, harness
// and the rule that picked the harness.
func TestAConfigRefusalIsRedispatchedToAnotherPairWithOneUpdate(t *testing.T) {
	t.Parallel()
	c, devbox, _, _, task := setup(t)
	mac := twoHosts(c, devbox)
	devbox.refuse, devbox.refuseCause = "host devbox does not run claude", hostops.CauseConfig
	pass(t, c) // the plan is planned
	pass(t, c)
	st, _ := snapshotOf(c.Service.Store)
	refused := st.Attempts[st.Items[task.ID].Attempt]
	if refused.Host != "devbox" || refused.State != "ended" || refused.Reason != control.EndRefused || st.Items[task.ID].State != "todo" {
		t.Fatalf("the refused dispatch left %+v, task %s", refused, st.Items[task.ID].State)
	}
	pass(t, c)
	st, _ = snapshotOf(c.Service.Store)
	at := st.Attempts[st.Items[task.ID].Attempt]
	if at.Host != "mac" || at.State != "running" || len(mac.launches) != 1 || devbox.calls != 1 {
		t.Fatalf("not redispatched to mac: %+v, mac launches %d, devbox calls %d", at, len(mac.launches), devbox.calls)
	}
	ended := updatesOf(t, c, task.ID, "say")
	want := "refused: devbox cannot launch claude: host devbox does not run claude. Ended the dispatch; the task goes to the next eligible host and harness."
	if len(ended) != 1 || ended[0].Body != want || ended[0].Recipient != "operator" {
		t.Errorf("refusal updates %+v", ended)
	}
	if n := refusedNotices(t, c, task); n != 0 {
		t.Errorf("a config refusal also posted %d notices", n)
	}
	dispatched := updatesOf(t, c, task.ID, "dispatch")
	if len(dispatched) != 2 || dispatched[0].Body != refused.ID+" on devbox, claude (ratio)" || dispatched[1].Body != at.ID+" on mac, claude (ratio)" {
		t.Errorf("dispatch updates %+v", dispatched)
	}
	for range 3 {
		pass(t, c)
	}
	if len(updatesOf(t, c, task.ID, "say")) != 1 || devbox.calls != 1 {
		t.Error("later passes refused or told again")
	}
}

// With no other pair, a task whose launch was refused for the host's setup
// waits, not dispatched again on that pair, until control.RefusedHold has
// passed and status shows the pair launchable.
func TestARefusedPairWaitsForItsHoldAndALaunchableStatus(t *testing.T) {
	t.Parallel()
	c, h, _, _, task := setup(t)
	h.refuse, h.refuseCause = "/h/bin/claude is not an executable claude binary: it does not exist", hostops.CauseConfig
	pass(t, c) // the plan is planned
	pass(t, c)
	h.refuse = ""
	pass(t, c)
	pass(t, c)
	if h.calls != 1 {
		t.Fatalf("redispatched on the refused pair within its hold, %d times", h.calls-1)
	}
	h.status.Unlaunchable = map[string]string{"claude": "/h/bin/claude is not an executable claude binary: it does not exist"}
	now := c.Service.Now().Add(control.RefusedHold)
	c.Service.Now = func() time.Time { return now }
	pass(t, c)
	if h.calls != 1 {
		t.Fatal("dispatched after the hold while status says the pair cannot launch")
	}
	h.status.Unlaunchable = nil
	pass(t, c)
	st, _ := snapshotOf(c.Service.Store)
	if at := st.Attempts[st.Items[task.ID].Attempt]; h.calls != 2 || at.State != "running" || at.Host != "devbox" {
		t.Errorf("not dispatched again once launchable: %d calls, %+v", h.calls, at)
	}
}

// A planner's refused launch keeps retrying on the plan's harness, whatever
// the cause: its attempt never ends refused.
func TestAPlannersConfigRefusalKeepsRetrying(t *testing.T) {
	t.Parallel()
	c, h, plan := plannerSetup(t)
	now, start := fixedClock(c)
	h.refuse, h.refuseCause = "host devbox does not run claude", hostops.CauseConfig
	pass(t, c)
	passAt(t, c, now, start, 29*time.Minute)
	if n := refusedNotices(t, c, plan); n != 0 {
		t.Errorf("%d refusal notices before 30 minutes, want none", n)
	}
	passAt(t, c, now, start, 30*time.Minute)
	st, _ := snapshotOf(c.Service.Store)
	at := st.Attempts[st.Items[plan.ID].Attempt]
	if at.State != "dispatching" || at.Refusals != 3 || h.calls != 3 || len(st.Attempts) != 1 {
		t.Fatalf("planner attempt %+v after %d calls, %d attempts", at, h.calls, len(st.Attempts))
	}
	if n := refusedNotices(t, c, plan); n != 1 {
		t.Errorf("%d refusal notices for one reason, want 1", n)
	}
}

// A task the operator moved to a host that then refuses it for its own
// setup waits for that host, rather than going back where it was moved
// off.
func TestARefusalAtAMovesDestinationKeepsTheMove(t *testing.T) {
	t.Parallel()
	c, devbox, _, _, task := setup(t)
	pass(t, c)
	pass(t, c)
	claim(t, c, task)
	mac := twoHosts(c, devbox)
	c.Service.Hosts = readHosts(c, "devbox", "mac")
	mac.refuse, mac.refuseCause = "host mac does not run claude", hostops.CauseConfig
	execute(t, c.Service, control.Request{Op: "task-move", ID: task.ID, Move: &control.MoveRequest{Host: "mac"}})
	for range 4 {
		pass(t, c)
	}
	st, _ := snapshotOf(c.Service.Store)
	at := st.Attempts[st.Items[task.ID].Attempt]
	if mac.calls != 1 || devbox.calls != 1 || at.Host != "mac" || at.Reason != control.EndRefused {
		t.Fatalf("after the refusal: mac %d calls, devbox %d, current %+v", mac.calls, devbox.calls, at)
	}
	// Once the hold has passed and mac accepts, the session that starts
	// there is still told the operator moved it.
	mac.refuse = ""
	now := c.Service.Now().Add(control.RefusedHold)
	c.Service.Now = func() time.Time { return now }
	pass(t, c)
	st, _ = snapshotOf(c.Service.Store)
	at = st.Attempts[st.Items[task.ID].Attempt]
	if at.Host != "mac" || at.State != "running" || !strings.Contains(mac.launches[at.RunID].Spawn.Kickoff, "The operator moved this task here from host devbox.") {
		t.Errorf("the moved task's launch on mac: %+v, kickoff %q", at, mac.launches[at.RunID].Spawn.Kickoff)
	}
}

// A refusal's notice key tells reasons apart by their first line, tmux ids
// masked, as an unresolved outcome's does.
func TestARefusalsNoticeKeyIgnoresTmuxIDs(t *testing.T) {
	t.Parallel()
	if refusalKey("a1", "window @3 is open") != refusalKey("a1", "window @4 is open\nmore") {
		t.Error("tmux ids or later lines tell refusals apart")
	}
	if refusalKey("a1", "window @3 is open") == refusalKey("a1", "the branch is taken") || refusalKey("a1", "x") == refusalKey("a2", "x") {
		t.Error("distinct reasons or attempts share a key")
	}
}

// A refusal with no cause, an older host's, reads as transient: the
// attempt stays dispatching and is retried on the same host and harness,
// though another host could take the task, with no immediate notice or end. Over
// ssh, internal/remote already reads a cause-less reply as transient
// (TestSSHCarriesARefusalsCause); the empty cause here proves the
// coordinator needs no cause to retry.
func TestACauselessRefusalRetriesTheSamePair(t *testing.T) {
	t.Parallel()
	c, devbox, _, _, task := setup(t)
	mac := twoHosts(c, devbox)
	devbox.refuse = "the tmux session engine already has a window demo-2"
	pass(t, c) // the plan is planned
	for range 3 {
		pass(t, c)
	}
	st, _ := snapshotOf(c.Service.Store)
	at := st.Attempts[st.Items[task.ID].Attempt]
	if at.Host != "devbox" || at.State != "dispatching" || at.Refusals != 3 || devbox.calls != 3 || mac.calls != 0 || len(st.Attempts) != 1 {
		t.Fatalf("after three cause-less refusals: %+v, devbox %d calls, mac %d, %d attempts", at, devbox.calls, mac.calls, len(st.Attempts))
	}
	if n := refusedNotices(t, c, task); n != 0 || len(updatesOf(t, c, task.ID, "execution-ended")) != 0 {
		t.Errorf("%d refusal notices, want none, and no end", n)
	}
	devbox.refuse = ""
	pass(t, c)
	st, _ = snapshotOf(c.Service.Store)
	if got := st.Attempts[at.ID]; got.State != "running" || got.Host != "devbox" || mac.calls != 0 {
		t.Errorf("once devbox accepts: %+v, mac %d calls", got, mac.calls)
	}
}
