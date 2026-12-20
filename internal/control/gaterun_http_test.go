package control

import (
	"context"
	"errors"
	"fmt"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/gate"
)

// gateServer serves s over HTTP and returns a client with the operator's
// credential.
func gateServer(t *testing.T, s Service) (Client, *httptest.Server) {
	t.Helper()
	token := Secret()
	server := httptest.NewServer(Handler(s, token, t.Logf))
	t.Cleanup(server.Close)
	return Client{URL: server.URL, Token: token}, server
}

// gateRefused sends r and wants a refusal with status whose message holds each
// of says.
func gateRefused(t *testing.T, c Client, r Request, status int, says ...string) {
	t.Helper()
	_, err := c.Call(context.Background(), r)
	var p *Problem
	if !errors.As(err, &p) || p.Status != status {
		t.Fatalf("%s: got %v, want HTTP %d", r.Op, err, status)
	}
	for _, s := range says {
		if !strings.Contains(p.Message, s) {
			t.Errorf("%s: %q lacks %q", r.Op, p.Message, s)
		}
	}
}

func gateSubmitted(t *testing.T, c Client, r Request) StoredGateRun {
	t.Helper()
	r.Op = "gate-submit"
	out, err := c.Call(context.Background(), r)
	if err != nil {
		t.Fatal(err)
	}
	if out.Gate == nil {
		t.Fatal("gate-submit replied with no run")
	}
	return *out.Gate
}

// Each refusal has its status, and stores nothing: an invalid record (400,
// naming its line and field), an unknown repository (404) and a record over
// 8 MiB (413); a request too long for any record is a 413 too, and one over
// 2 MiB is a 413 for any other operation.
func TestGateSubmitRefusalsStoreNothing(t *testing.T) {
	t.Parallel()
	s := service(t)
	repoPlan(t, s)
	c, _ := gateServer(t, s)
	started := time.Date(2026, 11, 7, 8, 0, 0, 0, time.UTC)
	bad := gateRecord("bad", started)
	bad.Lanes[1].Level = gate.LevelTests
	gateRefused(t, c, Request{Op: "gate-submit", Body: encoded(t, bad)}, 400, "invalid gate record", "line 3", `field "level"`)
	claims := strings.Replace(encoded(t, gateRecord("claims", started)), `"writer":`, `"task":"t9","writer":`, 1)
	gateRefused(t, c, Request{Op: "gate-submit", Body: claims}, 400, `field "task"`)
	other := gateRecord("other", started)
	other.Run.Repo = "owner/unknown"
	gateRefused(t, c, Request{Op: "gate-submit", Body: encoded(t, other)}, 404, "owner/unknown")
	huge := gateRecord("huge", started)
	huge.Run.Writer = strings.Repeat("w", gate.MaxSize)
	gateRefused(t, c, Request{Op: "gate-submit", Body: encoded(t, huge)}, 413, "at most 8388608 bytes")
	gateRefused(t, c, Request{Op: "gate-submit", Body: strings.Repeat("x", maxGateBody)}, 413)
	gateRefused(t, c, Request{Op: "say", ID: "p2", Body: strings.Repeat("x", maxBody)}, 413, "at most 2097152 bytes")
	if runs, rows := gateRunCount(t, s); runs != 0 || rows != 0 {
		t.Errorf("refusals stored %d runs and %d rows", runs, rows)
	}
}

// The operator may submit for any registered repository; an execution only
// for its own task's, whose task and attempt the stored run carries
// whatever the request names; a planner's execution for none.
func TestGateSubmitIsTheOperatorsForAnyRepoAndAnExecutionsForItsOwn(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, plan := repoPlan(t, s)
	second := *call(t, s, op, Request{Op: "create", Item: Item{Kind: "repo", Title: "Second", Slug: "owner/second", Remote: "git@example.test:owner/second.git"}}).Item
	task := newTask(t, s, repo.ID, plan.ID)
	plan = approve(t, s, plan)
	_, out := dispatch(t, s, task)
	elsewhere := newTask(t, s, repo.ID, plan.ID)
	_, other := dispatch(t, s, elsewhere)
	c, _ := gateServer(t, s)
	worker := Client{URL: c.URL, Token: out.Credential}
	started := time.Date(2026, 11, 7, 8, 0, 0, 0, time.UTC)

	own := gateSubmitted(t, worker, Request{ID: elsewhere.ID, Attempt: other.Attempt.ID, Body: encoded(t, gateRecord("own", started))})
	if own.RepoID != repo.ID || own.Task != task.ID || own.Attempt != out.Attempt.ID || own.Arrival != ArrivalSubmitted {
		t.Errorf("an execution's own run: %+v, want task %s and attempt %s", own, task.ID, out.Attempt.ID)
	}
	forSecond := gateRecord("second", started)
	forSecond.Run.Repo = second.Slug
	gateRefused(t, worker, Request{Op: "gate-submit", Body: encoded(t, forSecond)}, 403, "its own task's repository")
	unknown := gateRecord("unknown", started)
	unknown.Run.Repo = "owner/unknown"
	gateRefused(t, worker, Request{Op: "gate-submit", Body: encoded(t, unknown)}, 403)
	if got := gateSubmitted(t, c, Request{Body: encoded(t, forSecond)}); got.RepoID != second.ID || got.Task != "" || got.Attempt != "" {
		t.Errorf("the operator's run of the second repository: %+v", got)
	}

	planner := *call(t, s, op, Request{Op: "create", Item: Item{Kind: "plan", Repo: repo.ID, Title: "Planned", Body: "Agreed requirements"}}).Item
	planner = approve(t, s, planner)
	_, planned := dispatch(t, s, planner)
	gateRefused(t, Client{URL: c.URL, Token: planned.Credential}, Request{Op: "gate-submit", Body: encoded(t, gateRecord("planner", started))}, 403)
	if runs, _ := gateRunCount(t, s); runs != 2 {
		t.Errorf("%d runs stored, want 2", runs)
	}
}

// Over HTTP, the submit reply and the gate-runs read carry each run's
// verdict, its reasons and its drift.
func TestGateRepliesCarryVerdictReasonsAndDrift(t *testing.T) {
	t.Parallel()
	s, now := retentionClock(t)
	repo, _ := repoPlan(t, s)
	c, _ := gateServer(t, s)
	t0 := now.Add(-2 * time.Hour)
	var reply StoredGateRun
	for i, unit := range []float64{100, 101, 102, 103, 100, 150} {
		started := t0.Add(time.Duration(i) * 10 * time.Minute)
		sampled(t, s, started)
		reply = gateSubmitted(t, c, Request{Body: encoded(t, judgedRecord(fmt.Sprintf("run-%d", i), started, unit))})
	}
	want := []gate.Drift{{Kind: gate.KindRun, Seconds: 150, Baseline: 101, Runs: 5}, {Kind: gate.KindLane, Name: "unit", Seconds: 150, Baseline: 101, Runs: 5}}
	if j := reply.Judgement; j == nil || j.Verdict != gate.Quiet || !reflect.DeepEqual(j.Drift, want) {
		t.Errorf("the slow run's submit reply: %+v, want drift %+v", reply.Judgement, want)
	}
	if got := gateReadOf(t, c, repo.Slug)["run-5"]; !reflect.DeepEqual(got.Drift, want) {
		t.Errorf("the slow run in the read: %+v", got)
	}
	reply = gateSubmitted(t, c, Request{Body: encoded(t, judgedRecord("busy", t0.Add(51*time.Minute), 100))})
	if j := reply.Judgement; j == nil || j.Verdict != gate.Contended || len(j.Reasons) != 1 || !strings.Contains(j.Reasons[0], "overlaps 1") {
		t.Errorf("the submit reply of an overlapping run: %+v", reply.Judgement)
	}
	if got := gateReadOf(t, c, repo.Slug)["run-5"]; got.Verdict != gate.Contended || got.Drift != nil || len(got.Reasons) != 1 {
		t.Errorf("the slow run in the read, once a run overlaps it: %+v", got)
	}
}

// gateReadOf is the judgement of each run a gate-runs read returns.
func gateReadOf(t *testing.T, c Client, repo string) map[string]gate.Judgement {
	t.Helper()
	read, err := c.Call(context.Background(), Request{Op: "gate-runs", ID: repo})
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]gate.Judgement{}
	for _, r := range read.GateRuns {
		out[r.Run.Run] = *r.Judgement
	}
	return out
}
