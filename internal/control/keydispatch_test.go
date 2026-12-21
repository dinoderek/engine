package control

import (
	"fmt"
	"strings"
	"testing"
)

func runningKeyed(t *testing.T) (Service, Response) {
	t.Helper()
	s := service(t)
	s.CheckAPIKey = keyCheck
	s.CheckAPIKeyHost = func(key, harness, host string) error {
		if host == "mac" {
			return fmt.Errorf("out of scope")
		}
		return keyCheck(key, harness)
	}
	repo, plan := repoPlan(t, s)
	task := call(t, s, op, Request{Op: "create", PinReason: "Operator selected the test harness", Item: keyedTask(repo.ID, plan.ID, "k")}).Item
	approve(t, s, plan)
	out := call(t, s, op, Request{Op: "claim", ID: task.ID, Body: "devbox", State: "codex"})
	launched(t, s, out.Attempt.ID)
	return s, out
}

func TestKeyedMovesRejectBeforeEndingTheAttempt(t *testing.T) {
	t.Parallel()
	s, started := runningKeyed(t)
	f := readFleet()
	f.Hosts[1].Unreachable = ""
	f.Hosts[1].APIKeys = []APIKeyStatus{{Name: "k", Harness: "codex", Ready: true}}
	s.Hosts = func() HostStatus { return f }
	id := started.Item.ID
	for _, tc := range []struct {
		op, id string
		move   MoveRequest
		want   string
	}{
		{"task-move", id, MoveRequest{Host: "mac"}, "out of scope"},
		{"task-move", id, MoveRequest{Host: "spare"}, "spare: host does not advertise"},
		{"task-move", id, MoveRequest{Host: "spare", Harness: "claude"}, "pinned to harness"},
		{"host-move", "devbox", MoveRequest{Confirm: true}, "spare: host does not advertise"},
	} {
		p := refused(t, s, Request{Op: tc.op, ID: tc.id, Move: &tc.move})
		if p.Status != 409 || !strings.Contains(p.Message, tc.want) || !strings.Contains(p.Message, `"k"`) {
			t.Errorf("%s: got %d %s, want 409 with %q and key", tc.op, p.Status, p.Message, tc.want)
		}
	}
	if st := mustSnapshot(t, s); st.Attempts[started.Attempt.ID].State != "running" || st.Items[id].Version != started.Item.Version || st.tx().Host("devbox").Paused {
		t.Fatal("a refused move changed the source task or host")
	}
	f.Hosts[2].APIKeys = []APIKeyStatus{{Name: "k", Harness: "codex", Ready: true}}
	out := call(t, s, op, Request{Op: "host-move", ID: "devbox", Move: &MoveRequest{}})
	if len(out.Host.Moved) != 1 || out.Host.Moved[0] != id {
		t.Fatalf("compatible evacuation: %+v", out.Host)
	}
	next := call(t, s, op, Request{Op: "claim", ID: id, Body: "spare", State: "codex"}).Attempt
	if next.APIKeyName != "k" || next.Host != "spare" {
		t.Fatalf("moved attempt: %+v", next)
	}
}

func TestStoppedKeyedTaskResumesWithItsSnapshotAfterACardEdit(t *testing.T) {
	t.Parallel()
	s, started := runningKeyed(t)
	id := started.Item.ID
	stopped := call(t, s, op, Request{Op: "task-stop", ID: id}).Item
	edited := call(t, s, op, Request{Op: "edit", ID: id, Version: stopped.Version, Item: keyedTask("", "", "k2")}).Item
	call(t, s, op, Request{Op: "task-resume", ID: id})
	out := call(t, s, op, Request{Op: "claim", ID: id, Body: "devbox", State: "codex"})
	if edited.APIKeyName != "k2" || out.Attempt.APIKeyName != "k" {
		t.Fatalf("edited card %+v, recovered attempt %+v", edited, out.Attempt)
	}
}

func TestKeyedLimitNeitherSetsNorLiftsASubscriptionLimit(t *testing.T) {
	t.Parallel()
	at := Attempt{ID: "a1", State: "ended", APIKeyName: "k", Limited: true, Ended: readFleet().At}
	wrote := func(string) bool { return true }
	if _, ok := harnessLimit(wrote, "devbox", "codex", []Attempt{at}); ok {
		t.Fatal("the keyed limit gated the subscription")
	}
	sub := Attempt{ID: "a2", State: "ended", Limited: true, Ended: at.Ended}
	recovered := Attempt{ID: "a3", APIKeyName: "k", State: "running", Started: sub.Ended.Add(1)}
	l, ok := harnessLimit(wrote, "devbox", "codex", []Attempt{sub, recovered})
	if !ok || l.Attempt != sub.ID || l.Live || l.Probes != 0 {
		t.Fatalf("the keyed claim changed the subscription limit: %+v", l)
	}
}

func TestAGroupedSubscriptionMoveLeavesKeyedLaunchesEligible(t *testing.T) {
	t.Parallel()
	s, tasks := onClaude(t)
	st := mustSnapshot(t, s)
	keyed := st.Items[tasks[4].ID].Attempt
	editAttempt(t, s.Store, keyed, func(at *Attempt) { at.APIKeyName = "k" })
	read := several(tasks[0].ID, tasks[3].ID)
	sawLimits(t, s, read)
	q := fleetQuestions(mustSnapshot(t, s))[0]
	call(t, s, op, Request{Op: "resolve", ReplyTo: q.ID, Body: q.Choices[1]})
	sawLimits(t, s, read)
	st = mustSnapshot(t, s)
	if at := st.Attempts[keyed]; at.State != "running" {
		t.Fatalf("the subscription move ended the keyed attempt: %+v", at)
	}
	for _, id := range read.Tasks {
		if at := st.Attempts[st.Items[id].Attempt]; at.Reason != EndMoved {
			t.Fatalf("the subscription move did not move %s: %+v", id, at)
		}
	}
	s.CheckAPIKey = keyCheck
	item := keyedTask(tasks[0].Repo, tasks[0].Plan, "k")
	pending := call(t, s, op, Request{Op: "create", PinReason: "Operator selected the test harness", Item: item}).Item
	claim := Request{Op: "claim", ID: pending.ID, Body: "devbox", State: "codex"}
	if at := call(t, s, op, claim).Attempt; at.APIKeyName != "k" {
		t.Fatalf("reserved %+v", at)
	}
	call(t, s, op, Request{Op: "host-pause", ID: "devbox"})
	pending = call(t, s, op, Request{Op: "create", PinReason: "Operator selected the test harness", Item: item}).Item
	claim.ID = pending.ID
	reject(t, s, op, claim, 409)
}
