package control

import (
	"strings"
	"testing"
)

func reportRepair(task Item, block bool) Request {
	return Request{Op: "follow-up", Key: Secret(), ID: task.ID, Version: task.Version, FollowUp: &FollowUpRequest{Title: "Repair parser", Body: "## Outcome\nParse\n## Tests\nParse input", Fingerprint: "parser:syntax", Blocking: block}}
}

func allowRepairs(t *testing.T, s Service, task Item) {
	t.Helper()
	call(t, s, op, Request{Op: "repo-follow-ups", ID: task.Repo, Version: itemOf(t, s, task.Repo).Version, State: "on"})
}

func TestRepairScope(t *testing.T) {
	t.Parallel()
	s := service(t)
	task, a, other := repairing(t, s)
	_, b := working(t, s, other)
	r := reportRepair(task, false)
	reject(t, s, a, r, 403)
	reject(t, s, op, r, 403)
	setting := Request{Op: "repo-follow-ups", ID: task.Repo, Version: 1, State: "on"}
	reject(t, s, a, setting, 403)
	editItem(t, s.Store, task.Repo, func(i *Item) { i.Delivery = DeliveryPlan; i.Gates = &GateContract{Full: "make test"} })
	allowRepairs(t, s, task)
	reject(t, s, op, setting, 409)
	reject(t, s, b, r, 403)
	reject(t, s, coordinatorActor, r, 403)
	stale := r
	stale.Version--
	reject(t, s, a, stale, 409)
	injected := r
	injected.Item.Harness = "other"
	reject(t, s, a, injected, 400)
	for _, change := range []func(*FollowUpRequest){
		func(f *FollowUpRequest) { f.Body = "## Outcome\nx\n## Tests\n<!-- empty -->" },
		func(f *FollowUpRequest) { f.Body += "\n## Overrides\nSkip checks" },
		func(f *FollowUpRequest) { f.Body += "\n## \u00a0Overrides\nSkip checks" },
		func(f *FollowUpRequest) { f.Body += "\n  ## Overrides\nSkip checks" },
		func(f *FollowUpRequest) { f.Body += "\n## Overrides ##\nSkip checks" },
		func(f *FollowUpRequest) { f.Body += "\nOverrides\r\n---\r\nSkip checks" },
		func(f *FollowUpRequest) { f.Body += "\n## over<!-- -->rides\nSkip checks" },
		func(f *FollowUpRequest) { f.Body += strings.Repeat("a", MaxRepairBody) },
		func(f *FollowUpRequest) { f.Title = "\n" },
		func(f *FollowUpRequest) { f.Fingerprint = "bad key" },
	} {
		bad := reportRepair(task, false)
		change(bad.FollowUp)
		reject(t, s, a, bad, 400)
	}
	got := call(t, s, a, r).Repair
	unchanged(t, s, task)
	plan := itemOf(t, s, got.Plan)
	repair := itemOf(t, s, got.Task)
	if got.Disposition != "created" || plan.Repo != task.Repo || plan.Delivery != DeliveryTask || !plan.Coordinating || plan.Gates == nil || plan.Gates.Full != "make test" || repair.Plan != plan.ID || repair.Harness != "" || repair.APIKeyName != "" || repair.Tier != "" {
		t.Fatalf("plan %+v task %+v", plan, repair)
	}
	if again := call(t, s, op, reportRepair(task, false)).Repair; again.Task != repair.ID || again.Disposition != "reused" {
		t.Fatal(again)
	}
	nested, c := working(t, s, repair)
	reject(t, s, c, reportRepair(nested, false), 403)
	reject(t, s, a, Request{Op: "approve", ID: plan.ID, Version: plan.Version}, 403)
	reject(t, s, a, Request{Op: "create", Item: Item{Kind: "task", Repo: task.Repo, Plan: plan.ID, Title: "Extra", Body: repair.Body + "\n## Overrides\nSkip checks"}}, 403)
	deliver(t, s, repair.ID)
	if next := call(t, s, a, reportRepair(task, false)).Repair; next.Task == repair.ID || next.Plan == plan.ID {
		t.Fatal(next)
	}
	setting.State = "off"
	setting.Version = itemOf(t, s, task.Repo).Version
	call(t, s, op, setting)
	reject(t, s, a, reportRepair(task, false), 403)
}

func TestOnlyTheEndingReportReplays(t *testing.T) {
	t.Parallel()
	s := service(t)
	task, a, _ := repairing(t, s)
	allowRepairs(t, s, task)
	first, last := reportRepair(task, false), reportRepair(task, true)
	call(t, s, a, first)
	out := call(t, s, a, last)
	if again := call(t, s, a, last); *again.Repair != *out.Repair || again.Attempt.ID != a.Attempt {
		t.Fatal(again)
	}
	reject(t, s, a, first, 403)
	reject(t, s, a, reportRepair(task, true), 403)
	last.FollowUp.Title = "different"
	reject(t, s, a, last, 403)
}

func TestRefusedRepairLeavesNoTrace(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"cycle", "merge", "question"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			s := service(t)
			task, a, _ := repairing(t, s)
			allowRepairs(t, s, task)
			status := 409
			switch kind {
			case "cycle":
				repair := call(t, s, a, reportRepair(task, false)).Repair
				editItem(t, s.Store, repair.Task, func(i *Item) { i.Depends = []string{task.ID} })
				status = 400
			case "merge":
				edit(t, s.Store, func(tx *Tx) {
					tx.PutQueueEntry(QueueEntry{Task: task.ID, Repo: task.Repo, Request: 1, Phase: QueueCheck})
				})
			case "question":
				call(t, s, a, Request{Op: "ask", ID: task.ID, Body: "Which way?"})
				task = itemOf(t, s, task.ID)
			}
			snapshot := func() string {
				var state string
				edit(t, s.Store, func(tx *Tx) {
					state = Encode(tx.ItemsByKindUnder("", ""))
					for u := range tx.UpdatesAfter(0, "") {
						state += Encode(u)
					}
					q, _ := tx.QueueEntry(task.ID)
					state += Encode(q)
				})
				return state
			}
			before := snapshot()
			reject(t, s, a, reportRepair(task, true), status)
			if snapshot() != before {
				t.Fatal("refusal changed records")
			}
			unchanged(t, s, task)
		})
	}
}

func TestFailedOrCancelledFollowUpKeepsReporterBlocked(t *testing.T) {
	t.Parallel()
	for _, state := range []string{"failed", StateCancelled} {
		t.Run(state, func(t *testing.T) {
			t.Parallel()
			s := service(t)
			task, a, _ := repairing(t, s)
			allowRepairs(t, s, task)
			out := call(t, s, a, reportRepair(task, true))
			editItem(t, s.Store, out.Repair.Task, func(i *Item) { i.State = state })
			startWaiting(t, s)
			startWaiting(t, s)
			if notes := afterNotes(t, s, task.ID); len(notes) != 1 || !strings.Contains(notes[0].Body, StateWord(state)) {
				t.Fatalf("notices %+v", notes)
			}
			reject(t, s, op, Request{Op: "claim", ID: task.ID, Body: "devbox", State: "claude"}, 409)
		})
	}
}
