package controlrun

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/session"
)

func keyedCoordinator(t *testing.T) (*Coordinator, *host, control.Item) {
	t.Helper()
	c, h, _, _, task := setup(t)
	c.Config.APIKeys = map[string]hosts.APIKey{"project": {Hosts: []string{"devbox"}, Harnesses: []string{"claude"}}}
	c.Board = &HostBoard{}
	c.Service.Hosts, c.Service.PlacementWait = c.Board.Status, c.Board.PlacementWait
	c.Service.CheckAPIKey = c.Config.CheckAPIKey
	task.Harness, task.APIKeyName = "claude", "project"
	mutate(t, c.Service.Store, func(tx *control.Tx) error { tx.PutItem(task); return nil })
	return c, h, task
}

func TestKeyedTaskWaitsForAHostThatAdvertisesReadiness(t *testing.T) {
	t.Parallel()
	c, h, task := keyedCoordinator(t)
	pass(t, c) // plan becomes planned
	pass(t, c)
	if h.calls != 0 {
		t.Fatal("an older host took a keyed task")
	}
	shown, err := c.Service.Execute(control.Actor{Role: "operator"}, control.Request{Op: "get", ID: task.ID})
	if err != nil || shown.Item.APIKeyName != "project" || !strings.Contains(shown.Item.Status, `devbox does not advertise readiness for api key "project"`) {
		t.Fatalf("task status: %+v, %v", shown.Item, err)
	}
	h.status.APIKeys = []hostops.KeyStatus{{Name: "project", Harness: "claude", Ready: true}}
	pass(t, c)
	at := currentKeyedAttempt(t, c, task)
	if at.APIKeyName != "project" || h.launches[at.RunID].Spawn.APIKeyName != "project" || at.Host != "devbox" || at.State != "running" {
		t.Fatalf("task attempt %+v, %d launches", at, len(h.launches))
	}
	fleet := c.Board.Status()
	if len(fleet.Hosts) != 1 || len(fleet.Hosts[0].APIKeys) != 1 || !fleet.Hosts[0].APIKeys[0].Ready {
		t.Fatalf("fleet readiness: %+v", fleet)
	}
}

func currentKeyedAttempt(t *testing.T, c *Coordinator, task control.Item) control.Attempt {
	t.Helper()
	st, err := snapshotOf(c.Service.Store)
	if err != nil {
		t.Fatal(err)
	}
	return st.Attempts[st.Items[task.ID].Attempt]
}

func TestKeyedReplayAndRetryKeepTheRecordedKey(t *testing.T) {
	t.Parallel()
	c, h, task := keyedCoordinator(t)
	h.status.APIKeys = []hostops.KeyStatus{{Name: "project", Harness: "claude", Ready: true}}
	pass(t, c)
	out, err := c.Service.Dispatch(task, "devbox", "claude", control.RuleCard, "reserved-before-crash")
	if err != nil {
		t.Fatal(err)
	}
	// Model a task field differing from the execution snapshot persisted
	// before the coordinator restarted. Replay must consult the snapshot.
	mutate(t, c.Service.Store, func(tx *control.Tx) error {
		item, _ := tx.Item(task.ID)
		item.APIKeyName = "other"
		tx.PutItem(item)
		return nil
	})
	h.refuse, h.refuseCause = `host devbox cannot run a session on api key "project": key was revoked`, hostops.CauseConfig
	pass(t, c)
	at := currentKeyedAttempt(t, c, task)
	if at.ID != out.Attempt.ID || at.APIKeyName != "project" || at.Reason != control.EndRefused || !strings.Contains(at.Refusal, "revoked") {
		t.Fatalf("replayed refusal: %+v", at)
	}
	updates := updatesOf(t, c, task.ID, "say")
	if len(updates) != 1 || !strings.Contains(updates[0].Body, `host devbox cannot run a session on api key "project"`) {
		t.Fatalf("refusal updates %+v", updates)
	}
	now := c.Service.Now().Add(control.RefusedHold)
	c.Service.Now = func() time.Time { return now }
	h.refuse = ""
	pass(t, c)
	retried := currentKeyedAttempt(t, c, task)
	if retried.ID == at.ID || retried.APIKeyName != "project" || h.launches[retried.RunID].Spawn.APIKeyName != "project" {
		t.Fatalf("retried %+v, %d launches", retried, len(h.launches))
	}
}

func TestReservedKeyedDispatchDoesNotReplayOnAnOlderHost(t *testing.T) {
	t.Parallel()
	c, h, task := keyedCoordinator(t)
	pass(t, c)
	if _, err := c.Service.Dispatch(task, "devbox", "claude", control.RuleCard, "reserved-before-upgrade"); err != nil {
		t.Fatal(err)
	}
	pass(t, c)
	at := currentKeyedAttempt(t, c, task)
	if h.calls != 0 || at.Reason != control.EndRefused || !strings.Contains(at.Refusal, "devbox does not advertise") {
		t.Fatalf("replayed on an older host: %d calls, %+v", h.calls, at)
	}
}

func TestKeyedLimitDeathStaysOnTheAttempt(t *testing.T) {
	t.Parallel()
	c, h, task := keyedCoordinator(t)
	h.status.APIKeys = []hostops.KeyStatus{{Name: "project", Harness: "claude", Ready: true}}
	pass(t, c)
	pass(t, c)
	h.status.Windows = nil
	h.status.Runs[0].Limit = &hostops.RunLimit{ResetsAt: c.now().Add(time.Hour).Unix()}
	pass(t, c)
	got := currentKeyedAttempt(t, c, task)
	if !got.Limited || got.APIKeyName != "project" || got.ResetsAt != h.status.Runs[0].Limit.ResetsAt {
		t.Fatalf("limit was not kept on the keyed attempt: %+v", got)
	}
	if err := read(c.Service.Store, func(tx *control.Tx) error {
		if limits := control.HarnessLimits(tx); len(limits) != 0 {
			t.Errorf("keyed death changed subscription limits: %+v", limits)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	updates := updatesOf(t, c, task.ID, "say")
	if len(updates) != 1 || !strings.Contains(updates[0].Body, `devbox using api key "project"`) || strings.Contains(updates[0].Body, "no task starts") {
		t.Fatalf("keyed limit updates: %+v", updates)
	}
}

func TestUncertainKeyedReplayShowsTheWaitWithoutReleasingTheReservation(t *testing.T) {
	t.Parallel()
	c, h, task := keyedCoordinator(t)
	pass(t, c)
	out, err := c.Service.Dispatch(task, "devbox", "claude", control.RuleCard, "reserved-with-launch-in-flight")
	if err != nil {
		t.Fatal(err)
	}
	id := out.Attempt.ID
	if _, err := c.Service.CheckDispatch(task.ID, id); err != nil {
		t.Fatal(err)
	}
	pass(t, c)
	operator := control.Actor{Role: "operator"}
	const reason = `devbox does not advertise readiness for api key "project"`
	if at := currentKeyedAttempt(t, c, task); at.ID != id || at.State != "dispatching" || !at.Launching || h.calls != 0 {
		t.Fatalf("reservation after losing key readiness: %+v, %d launch calls", at, h.calls)
	}
	shown, err := c.Service.Execute(operator, control.Request{Op: "get", ID: task.ID})
	if err != nil || !strings.Contains(shown.Item.Status, reason) {
		t.Fatalf("task read: %+v, %v", shown.Item, err)
	}
	attempts, err := c.Service.Execute(operator, control.Request{Op: "attempts", ID: task.ID})
	if err != nil || len(attempts.Attempts) != 1 || !strings.Contains(attempts.Attempts[0].ReplayWait, reason) {
		t.Fatalf("attempt read: %+v, %v", attempts.Attempts, err)
	}
	h.status.APIKeys = []hostops.KeyStatus{{Name: "project", Harness: "claude", Ready: true}}
	pass(t, c)
	if at := currentKeyedAttempt(t, c, task); at.ID != id || at.State != "running" || at.ReplayWait != "" || h.calls != 1 {
		t.Fatalf("recovered reservation: %+v, %d launch calls", at, h.calls)
	}
}

func TestKeyedReplayReportsWhenItsReservedHostCannotBeChecked(t *testing.T) {
	t.Parallel()
	c, h, task := keyedCoordinator(t)
	pass(t, c)
	out, err := c.Service.Dispatch(task, "devbox", "claude", control.RuleCard, "reserved-while-host-unreadable")
	if err != nil {
		t.Fatal(err)
	}
	id := out.Attempt.ID
	if _, err := c.Service.CheckDispatch(task.ID, id); err != nil {
		t.Fatal(err)
	}
	configured := c.Config.Hosts["devbox"]
	for _, step := range []struct {
		setup func()
		want  string
	}{
		{func() { h.outage = true }, "could not read the host status"},
		{func() { h.outage, h.status.RunsError = false, "/private/fixture/run.json" }, "could not read the host run records"},
		{func() { delete(c.Config.Hosts, "devbox") }, "no longer configured"},
	} {
		step.setup()
		pass(t, c)
		if _, configured := c.Config.Hosts["devbox"]; configured {
			wantStuck(t, c, "one failed read: "+step.want)
		} else {
			wantStuck(t, c, step.want, task.ID+"/blocked")
		}
		at := currentKeyedAttempt(t, c, task)
		if at.ID != id || at.State != "dispatching" || !at.Launching || h.calls != 0 {
			t.Fatalf("reservation changed: %+v, %d launch calls", at, h.calls)
		}
		for _, want := range []string{"devbox", "project", step.want} {
			if !strings.Contains(at.ReplayWait, want) || strings.Contains(at.ReplayWait, "/private") {
				t.Fatalf("replay wait %q, want %q without file paths", at.ReplayWait, want)
			}
		}
	}
	c.Config.Hosts["devbox"] = configured
	h.status.RunsError = ""
	h.status.APIKeys = []hostops.KeyStatus{{Name: "project", Harness: "claude", Ready: true}}
	pass(t, c)
	if at := currentKeyedAttempt(t, c, task); at.ID != id || at.State != "running" || at.ReplayWait != "" || h.calls != 1 {
		t.Fatalf("restored host did not recover the attempt: %+v, %d launch calls", at, h.calls)
	}
}

// A keyed dispatch its host was read to refuse stays stuck while that host
// then goes unread.
func TestAKeyedDispatchStaysStuckThroughAMissedRead(t *testing.T) {
	t.Parallel()
	c, h, task := keyedCoordinator(t)
	pass(t, c)
	out, err := c.Service.Dispatch(task, "devbox", "claude", control.RuleCard, "reserved-with-an-unready-key")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Service.CheckDispatch(task.ID, out.Attempt.ID); err != nil {
		t.Fatal(err)
	}
	for _, outage := range []bool{false, true, true, false} {
		h.outage = outage
		pass(t, c)
		wantStuck(t, c, fmt.Sprintf("host unread %v", outage), task.ID+"/blocked")
		later(c, time.Minute)
	}
}

func TestKeyedAPIRejectionIsVisibleAndClearsAfterSuccessfulTurn(t *testing.T) {
	t.Parallel()
	c, h, task := keyedCoordinator(t)
	h.status.APIKeys = []hostops.KeyStatus{{Name: "project", Harness: "claude", Ready: true}}
	pass(t, c)
	pass(t, c)
	w := &h.status.Windows[0]
	run := &h.status.Runs[0]
	w.State, w.KeyAuth, run.KeyAuth = session.StateWaiting, session.KeyAuthRejected, session.KeyAuthRejected
	pass(t, c)
	if at := currentKeyedAttempt(t, c, task); !at.APIKeyRejected || at.State != "running" || at.Host != "devbox" || at.APIKeyName != "project" {
		t.Fatalf("attempt did not retain the keyed API rejection: %+v", at)
	}
	shown, err := c.Service.Execute(control.Actor{Role: "operator"}, control.Request{Op: "get", ID: task.ID})
	const want = `API rejected the credential (api key "project" on devbox)`
	if err != nil || shown.Item.Status != want || !c.Board.Status().Hosts[0].Windows[0].APIKeyRejected {
		t.Fatalf("task and fleet status: %+v, %v", shown.Item, err)
	}
	w.KeyAuth, run.KeyAuth = "", ""
	pass(t, c)
	if !currentKeyedAttempt(t, c, task).APIKeyRejected {
		t.Fatal("a missing turn observation cleared the API rejection")
	}
	w.KeyAuth, run.KeyAuth = session.KeyAuthAccepted, session.KeyAuthAccepted
	pass(t, c)
	if currentKeyedAttempt(t, c, task).APIKeyRejected || c.Board.Status().Hosts[0].Windows[0].APIKeyRejected || h.calls != 1 {
		t.Fatal("a successful turn did not clear the rejection on the same attempt")
	}
}

func TestKeyedAuthFailureFromGoneWindowSurvivesOnItsExactAttempt(t *testing.T) {
	t.Parallel()
	c, h, task := keyedCoordinator(t)
	h.status.APIKeys = []hostops.KeyStatus{{Name: "project", Harness: "claude", Ready: true}}
	pass(t, c)
	pass(t, c)
	at := currentKeyedAttempt(t, c, task)
	h.status.Windows = nil
	h.status.Runs[0].KeyAuth = session.KeyAuthRejected
	h.status.Runs[0].PaneTail = "untrusted provider text sent by an older host"
	pass(t, c)
	st, err := snapshotOf(c.Service.Store)
	if err != nil {
		t.Fatal(err)
	}
	if ended := st.Attempts[at.ID]; !ended.APIKeyRejected || ended.Tail != "" || ended.State != "ended" {
		t.Fatalf("ended attempt %+v", ended)
	}
}
