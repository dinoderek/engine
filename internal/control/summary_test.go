package control

import (
	"slices"
	"strings"
	"testing"
)

func TestSummaryListsEveryOpenQuestionAndNoNotice(t *testing.T) {
	t.Parallel()
	w := newAggregateWorld(t)
	for _, actor := range []Actor{w.worker, w.planner, coordinatorActor} {
		reject(t, w.s, actor, Request{Op: "summary"}, 403)
	}
	edit(t, w.s.Store, func(tx *Tx) {
		for i := 100; i < 400; i++ {
			tx.PutUpdate(Update{ID: i, Kind: "say", Recipient: "operator", Body: "Ordinary update"})
		}
		put(tx, Update{ID: 400, Item: w.plan.ID, Kind: "say", Recipient: "operator", Body: "Session stalled", Parts: Parts{Notice: NoticeSession}},
			Update{ID: 401, Host: "mac", Kind: "ask", Recipient: "operator", RequiresReply: true, Body: "Move?",
				Choices: []string{"Move", "Wait"}, Recommended: new(1)},
			Update{ID: 402, Item: w.plan.ID, Task: w.running.ID, Kind: "ask", Recipient: "operator", RequiresReply: true,
				Parts: Parts{Lead: "Retry?", Detail: "Long evidence"}},
			Update{ID: 403, Kind: "reply", ReplyTo: 402, Body: "Checking"})
	})
	got := call(t, w.s, op, Request{Op: "summary"}).Summary
	if len(got.Attention) != 3 || got.Attention[0].Question != w.question.ID || got.Attention[1].Target != "mac" ||
		got.Attention[1].Recommend != "Wait" || got.Attention[2].Target != w.plan.Name+" / "+w.running.Name ||
		got.Attention[2].Reason != "Retry?" {
		t.Fatalf("attention: %+v", got.Attention)
	}
	call(t, w.s, op, Request{Op: "resolve", ReplyTo: w.question.ID, Body: "Yes"})
	if next := call(t, w.s, op, Request{Op: "summary"}).Summary; next.Attention[0].Question != 401 {
		t.Fatalf("resolved question still present: %+v", next.Attention)
	}
}

func TestSummaryGroupsStartedSessionsByPlan(t *testing.T) {
	t.Parallel()
	s := service(t)
	s.Observe = func(id string) Observation {
		return Observation{State: map[string]string{"a1": "working", "a2": "waiting", "a3": "limited", "a4": "exited"}[id]}
	}
	edit(t, s.Store, func(tx *Tx) {
		tx.PutItem(Item{ID: "r1", Kind: "repo", Slug: "example/app", Instructions: new("Private instructions")})
		tx.PutItem(Item{ID: "p2", Kind: "plan", Repo: "r1", State: "planned", Title: "Search", Body: "Long requirements"})
		tx.PutItem(Item{ID: "p3", Kind: "plan", Repo: "r1", State: "approved", Attempt: "a3", Coordinating: true})
		tx.PutItem(Item{ID: "p4", Kind: "plan", Repo: "r1", State: "planned", Coordinating: true})
		tx.PutItem(Item{ID: "p9", Kind: "plan", Repo: "r1", State: "planned", After: []string{"p2"}})
		tx.PutItem(Item{ID: "t5", Kind: "task", Plan: "p2", State: "running", Attempt: "a1", Title: "Index"})
		tx.PutItem(Item{ID: "t6", Kind: "task", Plan: "p2", State: "in-review", Attempt: "a2", PR: "review-url"})
		tx.PutItem(Item{ID: "t7", Kind: "task", Plan: "p2", State: "done"})
		tx.PutItem(Item{ID: "t8", Kind: "task", Plan: "p4", State: "running", Attempt: "a4"})
		for id, item := range map[string]string{"a1": "t5", "a2": "t6", "a3": "p3", "a4": "t8"} {
			tx.PutAttempt(Attempt{ID: id, Item: item, State: "running", Host: "devbox", Started: s.now(), Tail: "private tail"})
		}
		tx.PutQueueEntry(QueueEntry{Task: "t6", Repo: "r1", Phase: QueueCheck, Reason: "CI pending"})
		tx.PutUpdate(Update{ID: 1, Item: "t5", Kind: "say", At: s.now(), Body: "Index built"})
	})
	got := call(t, s, op, Request{Op: "summary"}).Summary
	if len(got.Running) != 2 || len(got.Pending) != 2 || got.Pending[0].ID != "p4" || len(got.Attention) != 0 ||
		!slices.Contains(got.Pending[1].Waiting, "waiting on app-p2 Search (planned, coordination off)") {
		t.Fatalf("summary: %+v", got)
	}
	p := got.Running[0]
	if p.Coordinating || p.Status != "executing" || p.Done != 1 || p.Total != 3 || p.Repo != "example/app" ||
		len(p.Sessions) != 2 || p.Sessions[0].Title != "Index" || !strings.Contains(p.Sessions[0].Progress, "Index built") ||
		p.Sessions[1].PR != "review-url" || !strings.Contains(p.Sessions[1].Progress, "CI pending") ||
		got.Running[1].Sessions[0].State != "planning" {
		t.Fatalf("sessions: %+v", got.Running)
	}
	for _, private := range []string{"Long requirements", "Private instructions", "private tail"} {
		if strings.Contains(Encode(got), private) {
			t.Errorf("included %q", private)
		}
	}
}

func TestPendingPlansExplainOutstandingWaits(t *testing.T) {
	t.Parallel()
	s := service(t)
	s.PlacementWait = func(Item) string { return "no ready host" }
	edit(t, s.Store, func(tx *Tx) {
		tx.PutItem(Item{ID: "p1", Kind: "plan", State: "done"})
		tx.PutItem(Item{ID: "p2", Kind: "plan", State: StateCancelled})
		tx.PutItem(Item{ID: "p3", Kind: "plan", State: "prepare"})
		tx.PutItem(Item{ID: "p4", Kind: "plan", State: "planned", After: []string{"p1", "p3", "t10", "t11", "t15"}})
		tx.PutItem(Item{ID: "p5", Kind: "plan", State: "planned", Coordinating: true})
		tx.PutItem(Item{ID: "p6", Kind: "plan", State: "approved", After: []string{"p1"}})
		tx.PutItem(Item{ID: "p7", Kind: "plan", State: "planned", Coordinating: true, Delivery: DeliveryPlan, Integration: &Integration{Tip: "tip", Missing: true}})
		tx.PutItem(Item{ID: "p8", Kind: "plan", State: "approved", Coordinating: true})
		tx.PutItem(Item{ID: "t10", Kind: "task", State: "done", Plan: "p7", Integrated: &TaskIntegration{}})
		tx.PutItem(Item{ID: "t11", Kind: "task", State: "todo", Plan: "p5", Held: true})
		tx.PutItem(Item{ID: "t12", Kind: "task", State: "failed", Plan: "p5"})
		tx.PutItem(Item{ID: "t13", Kind: "task", State: "todo", Plan: "p5", Depends: []string{"t10"}})
		tx.PutItem(Item{ID: "t14", Kind: "task", State: "todo", Plan: "p5", APIKeyName: "key"})
		tx.PutItem(Item{ID: "t15", Kind: "task", State: StateCancelled, Plan: "p5", Held: true}) // stopped, then dropped
		tx.PutIncident(Incident{ID: "i1", IncidentKey: IncidentKey{Target: "t12", Cause: "session-stalled", Class: "session"}})
	})
	got := call(t, s, op, Request{Op: "summary"}).Summary
	if len(got.Running) != 0 || len(got.Pending) != 6 || !slices.Equal(stuckIDs(got), []string{"p7 branch", "t12 failed"}) {
		t.Fatalf("summary: %+v", got)
	}
	wants := [][]string{
		{"awaiting approval"},
		{"p4 has no task left: add one, restore one or drop the plan", "waiting on p3 (prepare)", "waiting on t10 (awaiting delivery of p7)", "waiting on t11 (held)", "waiting on t15 (dropped)"},
		{"t11 held", "t12 failed", "waiting on t10 (awaiting delivery of p7)", "t14 no ready host"},
		{"prerequisites met, awaiting start"}, {"p7 has no single final task, so its delivery waits: every task left is integrated, and none delivers them", "p7 integration branch missing"}, {"awaiting dispatch"},
	}
	for i, want := range wants {
		if p := got.Pending[i]; !slices.Equal(p.Waiting, want) {
			t.Errorf("%s waits %v, want %v", p.ID, p.Waiting, want)
		}
	}
}

func TestSummarySeparatesDispatchFromRunning(t *testing.T) {
	t.Parallel()
	s := service(t)
	_, p := repoPlan(t, s)
	task := newTask(t, s, p.Repo, p.ID)
	approve(t, s, p)
	_, res := dispatch(t, s, task)
	before := call(t, s, op, Request{Op: "summary"}).Summary
	if len(before.Running) != 0 || !strings.Contains(Encode(before.Pending), "dispatching on devbox") {
		t.Fatal(before)
	}
	edit(t, s.Store, func(tx *Tx) {
		at := tx.attempt(res.Attempt.ID)
		at.Refusals, at.Refusal = 2, "missing tool"
		tx.PutAttempt(at)
	})
	after := call(t, s, op, Request{Op: "summary"}).Summary
	if len(after.Attention) != 0 || !strings.Contains(Encode(after.Pending), "missing tool") {
		t.Fatal(after)
	}
}

func TestSummarySkipsAFinishedPlannerAndListsWhatIsStuck(t *testing.T) {
	t.Parallel()
	s := service(t)
	edit(t, s.Store, func(tx *Tx) {
		tx.PutItem(Item{ID: "p1", Kind: "plan", State: "planned", Attempt: "a1", Coordinating: true})
		tx.PutAttempt(Attempt{ID: "a1", Item: "p1", State: "running"})
		tx.PutItem(Item{ID: "t4", Kind: "task", Plan: "p1", State: "done"})
		tx.PutItem(Item{ID: "p2", Kind: "plan", State: "planned", After: []string{"p3"}})
		tx.PutItem(Item{ID: "p3", Kind: "plan", State: "planned"})
		tx.AppendMessage(coordinatorActor, Request{ID: "p1", Recipient: "operator"}, "say",
			NoticeOf(NoticeStuck, "Plan lint failed.", "details", "engine lint p1"), s.now())
		tx.putCauses("p1", []Cause{{Item: "p1", Reason: StuckFailed, Key: "lint", Text: "Its plan lint failed.", Next: "engine lint p1"}}, s.now())
	})
	startWaiting(t, s)
	for _, state := range []string{"exited", "unknown"} {
		s.Observe = func(string) Observation { return Observation{State: state} }
		got := call(t, s, op, Request{Op: "summary"}).Summary
		if len(got.Running) != 0 || len(got.Pending) != 3 || len(got.Attention) != 2 ||
			!strings.Contains(Encode(got.Pending[0]), "needs attention, as above") || got.Attention[0].Next != "engine lint p1" ||
			got.Attention[0].Stuck != StuckFailed || got.Attention[1].Stuck != StuckBlocked || !strings.Contains(Encode(got.Pending[1]), "coordination off") {
			t.Fatalf("planner %s: %+v", state, got)
		}
	}
}

func TestSummaryDistinguishesMovesAndConfigurationRefusalsFromCrashes(t *testing.T) {
	t.Parallel()
	s := service(t)
	edit(t, s.Store, func(tx *Tx) {
		tx.PutItem(Item{ID: "p1", Kind: "plan", State: "planned", Coordinating: true})
		tx.PutItem(Item{ID: "t2", Kind: "task", Plan: "p1", State: "running", Attempt: "a2"})
		tx.PutAttempt(Attempt{ID: "a2", Item: "t2", State: "ended", Reason: EndMoved, MoveHost: "mac"})
		tx.PutItem(Item{ID: "t3", Kind: "task", Plan: "p1", State: "todo", Attempt: "a3"})
		tx.PutAttempt(Attempt{ID: "a3", Item: "t3", State: "ended", Reason: EndRefused, Host: "box", Refusal: "missing tool"})
		tx.PutItem(Item{ID: "t4", Kind: "task", Plan: "p1", State: "todo", Attempt: "a4", Held: true})
		tx.PutAttempt(Attempt{ID: "a4", Item: "t4", State: "ended", Reason: EndRefused, Ending: EndStopped})
	})
	got := call(t, s, op, Request{Op: "summary"}).Summary
	if len(got.Running) != 0 || len(got.Pending) != 1 || len(got.Attention) != 0 || strings.Contains(Encode(got), "exited") ||
		!slices.Contains(got.Pending[0].Waiting, "t3 launch refused on box: missing tool") ||
		!slices.Contains(got.Pending[0].Waiting, "t2 awaiting dispatch on host mac") {
		t.Fatalf("summary: %+v", got)
	}
}

// stuckIDs are the item and reason of each stuck entry of got.
func stuckIDs(got *WorkSummary) []string {
	var out []string
	for _, a := range got.Attention {
		if a.Stuck != "" {
			out = append(out, strings.TrimSpace(a.Target)+" "+a.Stuck)
		}
	}
	return out
}
