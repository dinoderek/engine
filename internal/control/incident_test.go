package control

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"
)

// coord is the coordinator inside engine serve, the only incident writer.
var coord = Actor{Name: "coordinator", Role: "coordinator"}

// opened opens (or joins) the incident of class and cause on target at
// generation as the coordinator.
func opened(t *testing.T, s Service, target, generation string, ev ...string) Response {
	t.Helper()
	return call(t, s, coord, Request{Op: "incident-open", Incident: &IncidentRequest{
		IncidentKey: IncidentKey{Class: "session", Cause: "idle", Target: target, Generation: generation},
		Attempt:     generation, Evidence: &RecoveryEvidence{Summary: "quiet for 40 minutes", Refs: ev}}})
}

func incidentOp(op, id string, in IncidentRequest) Request {
	return Request{Op: op, ID: id, Incident: &in}
}

func round(key string) IncidentRequest {
	return IncidentRequest{Round: &RecoveryRound{Key: key, Harness: "fake", Policy: "rev-1"}}
}

func action(key, name, target string) IncidentRequest {
	return IncidentRequest{Action: &RecoveryAction{Key: key, Action: name, Target: target, Mode: "auto",
		Reason: "idle and receptive", Evidence: []string{"pane:tail"}, Success: "a new update"}}
}

func named(key string) IncidentRequest { return IncidentRequest{Action: &RecoveryAction{Key: key}} }

// openIncidents reads the open incidents as a coordinator pass does.
func openIncidents(t *testing.T, store *Store) []Incident {
	t.Helper()
	var out []Incident
	if err := store.Read(context.Background(), func(tx *Tx) error { out = tx.OpenIncidents(); return nil }); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestConcurrentOpensOfOneKeyShareOneIncident(t *testing.T) {
	s := service(t)
	task, _, at := running(t, s)
	const n = 8
	ids := make([]string, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			out, err := s.Execute(coord, Request{Op: "incident-open", Key: fmt.Sprintf("open-%d", i), Incident: &IncidentRequest{
				IncidentKey: IncidentKey{Class: "session", Cause: "idle", Target: task.ID, Generation: at.ID}}})
			if err != nil {
				t.Error(err)
				return
			}
			ids[i] = out.Incident.ID
		})
	}
	wg.Wait()
	slices.Sort(ids)
	if len(slices.Compact(ids)) != 1 || ids[0] == "" {
		t.Fatalf("concurrent opens made incidents %v", ids)
	}
	open := openIncidents(t, s.Store)
	if len(open) != 1 || open[0].Observations != n || open[0].State != IncidentOpen {
		t.Fatalf("open incidents %+v", open)
	}
}

func TestARepeatedObservationJoinsTheOpenIncident(t *testing.T) {
	s := service(t)
	task, _, at := running(t, s)
	first := opened(t, s, task.ID, at.ID, "pane:1", "log:1").Incident
	again := opened(t, s, task.ID, at.ID, "pane:1", "pane:2").Incident
	if again.ID != first.ID || again.Observations != 2 || again.Version != first.Version+1 {
		t.Fatalf("join %+v, first %+v", again, first)
	}
	if want := []string{"log:1", "pane:1", "pane:2"}; !slices.Equal(again.Evidence.Refs, want) {
		t.Errorf("refs %v, want %v", again.Evidence.Refs, want)
	}
	// Another generation is another incident; a closed one is never joined.
	other := opened(t, s, task.ID, "a-next").Incident
	if other.ID == first.ID {
		t.Fatal("another execution generation joined the incident")
	}
	call(t, s, coord, incidentOp("incident-close", first.ID, IncidentRequest{Reason: "recovered"}))
	if reopened := opened(t, s, task.ID, at.ID).Incident; reopened.ID == first.ID || reopened.Observations != 1 {
		t.Fatalf("a closed incident was joined: %+v", reopened)
	}
}

func TestRoundAndActionKeysAreUniqueAndReplaySafe(t *testing.T) {
	s := service(t)
	task, _, at := running(t, s)
	inc := opened(t, s, task.ID, at.ID).Incident
	start := incidentOp("incident-round-start", inc.ID, round("r1"))
	start.Key = "round/r1"
	first := call(t, s, coord, start)
	if replay := call(t, s, coord, start); replay.Incident.Version != first.Incident.Version || replay.Budget.Rounds != 1 {
		t.Fatalf("a replayed round start wrote again: %+v", replay)
	}
	reject(t, s, coord, incidentOp("incident-round-start", inc.ID, round("r1")), 409)
	end := incidentOp("incident-round-end", inc.ID, IncidentRequest{Round: &RecoveryRound{Key: "r1", Outcome: "wake", Cost: new(0.02)}})
	ended := call(t, s, coord, end).Incident
	if rd := ended.Rounds[0]; rd.Ended.IsZero() || rd.Outcome != "wake" || *rd.Cost != 0.02 || rd.Policy != "rev-1" || ended.State != IncidentOpen {
		t.Fatalf("round %+v, state %s", rd, ended.State)
	}
	reject(t, s, coord, end, 409)
	act := incidentOp("incident-action", inc.ID, action("x1", "wake", task.ID))
	act.Key = "action/x1"
	recorded := call(t, s, coord, act)
	if replay := call(t, s, coord, act); replay.Incident.Version != recorded.Incident.Version || replay.Budget.Interventions != 1 {
		t.Fatalf("a replayed action wrote again: %+v", replay.Budget)
	}
	reject(t, s, coord, incidentOp("incident-action", inc.ID, action("x1", "wait", "devbox")), 409)
	// A request key names one command only.
	act.Incident = &IncidentRequest{Action: &RecoveryAction{Key: "x2", Action: "wait", Target: "devbox", Mode: "auto"}}
	reject(t, s, coord, act, 409)
}

func TestIntentSurvivesARestartForTheNextPass(t *testing.T) {
	s := service(t)
	task, _, at := running(t, s)
	inc := opened(t, s, task.ID, at.ID).Incident
	call(t, s, coord, incidentOp("incident-round-start", inc.ID, round("r1")))
	path := s.Store.path
	if err := s.Store.Close(); err != nil {
		t.Fatal(err)
	}
	s.Store = openAt(t, path)
	open := openIncidents(t, s.Store)
	if len(open) != 1 || open[0].State != IncidentDiagnosing || open[0].Rounds[0].Key != "r1" {
		t.Fatalf("after a restart: %+v", open)
	}
	call(t, s, coord, incidentOp("incident-action", inc.ID, action("x1", "restart", task.ID)))
	if err := s.Store.Close(); err != nil {
		t.Fatal(err)
	}
	s.Store = openAt(t, path)
	open = openIncidents(t, s.Store)
	if len(open) != 1 || open[0].State != IncidentActing || open[0].Actions[0].Status != ActionIntent || open[0].Actions[0].Seen.Attempt != at.ID {
		t.Fatalf("the intent did not survive a restart: %+v", open)
	}
	call(t, s, coord, incidentOp("incident-apply", inc.ID, named("x1")))
}

func TestBudgetsCarryAcrossAReplacementAttemptUntilVerifiedProgress(t *testing.T) {
	s := service(t)
	task, _, first := running(t, s)
	inc := opened(t, s, task.ID, first.ID).Incident
	call(t, s, coord, incidentOp("incident-round-start", inc.ID, round("r1")))
	call(t, s, coord, incidentOp("incident-action", inc.ID, action("x1", "restart", task.ID)))
	call(t, s, coord, incidentOp("incident-apply", inc.ID, named("x1")))
	verified := IncidentRequest{Action: &RecoveryAction{Key: "x1", Status: ActionVerified, Result: "the session came back"}}
	call(t, s, coord, incidentOp("incident-verify", inc.ID, verified))
	call(t, s, coord, incidentOp("incident-close", inc.ID, IncidentRequest{Reason: "restarted"}))
	// The replacement attempt's incident spends the same budget.
	held := call(t, s, op, Request{Op: "task-stop", ID: task.ID}).Item
	resumed := call(t, s, op, Request{Op: "task-resume", ID: task.ID, Version: held.Version}).Item
	_, again := dispatch(t, s, *resumed)
	next := opened(t, s, task.ID, again.Attempt.ID)
	if next.Incident.ID == inc.ID || next.Budget.Rounds != 1 || next.Budget.Interventions != 1 || next.Budget.Actions["restart"] != 1 {
		t.Fatalf("budget after a replacement attempt: %+v", next.Budget)
	}
	limited := round("r1")
	limited.Limit = new(1)
	reject(t, s, coord, incidentOp("incident-round-start", next.Incident.ID, limited), 409)
	capped := action("x1", "restart", task.ID)
	capped.Limit = new(1)
	reject(t, s, coord, incidentOp("incident-action", next.Incident.ID, capped), 409)
	// Only an explicit record of verified progress resets it.
	reset := call(t, s, coord, Request{Op: "incident-progress", Incident: &IncidentRequest{
		IncidentKey: IncidentKey{Class: "session", Target: task.ID}, Reason: "the success signal was met"}})
	if b := reset.Budget; b.Rounds != 0 || b.Interventions != 0 || len(b.Actions) != 0 || b.ResetReason == "" {
		t.Fatalf("reset budget %+v", b)
	}
	if out := call(t, s, coord, incidentOp("incident-round-start", next.Incident.ID, limited)); out.Budget.Rounds != 1 {
		t.Fatalf("budget after the reset: %+v", out.Budget)
	}
}

func TestClosingSupersedesTheInterventionInFlight(t *testing.T) {
	s := service(t)
	task, _, at := running(t, s)
	inc := opened(t, s, task.ID, at.ID).Incident
	call(t, s, coord, incidentOp("incident-round-start", inc.ID, round("r1")))
	call(t, s, coord, incidentOp("incident-action", inc.ID, action("x1", "wake", task.ID)))
	closed := call(t, s, coord, incidentOp("incident-close", inc.ID, IncidentRequest{Reason: "superseded by the operator's stop"})).Incident
	a, rd := closed.Actions[0], closed.Rounds[0]
	if closed.State != IncidentClosed || a.Status != ActionSuperseded || a.Settled.IsZero() || rd.Ended.IsZero() || closed.Reason == "" {
		t.Fatalf("closed %+v", closed)
	}
	if len(openIncidents(t, s.Store)) != 0 {
		t.Fatal("a closed incident is still open")
	}
	for _, r := range []Request{
		incidentOp("incident-apply", inc.ID, named("x1")),
		incidentOp("incident-round-start", inc.ID, round("r2")),
		incidentOp("incident-close", inc.ID, IncidentRequest{Reason: "again"}),
	} {
		reject(t, s, coord, r, 409)
	}
	// The target is free for another incident's intervention.
	other := opened(t, s, task.ID, "a-next").Incident
	call(t, s, coord, incidentOp("incident-action", other.ID, action("y1", "wake", task.ID)))
}

// paneRunning is a dispatched task whose session runs with a pane key, as
// its run records it at start, and the key's private half.
func paneRunning(t *testing.T, s Service) (Item, Actor, Attempt, ed25519.PrivateKey) {
	t.Helper()
	repo, plan := repoPlan(t, s)
	task := newTask(t, s, repo.ID, plan.ID)
	approve(t, s, plan)
	worker, claimed := dispatch(t, s, task)
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Started(claimed.Attempt.ID, "@4", hex.EncodeToString(pub), ""); err != nil {
		t.Fatal(err)
	}
	return task, worker, *claimed.Attempt, priv
}

// operatorWrite is one write of the operator's to a task, and whether its
// session first asks a question on its plan.
type operatorWrite struct {
	asks  bool
	write func(t *testing.T, s Service, task Item, worker Actor, priv ed25519.PrivateKey)
}

func planQuestion(t *testing.T, s Service, task Item) Update {
	t.Helper()
	asked, _ := tx(t, s, func(tx *Tx) (Update, bool) { return tx.LatestUpdate(task.Plan, "ask") })
	return asked
}

func TestAnOperatorWriteBetweenIntentAndApplySupersedesTheIntervention(t *testing.T) {
	for name, w := range map[string]operatorWrite{
		"an answer to the session's plan question": {true, func(t *testing.T, s Service, task Item, _ Actor, _ ed25519.PrivateKey) {
			call(t, s, op, Request{Op: "reply", ReplyTo: planQuestion(t, s, task).ID, Body: "keep the fixture"})
		}},
		"pane input": {false, func(t *testing.T, s Service, _ Item, worker Actor, priv ed25519.PrivateKey) {
			call(t, s, worker, vouched(priv, worker.Attempt, "use the other fixture", time.Time{}))
		}},
		"a pane answer to the session's plan question": {true, func(t *testing.T, s Service, _ Item, worker Actor, priv ed25519.PrivateKey) {
			call(t, s, worker, vouched(priv, worker.Attempt, "keep the fixture", time.Time{}))
		}},
		"a stop": {false, func(t *testing.T, s Service, task Item, _ Actor, _ ed25519.PrivateKey) {
			call(t, s, op, Request{Op: "task-stop", ID: task.ID})
		}},
		"a message": {false, func(t *testing.T, s Service, task Item, _ Actor, _ ed25519.PrivateKey) {
			call(t, s, op, Request{Op: "say", ID: task.ID, Body: "leave it to me"})
		}},
		"a priority change": {false, func(t *testing.T, s Service, task Item, _ Actor, _ ed25519.PrivateKey) {
			call(t, s, op, Request{Op: "priority", ID: task.ID, Version: task.Version, Item: Item{Priority: "P0"}})
		}},
		"a host pause": {false, func(t *testing.T, s Service, _ Item, _ Actor, _ ed25519.PrivateKey) {
			call(t, s, op, Request{Op: "host-pause", ID: "devbox"})
		}},
		"a plan stop": {false, func(t *testing.T, s Service, task Item, _ Actor, _ ed25519.PrivateKey) {
			plan := call(t, s, op, Request{Op: "get", ID: task.Plan}).Item
			call(t, s, op, Request{Op: "stop", ID: plan.ID, Version: plan.Version})
		}},
	} {
		t.Run(name, func(t *testing.T) {
			s := service(t)
			task, worker, at, priv := paneRunning(t, s)
			if w.asks {
				call(t, s, worker, Request{Op: "ask", ID: task.Plan, Body: "which fixture?"})
			}
			call(t, s, op, Request{Op: "run", ID: task.Plan})
			task = *call(t, s, op, Request{Op: "get", ID: task.ID}).Item
			// The incident names no host: the target's attempt's host is the one paused.
			inc := opened(t, s, task.ID, at.ID).Incident
			call(t, s, coord, incidentOp("incident-action", inc.ID, action("x1", "wake", task.ID)))
			w.write(t, s, task, worker, priv)
			_, err := s.Execute(coord, Request{Op: "incident-apply", ID: inc.ID, Key: "apply/x1", Incident: &IncidentRequest{Action: &RecoveryAction{Key: "x1"}}})
			var p *Problem
			if !errors.As(err, &p) || p.Status != 409 || p.Reason != ReasonSuperseded {
				t.Fatalf("apply after %s: %v", name, err)
			}
			got := openIncidents(t, s.Store)
			if len(got) != 1 || got[0].Actions[0].Status != ActionSuperseded || got[0].State != IncidentOpen || got[0].Actions[0].Result == "" {
				t.Fatalf("after the refused apply: %+v", got)
			}
			// A retry refuses the same way and writes nothing.
			_, err = s.Execute(coord, Request{Op: "incident-apply", ID: inc.ID, Key: "apply/x1", Incident: &IncidentRequest{Action: &RecoveryAction{Key: "x1"}}})
			if !errors.As(err, &p) || p.Reason != ReasonSuperseded {
				t.Fatalf("retried apply: %v", err)
			}
		})
	}
}

// Operator writes before the intent leave the apply alone, an answer to the
// session's plan question included: newer updates elsewhere are no change.
func TestOperatorWritesBeforeTheIntentLeaveTheApplyAlone(t *testing.T) {
	s := service(t)
	task, worker, at, _ := paneRunning(t, s)
	call(t, s, op, Request{Op: "say", ID: task.ID, Body: "carry on"})
	call(t, s, worker, Request{Op: "ask", ID: task.Plan, Body: "which fixture?"})
	call(t, s, op, Request{Op: "reply", ReplyTo: planQuestion(t, s, task).ID, Body: "keep the fixture"})
	inc := opened(t, s, task.ID, at.ID).Incident
	call(t, s, coord, incidentOp("incident-action", inc.ID, action("x1", "wake", task.ID)))
	// The coordinator's own note on the task, and an unrelated plan's message, change nothing.
	call(t, s, coord, Request{Op: "say", ID: task.ID, Body: "waking the session"})
	call(t, s, op, Request{Op: "say", ID: task.Plan, Body: "plan news"})
	if got := call(t, s, coord, incidentOp("incident-apply", inc.ID, named("x1"))).Incident; got.Actions[0].Status != ActionApplied {
		t.Fatalf("applied %+v", got.Actions[0])
	}
}

// A host incident's intervention on the host is superseded by the operator's
// resume of it, as by a pause.
func TestAHostResumeBetweenIntentAndApplySupersedesTheIntervention(t *testing.T) {
	s := service(t)
	call(t, s, op, Request{Op: "host-pause", ID: "devbox"})
	inc := call(t, s, coord, Request{Op: "incident-open", Incident: &IncidentRequest{
		IncidentKey: IncidentKey{Class: "host", Cause: "unreachable", Host: "devbox", Generation: "tmux-1"}}}).Incident
	call(t, s, coord, incidentOp("incident-action", inc.ID, action("x1", "evacuate", "devbox")))
	call(t, s, op, Request{Op: "host-resume", ID: "devbox"})
	_, err := s.Execute(coord, Request{Op: "incident-apply", ID: inc.ID, Key: Secret(), Incident: &IncidentRequest{Action: &RecoveryAction{Key: "x1"}}})
	var p *Problem
	if !errors.As(err, &p) || p.Reason != ReasonSuperseded {
		t.Fatalf("apply after a resume: %v", err)
	}
}

// An operator's answer to a fleet question about the target's host, given
// between intent and apply, supersedes the intervention; the host's later
// pause and moves too.
func TestAFleetAnswerOrAHostMoveBetweenIntentAndApplySupersedesTheIntervention(t *testing.T) {
	for name, write := range map[string]func(t *testing.T, s Service, question int){
		"a fleet answer": func(t *testing.T, s Service, question int) {
			call(t, s, op, Request{Op: "reply", ReplyTo: question, Body: "Wait"})
		},
		"a host move": func(t *testing.T, s Service, _ int) {
			call(t, s, op, Request{Op: "host-move", ID: "devbox", Move: &MoveRequest{Confirm: true}})
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := service(t)
			task, _, at := running(t, s)
			call(t, s, op, Request{Op: "host-pause", ID: "devbox"})
			var question int
			edit(t, s.Store, func(tx *Tx) {
				u := tx.AppendUpdate(coord, Request{Recipient: "operator", RequiresReply: true}, "ask", "devbox is unreachable: wait or move?", s.now())
				rec := tx.Host("devbox")
				rec.Question, rec.Tasks, question = u.ID, []string{task.ID}, u.ID
				tx.PutHost("devbox", rec)
			})
			inc := opened(t, s, task.ID, at.ID).Incident
			call(t, s, coord, incidentOp("incident-action", inc.ID, action("x1", "move", task.ID)))
			host := call(t, s, coord, Request{Op: "incident-open", Incident: &IncidentRequest{
				IncidentKey: IncidentKey{Class: "host", Cause: "unreachable", Host: "devbox", Generation: "tmux-1"}}}).Incident
			write(t, s, question)
			_, err := s.Execute(coord, Request{Op: "incident-apply", ID: inc.ID, Key: Secret(), Incident: &IncidentRequest{Action: &RecoveryAction{Key: "x1"}}})
			var p *Problem
			if !errors.As(err, &p) || p.Reason != ReasonSuperseded {
				t.Fatalf("apply after %s: %v", name, err)
			}
			// The superseded intent no longer holds the host.
			call(t, s, coord, incidentOp("incident-action", host.ID, action("h1", "probe", "devbox")))
		})
	}
}

// An intervention on a host and one on an item there exclude each other, in
// either order; items on one host do not.
func TestAHostInterventionAndOneOnAnItemThereAreSerialised(t *testing.T) {
	s := service(t)
	task, _, at := running(t, s)
	repo, plan := call(t, s, op, Request{Op: "get", ID: task.Repo}).Item, call(t, s, op, Request{Op: "get", ID: task.Plan}).Item
	other := newTask(t, s, repo.ID, plan.ID)
	_, claimed := dispatch(t, s, other)
	launched(t, s, claimed.Attempt.ID)
	host := call(t, s, coord, Request{Op: "incident-open", Incident: &IncidentRequest{
		IncidentKey: IncidentKey{Class: "host", Cause: "unreachable", Host: "devbox", Generation: "tmux-1"}}}).Incident
	first := opened(t, s, task.ID, at.ID).Incident
	second := opened(t, s, other.ID, claimed.Attempt.ID).Incident
	call(t, s, coord, incidentOp("incident-action", first.ID, action("x1", "restart", task.ID)))
	call(t, s, coord, incidentOp("incident-action", second.ID, action("y1", "restart", other.ID)))
	reject(t, s, coord, incidentOp("incident-action", host.ID, action("h1", "evacuate", "devbox")), 409)
	for _, inc := range []*Incident{first, second} {
		call(t, s, coord, incidentOp("incident-close", inc.ID, IncidentRequest{Reason: "recovered"}))
	}
	call(t, s, coord, incidentOp("incident-action", host.ID, action("h1", "evacuate", "devbox")))
	reject(t, s, coord, incidentOp("incident-action", opened(t, s, task.ID, "a-next").Incident.ID, action("x2", "restart", task.ID)), 409)
}

func TestOneInterventionIsInFlightPerTarget(t *testing.T) {
	s := service(t)
	task, _, at := running(t, s)
	first := opened(t, s, task.ID, at.ID).Incident
	second := call(t, s, coord, Request{Op: "incident-open", Incident: &IncidentRequest{
		IncidentKey: IncidentKey{Class: "merge", Cause: "refresh-overdue", Target: task.ID, Generation: at.ID}}}).Incident
	call(t, s, coord, incidentOp("incident-action", first.ID, action("x1", "wake", task.ID)))
	reject(t, s, coord, incidentOp("incident-action", second.ID, action("y1", "return", task.ID)), 409)
	reject(t, s, coord, incidentOp("incident-action", first.ID, action("x2", "wait", "devbox")), 409)
	// A proposal in advise mode intervenes in nothing.
	advice := action("y1", "return", task.ID)
	advice.Action.Mode = ModeAdvise
	proposed := call(t, s, coord, incidentOp("incident-action", second.ID, advice)).Incident
	if a := proposed.Actions[0]; a.Status != ActionProposed || proposed.State != IncidentOpen {
		t.Fatalf("advice %+v in %s", a, proposed.State)
	}
	reject(t, s, coord, incidentOp("incident-apply", second.ID, named("y1")), 409)
	call(t, s, coord, incidentOp("incident-apply", first.ID, named("x1")))
	reject(t, s, coord, incidentOp("incident-action", second.ID, action("y2", "return", task.ID)), 409)
	failed := IncidentRequest{Action: &RecoveryAction{Key: "x1", Status: ActionFailed, Result: "no new update"}}
	if out := call(t, s, coord, incidentOp("incident-verify", first.ID, failed)).Incident; out.Actions[0].Status != ActionFailed || out.State != IncidentOpen {
		t.Fatalf("verified %+v", out)
	}
	call(t, s, coord, incidentOp("incident-action", second.ID, action("y2", "return", task.ID)))
}

func TestChildIncidentsCorrelateUnderAFleetIncident(t *testing.T) {
	s := service(t)
	task, _, at := running(t, s)
	fleet := call(t, s, coord, Request{Op: "incident-open", Incident: &IncidentRequest{
		IncidentKey: IncidentKey{Class: "host", Cause: "unreachable", Host: "devbox", Generation: "tmux-1"}}}).Incident
	child := call(t, s, coord, Request{Op: "incident-open", Incident: &IncidentRequest{
		IncidentKey: IncidentKey{Class: "death", Cause: "host-lost", Target: task.ID, Generation: at.ID}, Parent: fleet.ID}}).Incident
	if child.Parent != fleet.ID {
		t.Fatalf("child %+v", child)
	}
	escalated := call(t, s, coord, incidentOp("incident-escalate", fleet.ID, IncidentRequest{Reason: "devbox is unreachable"})).Incident
	if escalated.State != IncidentEscalated || escalated.Escalated.IsZero() {
		t.Fatalf("escalated %+v", escalated)
	}
	reject(t, s, coord, incidentOp("incident-escalate", fleet.ID, IncidentRequest{Reason: "again"}), 409)
	// A join keeps its parent.
	other := call(t, s, coord, Request{Op: "incident-open", Incident: &IncidentRequest{
		IncidentKey: IncidentKey{Class: "host", Cause: "tmux-lost", Host: "devbox", Generation: "tmux-1"}}}).Incident
	reject(t, s, coord, Request{Op: "incident-open", Incident: &IncidentRequest{
		IncidentKey: child.IncidentKey, Parent: other.ID}}, 409)
	// One level only: a parent is an open host incident, and only an incident
	// with a target has one.
	reject(t, s, coord, Request{Op: "incident-open", Incident: &IncidentRequest{
		IncidentKey: IncidentKey{Class: "host", Cause: "tmux-lost", Host: "devbox", Generation: "tmux-1"}, Parent: fleet.ID}}, 400)
	for _, parent := range []string{child.ID, "i999"} {
		reject(t, s, coord, Request{Op: "incident-open", Incident: &IncidentRequest{
			IncidentKey: IncidentKey{Class: "death", Cause: "other", Target: task.ID, Generation: at.ID}, Parent: parent}}, 409)
	}
	call(t, s, coord, incidentOp("incident-close", fleet.ID, IncidentRequest{Reason: "devbox answered"}))
	reject(t, s, coord, Request{Op: "incident-open", Incident: &IncidentRequest{
		IncidentKey: IncidentKey{Class: "death", Cause: "other", Target: task.ID, Generation: at.ID}, Parent: fleet.ID}}, 409)
	var under []Incident
	if err := s.Store.Read(context.Background(), func(tx *Tx) error { under = tx.IncidentsUnder(fleet.ID); return nil }); err != nil {
		t.Fatal(err)
	}
	if len(under) != 1 || under[0].ID != child.ID || under[0].State != IncidentOpen {
		t.Fatalf("children %+v", under)
	}
}

// tx reads fn's answer in one read transaction.
func tx[T any](t *testing.T, s Service, fn func(*Tx) (T, bool)) (T, bool) {
	t.Helper()
	var out T
	var ok bool
	if err := s.Store.Read(context.Background(), func(tx *Tx) error { out, ok = fn(tx); return nil }); err != nil {
		t.Fatal(err)
	}
	return out, ok
}
