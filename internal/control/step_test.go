package control

import (
	"slices"
	"strings"
	"testing"
)

func TestAStepIsOneShortLineOnTheSessionsOwnWork(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, plan := repoPlan(t, s)
	task, other := newTask(t, s, repo.ID, plan.ID), newTask(t, s, repo.ID, plan.ID)
	approve(t, s, plan)
	a, _ := dispatch(t, s, task)
	step := func(id, body string) Request { return Request{Op: KindStep, ID: id, Body: body} }

	longest := strings.Repeat("é", StepMax)
	if u := call(t, s, a, step(task.ID, "  "+longest+"\n")).Updates[0]; u.Body != longest || u.Kind != KindStep || u.Item != task.ID || u.Recipient != "" {
		t.Fatalf("the longest step was stored as %+v", u)
	}
	for name, c := range map[string]struct {
		r      Request
		status int
	}{
		"empty":           {step(task.ID, " \n"), 400},
		"too long":        {step(task.ID, longest+"é"), 400},
		"two lines":       {step(task.ID, "building\nreviewing"), 400},
		"a line sep":      {step(task.ID, "building\u2028reviewing"), 400},
		"a control":       {step(task.ID, "build\x1b[31m"), 400},
		"another's task":  {step(other.ID, "building"), 403},
		"a repository":    {step(repo.ID, "building"), 404},
		"no such item":    {step("t99", "building"), 404},
		"with a result":   {Request{Op: KindStep, ID: task.ID, Body: "building", Result: "Done"}, 400},
		"another op's":    {Request{Op: "say", ID: task.ID, Body: "building", Result: "Done"}, 400},
		"created with it": {Request{Op: "create", Item: Item{Kind: "task", Repo: repo.ID, Plan: plan.ID, Title: "T", Result: "Done"}}, 400},
	} {
		t.Run(name, func(t *testing.T) {
			actor := a
			if c.r.Op == "create" {
				actor = op
			}
			reject(t, s, actor, c.r, c.status)
		})
	}
	if got := len(kinds(t, s, task.ID, KindStep)); got != 1 {
		t.Errorf("%d steps stored, want only the accepted one", got)
	}
}

// A step is on the task's timeline and nowhere a message is: not in the
// operator's or a session's inbox, nor its latest message.
func TestAStepIsOnTheTimelineAndNoMessage(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, plan := repoPlan(t, s)
	task := newTask(t, s, repo.ID, plan.ID)
	approve(t, s, plan)
	a, _ := dispatch(t, s, task)
	call(t, s, a, Request{Op: "say", ID: task.ID, Body: "a message"})
	for _, id := range []string{task.ID, plan.ID} {
		call(t, s, op, Request{Op: KindStep, ID: id, Body: "Review round 2"})
	}
	call(t, s, a, Request{Op: KindStep, ID: task.ID, Body: "Building"})

	for name, r := range map[string]Request{"operator": {Op: "inbox", Recipient: "operator"}, "task": {Op: "inbox", ID: task.ID}} {
		for _, u := range call(t, s, op, r).Updates {
			if u.Kind == KindStep {
				t.Errorf("the %s inbox holds the step %+v", name, u)
			}
		}
	}
	edit(t, s.Store, func(tx *Tx) {
		if u := tx.LatestMessages([]string{task.ID}, humanKinds)[task.ID]; u.Body != "a message" {
			t.Errorf("the latest message is %+v", u)
		}
	})
	derive(t, s.Store, task.ID)
	if n := strings.Count(strings.Join(stored(t, s.Store, task.ID), "\n"), `"kind":"step","detail":"Building"`); n != 1 {
		t.Errorf("the timeline holds the step %d times:\n%s", n, strings.Join(stored(t, s.Store, task.ID), "\n"))
	}
}

func TestAMergedTaskKeepsItsAdmittedRequestsResult(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, plan := repoPlan(t, s)
	withResult := func(id, result string) Request {
		r := ready(id, good())
		r.Result = result
		return r
	}
	task, a, _ := inReview(t, s, repo, plan)
	plan = itemOf(t, s, plan.ID)
	longest := strings.Repeat("x", ResultMax)
	for _, bad := range []string{longest + "x", "one\ntwo"} {
		reject(t, s, a, withResult(task.ID, bad), 400)
	}
	refused := withResult(task.ID, "Refused")
	refused.Merge.Verdict = "CHANGES_REQUESTED"
	reject(t, s, a, refused, 409)
	if i := itemOf(t, s, task.ID); i.Result != "" {
		t.Fatalf("a refused request left the result %q", i.Result)
	}
	u := call(t, s, a, withResult(task.ID, " "+longest+" ")).Updates[0]
	if u.Result != longest || itemOf(t, s, task.ID).Result != "" {
		t.Fatalf("the request holds %q and the open task %q", u.Result, itemOf(t, s, task.ID).Result)
	}
	if err := s.RecordMerged(task.ID, good().PR, "Merged", u.ID, nil); err != nil {
		t.Fatal(err)
	}
	if i := itemOf(t, s, task.ID); i.State != "done" || i.Result != longest {
		t.Errorf("the merged task %s holds %q", i.State, i.Result)
	}

	// The queue's own step to done, of a second task; and one with no line.
	for _, result := range []string{"Adds the thing", ""} {
		task, a, _ := inReview(t, s, repo, plan)
		u := call(t, s, a, withResult(task.ID, result)).Updates[0]
		var from QueueEntry
		edit(t, s.Store, func(tx *Tx) { from, _ = tx.QueueEntry(task.ID) })
		if from.Request != u.ID {
			t.Fatalf("the queue holds %+v", from)
		}
		if ok, err := s.QueueStep(QueueStep{From: from, Kind: MergeMerged, Text: "Merged", Done: true}); err != nil || !ok {
			t.Fatalf("queue step: %v, %v", ok, err)
		}
		if i := itemOf(t, s, task.ID); i.State != "done" || i.Result != result {
			t.Errorf("the merged task %s holds %q, want %q", i.State, i.Result, result)
		}
	}
}

func TestAnIntegratedTaskKeepsItsRequestsResult(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	a := d.review(t, d.one)
	r := integrate(d.one.ID, evidence('a', 'b'))
	r.Result = "First line"
	first := call(t, d.s, a, r).Updates[0]
	if again := call(t, d.s, a, r).Updates[0]; again.ID != first.ID {
		t.Fatalf("a repeat recorded %d, not %d", again.ID, first.ID)
	}
	r.Result = "Better line"
	u := call(t, d.s, a, r).Updates[0]
	if u.ID == first.ID {
		t.Fatal("a request with another result line was taken for a repeat")
	}
	if err := d.s.RecordIntegrated(d.one.ID, u.ID, sha('a'), "pushed"); err != nil {
		t.Fatal(err)
	}
	if i := d.item(t, d.one.ID); i.State != "done" || i.Result != "Better line" {
		t.Errorf("the integrated task %s holds %q", i.State, i.Result)
	}
	if i := d.item(t, d.two.ID); i.Result != "" {
		t.Errorf("another task holds %q", i.Result)
	}
}

func TestADeliveredPlansAcceptanceTaskKeepsItsResult(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	a := d.accepting(t)
	call(t, d.s, a, finalTurn(d.acc.ID))
	d.inReview(t, a, d.acc.ID)
	r := finalRequest(d.acc.ID, 'c', fullGate('c'))
	first := call(t, d.s, a, r).Updates[0]
	r.Result = "The whole feature works"
	u := call(t, d.s, a, r).Updates[0]
	if u.ID == first.ID || u.Result != r.Result {
		t.Fatalf("the request that adds a result is %+v", u)
	}
	if err := d.s.RecordDelivered(d.acc.ID, u.ID, sha('c'), sha('7'), nil); err != nil {
		t.Fatal(err)
	}
	if i := d.item(t, d.acc.ID); i.State != "done" || i.Result != r.Result {
		t.Errorf("the acceptance task %s holds %q", i.State, i.Result)
	}
}

// The acceptance task keeps its candidate's line when its final request
// gives none.
func TestAnAcceptanceTasksIntegrationGivesItsResult(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	a := d.accepting(t)
	acc := d.item(t, d.acc.ID)
	call(t, d.s, a, Request{Op: "state", ID: acc.ID, Version: acc.Version, State: "in-review"})
	ev := fullGate('d')
	ev.Base = sha('c')
	r := integrate(acc.ID, ev)
	r.Result = "Checks the feature end to end"
	u := call(t, d.s, a, r).Updates[0]
	if err := d.s.RecordIntegrated(acc.ID, u.ID, sha('c'), "pushed"); err != nil {
		t.Fatal(err)
	}
	if i := d.item(t, acc.ID); i.State == "done" || i.Result != r.Result {
		t.Errorf("the open acceptance task %s holds %q", i.State, i.Result)
	}
	call(t, d.s, a, finalTurn(acc.ID))
	call(t, d.s, a, Request{Op: "state", ID: acc.ID, Version: d.item(t, acc.ID).Version, State: "running"})
	d.inReview(t, a, acc.ID)
	final := call(t, d.s, a, finalRequest(acc.ID, 'd', fullGate('d'))).Updates[0]
	if err := d.s.RecordDelivered(acc.ID, final.ID, sha('d'), sha('7'), nil); err != nil {
		t.Fatal(err)
	}
	if i := d.item(t, acc.ID); i.State != "done" || i.Result != r.Result {
		t.Errorf("the delivered acceptance task %s holds %q", i.State, i.Result)
	}
}

// Steps never enter the kinds that wake a session or that people read as
// messages.
func TestAStepIsNoMessageKind(t *testing.T) {
	t.Parallel()
	if slices.Contains(humanKinds, KindStep) || !slices.Contains(pointKinds, KindStep) {
		t.Errorf("human kinds %q, timeline kinds %q", humanKinds, pointKinds)
	}
}

func TestAUsageWindowIsNamedByItsReportedLength(t *testing.T) {
	t.Parallel()
	for minutes, want := range map[int64]string{10080: "weekly", 300: "5-hour", 1440: "daily", 43200: "30-day", 90: "90-minute", 0: "", -5: ""} {
		if got := (HostQuota{Window: "five_hour", Minutes: minutes}).Length(); got != want {
			t.Errorf("%d minutes: %q, want %q", minutes, got, want)
		}
	}
}
