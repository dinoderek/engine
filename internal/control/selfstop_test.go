package control

import (
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

const why = "The operator said: pause the whole plan"

func stopSelf(id string) Request { return Request{Op: "task-stop", ID: id, Body: why} }
func stopPlan(id string) Request { return Request{Op: "stop", ID: id, Body: why} }

func TestASessionStopsItsOwnTask(t *testing.T) {
	t.Parallel()
	s := service(t)
	task, worker, _ := repairing(t, s)
	out := call(t, s, worker, stopSelf(task.ID))
	if out.Item.ID != task.ID || out.Item.State != "todo" || !out.Item.Held || out.Attempt.State != "ended" || out.Attempt.Reason != EndStopped || !out.Attempt.Shelved() {
		t.Fatalf("the stop: %+v, attempt %+v", out.Item, out.Attempt)
	}
	if u := out.Updates[0]; u.Kind != "execution-ended" || u.Author != worker.Name || !strings.Contains(u.Body, "its own session stopped the task") || !strings.Contains(u.Body, why) {
		t.Fatalf("its update: %+v", u)
	}
	if !itemOf(t, s, task.Plan).Coordinating {
		t.Error("a task stop stopped the plan")
	}
	n := notes(mustSnapshot(t, s), task.ID)
	if len(n) != 1 || n[0].Next != "engine task resume "+task.ID || !strings.Contains(n[0].Detail, why) || !strings.Contains(n[0].Detail, "No other task") {
		t.Fatalf("notices: %+v", n)
	}
	reject(t, s, op, Request{Op: "claim", ID: task.ID, Body: "devbox", State: "claude"}, 409)
	reject(t, s, worker, Request{Op: "say", ID: task.ID, Body: "still here"}, 403)
}

func TestASessionStopsItsPlanAndItsOwnTaskTogether(t *testing.T) {
	t.Parallel()
	s := service(t)
	task, worker, idle := repairing(t, s)
	sibling, _ := working(t, s, newTask(t, s, task.Repo, task.Plan))
	out := call(t, s, worker, stopPlan(task.Plan))
	if out.Item.ID != task.Plan || out.Item.Coordinating || out.Item.StoppedAt.IsZero() || len(out.Items) != 1 || !out.Items[0].Held || out.Attempt.Reason != EndStopped {
		t.Fatalf("the stop: %+v, %+v, attempt %+v", out.Item, out.Items, out.Attempt)
	}
	if u := latestOf(t, s, task.Plan, "stop"); u.Author != worker.Name || !strings.Contains(u.Body, why) {
		t.Errorf("the plan's update: %+v", u)
	}
	if got := itemOf(t, s, task.ID); got.State != "todo" || !got.Held {
		t.Errorf("its task: %+v", got)
	}
	unchanged(t, s, sibling)
	n := notes(mustSnapshot(t, s), task.Plan)
	if len(n) != 1 || n[0].Next != "engine run "+task.Plan+" && engine task resume "+task.ID {
		t.Fatalf("notices: %+v", n)
	}
	for where, text := range map[string]string{"notice": n[0].Detail, "reply": out.Next} {
		if !strings.Contains(text, "engine task stop "+sibling.ID) || strings.Contains(text, "task stop "+task.ID) || strings.Contains(text, idle.ID) {
			t.Errorf("the %s names the wrong running tasks: %s", where, text)
		}
	}
	runPlan(t, s, task.Plan)
	call(t, s, op, Request{Op: "task-resume", ID: task.ID})
	if _, again := dispatch(t, s, itemOf(t, s, task.ID)); again.Item.State != "running" {
		t.Fatalf("the resumed task: %+v", again.Item)
	}
}

func TestASessionStopsNothingElse(t *testing.T) {
	t.Parallel()
	s := service(t)
	task, worker, idle := repairing(t, s)
	sibling, _ := working(t, s, newTask(t, s, task.Repo, task.Plan))
	other := approvedPlan(t, s, task.Repo, "Other")
	drafted := approvedPlan(t, s, task.Repo, "Drafted")
	planner, _ := dispatch(t, s, drafted)
	replaced, _ := working(t, s, newTask(t, s, task.Repo, task.Plan))
	old := Actor{Name: replaced.Attempt, Role: "worker", Attempt: replaced.Attempt}
	editAttempt(t, s.Store, replaced.Attempt, func(at *Attempt) { at.State, at.Reason = "ended", EndVanished })
	dispatch(t, s, itemOf(t, s, replaced.ID))
	ended, endedBy := working(t, s, newTask(t, s, task.Repo, task.Plan))
	call(t, s, op, Request{Op: "task-stop", ID: ended.ID})
	stale := stopSelf(task.ID)
	stale.Version = task.Version - 1
	after := stopPlan(task.Plan)
	after.Item.After = []string{idle.ID}
	for name, tt := range map[string]struct {
		a      Actor
		r      Request
		status int
	}{
		"another task of its plan":       {worker, stopSelf(sibling.ID), 403},
		"a todo task of its plan":        {worker, stopSelf(idle.ID), 403},
		"an unknown task":                {worker, stopSelf("t999"), 403},
		"another plan":                   {worker, stopPlan(other.ID), 403},
		"a plan's stop on its task":      {worker, stopPlan(task.ID), 403},
		"a task's stop on its plan":      {worker, stopSelf(task.Plan), 403},
		"a planner's plan":               {planner, stopPlan(drafted.ID), 403},
		"a planner's task stop":          {planner, stopSelf(drafted.ID), 403},
		"a replaced attempt":             {old, stopSelf(replaced.ID), 403},
		"a replaced attempt's plan":      {old, stopPlan(replaced.Plan), 403},
		"an attempt the operator ended":  {endedBy, stopSelf(ended.ID), 403},
		"the coordinator, a task":        {coordinatorActor, stopSelf(task.ID), 403},
		"the coordinator, a plan":        {coordinatorActor, stopPlan(task.Plan), 403},
		"a session's resume":             {worker, Request{Op: "task-resume", ID: task.ID}, 403},
		"a session's run":                {worker, Request{Op: "run", ID: task.Plan}, 403},
		"no reason for the task":         {worker, Request{Op: "task-stop", ID: task.ID, Body: " \n"}, 400},
		"no reason for the plan":         {worker, Request{Op: "stop", ID: task.Plan}, 400},
		"a reason too long":              {worker, Request{Op: "task-stop", ID: task.ID, Body: strings.Repeat("é", DetailRunes+1)}, 400},
		"the operator's reason too long": {op, Request{Op: "stop", ID: task.Plan, Body: strings.Repeat("é", DetailRunes+1)}, 400},
		"a stale version":                {worker, stale, 409},
		"a plan stop that waits":         {worker, after, 400},
	} {
		t.Run(name, func(t *testing.T) { reject(t, s, tt.a, tt.r, tt.status) })
	}
	unchanged(t, s, task)
	unchanged(t, s, sibling)
	for _, id := range []string{task.Plan, other.ID, drafted.ID} {
		if len(kinds(t, s, id, "stop")) != 0 {
			t.Errorf("a refused stop wrote to %s", id)
		}
	}
}

// The operator's stops need no reason, and keep one they are given.
func TestTheOperatorsStopTakesAnOptionalReasonAndRaisesNoNotice(t *testing.T) {
	t.Parallel()
	for _, reason := range []string{"", why} {
		s := service(t)
		task, _, _ := repairing(t, s)
		call(t, s, op, Request{Op: "stop", ID: task.Plan, Body: reason})
		if got := itemOf(t, s, task.ID); got.State != "running" || got.Held {
			t.Fatalf("the operator's plan stop changed a running task: %+v", got)
		}
		call(t, s, op, Request{Op: "task-stop", ID: task.ID, Body: reason})
		plan, stopped := latestOf(t, s, task.Plan, "stop").Body, latestOf(t, s, task.ID, "execution-ended").Body
		if strings.Contains(plan, "Why:") != (reason != "") || strings.Contains(stopped, "Why:") != (reason != "") ||
			!strings.HasSuffix(plan, reason) || !strings.HasSuffix(stopped, reason) {
			t.Errorf("with reason %q: %q, %q", reason, plan, stopped)
		}
		if st := mustSnapshot(t, s); len(notes(st, task.ID))+len(notes(st, task.Plan)) != 0 {
			t.Error("the operator's own stop raised a notice")
		}
	}
}

// A step whose result the session must hear refuses both stops, and a
// refused plan stop leaves the plan coordinating.
func TestASessionsStopIsRefusedWhileItsMergeOrIntegrationIsUnderWay(t *testing.T) {
	t.Parallel()
	for name, prepare := range map[string]func(*testing.T, Service, Item){
		"its merge": func(t *testing.T, s Service, task Item) {
			edit(t, s.Store, func(tx *Tx) {
				tx.PutQueueEntry(QueueEntry{Task: task.ID, Repo: task.Repo, Request: 1, Phase: QueueCheck})
			})
		},
		"its integration": func(t *testing.T, s Service, task Item) {
			editItem(t, s.Store, task.Plan, func(i *Item) { i.Integration = &Integration{Call: &BranchCall{Task: task.ID}} })
		},
		"its launch": func(t *testing.T, s Service, task Item) {
			editAttempt(t, s.Store, task.Attempt, func(at *Attempt) { at.State = "dispatching" })
		},
		"a finished task": func(t *testing.T, s Service, task Item) {
			editItem(t, s.Store, task.ID, func(i *Item) { i.State = "done" })
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := service(t)
			task, worker, _ := repairing(t, s)
			prepare(t, s, task)
			task, plan := itemOf(t, s, task.ID), itemOf(t, s, task.Plan)
			reject(t, s, worker, stopSelf(task.ID), 409)
			reject(t, s, worker, stopPlan(task.Plan), 409)
			unchanged(t, s, task)
			if got := itemOf(t, s, task.Plan); !got.Coordinating || got.Version != plan.Version || len(kinds(t, s, plan.ID, "stop")) != 0 {
				t.Errorf("a refused stop changed the plan: %+v", got)
			}
		})
	}
}

func TestASessionsStopLeavesTheMergeQueueAndTheFinalTurn(t *testing.T) {
	t.Parallel()
	s := service(t)
	task, worker, _ := repairing(t, s)
	call(t, s, worker, Request{Op: "state", ID: task.ID, Version: task.Version, State: "in-review", Item: Item{PR: good().PR}})
	call(t, s, worker, ready(task.ID, good()))
	call(t, s, worker, stopSelf(task.ID))
	if q := call(t, s, op, Request{Op: "merge-queue", ID: task.Repo}).Queue; len(q) != 0 || len(kinds(t, s, task.ID, MergeWithdrawn)) != 1 {
		t.Fatalf("queue after the stop: %+v", q)
	}
	d := newDelivering(t)
	o := d.another(t)
	a, _ := d.requested(t)
	b := o.accepting(t)
	call(t, d.s, b, finalTurn(o.acc.ID))
	launched(t, d.s, d.item(t, d.acc.ID).Attempt)
	call(t, d.s, a, stopPlan(d.plan.ID))
	if _, queued := d.queueEntry(t, d.acc.ID); queued || d.holder(t) != "" || d.passOn(t, true) != o.acc.ID {
		t.Fatalf("after the stop: queued %v, the turn is %q's", queued, d.holder(t))
	}
}

// Its session's stop and the operator's each withdraw a task's open
// questions, on the task and on its plan: they leave the operator's list
// unanswered, nothing decides them once due, and a late answer hears why.
func TestAStopWithdrawsTheTasksOpenQuestions(t *testing.T) {
	t.Parallel()
	for name, stop := range map[string]func(*testing.T, Service, Item, Actor){
		"its session": func(t *testing.T, s Service, task Item, a Actor) { call(t, s, a, stopSelf(task.ID)) },
		"its session's plan stop": func(t *testing.T, s Service, task Item, a Actor) {
			call(t, s, a, stopPlan(task.Plan))
		},
		"the operator": func(t *testing.T, s Service, task Item, _ Actor) {
			call(t, s, op, Request{Op: "task-stop", ID: task.ID})
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := service(t)
			now := s.now()
			s.Now = func() time.Time { return now }
			task, worker, _ := repairing(t, s)
			configureWait(t, s, task.Repo, Setting{Mode: "on", Wait: "30m"})
			answered := call(t, s, worker, suggestion(task.ID)).Updates[0]
			call(t, s, op, Request{Op: "resolve", ReplyTo: answered.ID, Body: "One"})
			own := call(t, s, worker, suggestion(task.ID)).Updates[0]
			shared := call(t, s, worker, suggestion(task.Plan)).Updates[0]
			others := call(t, s, op, suggestion(task.Plan)).Updates[0]
			now = now.Add(time.Hour)
			stop(t, s, task, worker)
			if err := s.SweepDecisions(); err != nil {
				t.Fatal(err)
			}
			for _, q := range []Update{own, shared} {
				wantWithdrawn(t, s, q)
			}
			st := mustSnapshot(t, s)
			if u := st.tx().update(st.tx().Resolution(answered.ID)); u.Body != "One" {
				t.Errorf("an answered question was settled again: %+v", u)
			}
			// The operator's own plan question is not the task's: it decides as ever.
			if u := st.tx().update(st.tx().Resolution(others.ID)); u.Kind != "decision" {
				t.Errorf("another's question was settled by %+v", u)
			}
			if ds := call(t, s, op, Request{Op: "decisions"}).Decisions; len(ds) != 1 {
				t.Errorf("decisions %+v, want only the operator's question's", ds)
			}
			if open := slices.DeleteFunc(call(t, s, op, Request{Op: "inbox"}).Updates, func(u Update) bool { return !u.RequiresReply }); len(open) != 0 {
				t.Errorf("still on the operator's list: %+v", open)
			}
			if itemOf(t, s, task.ID).State != "todo" {
				t.Error("a withdrawal moved the held task")
			}
			if got := settledOn(t, s, task.ID); !slices.Equal(got, []string{EventAnswer, EventWithdrawn, EventWithdrawn}) {
				t.Errorf("the timeline shows %v", got)
			}
		})
	}
}

// wantWithdrawn fails unless question q was withdrawn by a task's stop and a
// late answer to it is refused saying so.
func wantWithdrawn(t *testing.T, s Service, q Update) {
	t.Helper()
	st := mustSnapshot(t, s)
	u := st.tx().update(st.tx().Resolution(q.ID))
	if reason, ok := u.Withdrawn(); !ok || !strings.HasSuffix(reason, "stopped the task") || u.Item != q.Item {
		t.Errorf("question %d was settled by %+v", q.ID, u)
	}
	for _, status := range call(t, s, op, Request{Op: "updates", ID: q.Item}).Questions {
		if status.Withdrawn != (status.Resolution == u.ID) && status.ID == q.ID {
			t.Errorf("its status: %+v", status)
		}
	}
	_, err := s.Execute(op, Request{Op: "resolve", ReplyTo: q.ID, Body: "Two", Key: Secret()})
	if text := problemText(t, err, 409); !strings.Contains(text, "was withdrawn") || !strings.Contains(text, "stopped the task") {
		t.Errorf("a late answer hears %q", text)
	}
}

// settledOn are the kinds of the events that settled questions on task's
// timeline, in order.
func settledOn(t *testing.T, s Service, task string) (out []string) {
	t.Helper()
	for _, e := range call(t, s, op, Request{Op: "timeline", ID: task}).Timeline.Events {
		if e.Kind == EventAnswer || e.Kind == EventWithdrawn {
			out = append(out, e.Kind)
		}
	}
	return out
}

// The stop revokes the credential its retry needs. The retry of a lost
// reply, over HTTP, still gets that reply, and nothing else is let through.
func TestARetriedStopReturnsItsFirstReply(t *testing.T) {
	t.Parallel()
	for _, plan := range []bool{false, true} {
		s := service(t)
		task, _, _ := repairing(t, s)
		target := *call(t, s, op, Request{Op: "create", Item: Item{Kind: "task", Repo: task.Repo, Plan: task.Plan, Title: "Stop", Body: "## Outcome\nWorks"}}).Item
		out := call(t, s, op, Request{Op: "claim", ID: target.ID, Body: "devbox", State: "claude"})
		launched(t, s, out.Attempt.ID)
		server := httptest.NewServer(Handler(s, "operator-secret", nil))
		defer server.Close()
		worker := Client{URL: server.URL, Token: out.Credential}
		r := stopSelf(target.ID)
		if plan {
			r = stopPlan(target.Plan)
		}
		r.Key = "stop-1"
		first, err := worker.Call(t.Context(), r)
		if err != nil {
			t.Fatal(err)
		}
		before := len(mustSnapshot(t, s).Updates)
		again, err := worker.Call(t.Context(), r)
		if err != nil || again.Item.Version != first.Item.Version || again.Updates[0].ID != first.Updates[0].ID || again.Next != first.Next || first.Next == "" {
			t.Fatalf("the retry: %+v, %v", again, err)
		}
		if after := len(mustSnapshot(t, s).Updates); after != before {
			t.Errorf("the retry wrote %d updates", after-before)
		}
		changed, fresh := r, r
		changed.Body, fresh.Key = "another reason", Secret()
		for name, r := range map[string]Request{"another stop under its key": changed, "a new key": fresh, "a read": {Op: "get", ID: target.ID}, "a wait": waitFor(*first.Item, task.ID)} {
			_, err := worker.Call(t.Context(), r)
			if text := problemText(t, err, 403); !strings.Contains(text, "no longer active") {
				t.Errorf("%s: %s", name, text)
			}
		}
	}
}

// In a stopped plan a stopped attempt's window is left to release only until
// a later attempt opened one, on whichever host; a moved one's, until a
// later attempt opened one on its own host.
func TestAWindowALaterAttemptTookOverIsNotLeft(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		reason, host string
		left         bool
	}{
		"stopped, then on another host": {EndStopped, "mac", false},
		"stopped, then on its own":      {EndStopped, "devbox", false},
		"moved, then on another host":   {EndMoved, "mac", true},
		"moved, then on its own":        {EndMoved, "devbox", false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := service(t)
			task, _, _ := repairing(t, s)
			first := task.Attempt
			editAttempt(t, s.Store, first, func(at *Attempt) { at.State, at.Reason, at.Host = "ended", tt.reason, "devbox" })
			call(t, s, op, Request{Op: "stop", ID: task.Plan})
			left := func() (ids []string) {
				edit(t, s.Store, func(tx *Tx) {
					for _, at := range tx.UncoordinatedLeft() {
						ids = append(ids, at.ID)
					}
				})
				return ids
			}
			if got := left(); !slices.Equal(got, []string{first}) {
				t.Fatalf("left %v before a later attempt, want %s", got, first)
			}
			edit(t, s.Store, func(tx *Tx) {
				later := tx.attempt(first)
				later.ID, later.State, later.Reason, later.Host, later.Window = "a9999", "ended", EndVanished, tt.host, "@9"
				tx.PutAttempt(later)
			})
			if got := left(); slices.Contains(got, first) != tt.left {
				t.Errorf("left %v after it, want %s in it: %v", got, first, tt.left)
			}
		})
	}
}
