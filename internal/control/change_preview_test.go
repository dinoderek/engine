package control

import (
	"slices"
	"strings"
	"testing"
)

// preview is what a change of item id would do.
func preview(t *testing.T, s Service, change, id string) []string {
	t.Helper()
	return call(t, s, op, Request{Op: OpChangePreview, ID: id, State: change}).Effects
}

// A preview names what the drop then stops, and changes nothing itself.
func TestAPreviewAgreesWithTheDropInEveryState(t *testing.T) {
	t.Parallel()
	for name, tc := range dropCases() {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := service(t)
			repo, plan := repoPlan(t, s)
			task := newTask(t, s, repo.ID, plan.ID)
			approve(t, s, plan)
			runPlan(t, s, plan.ID)
			session := tc.set(t, s, task)
			before := fingerprint(mustSnapshot(t, s))
			effects := preview(t, s, "drop", task.ID)
			ofPlan := preview(t, s, "drop", plan.ID)
			if fingerprint(mustSnapshot(t, s)) != before {
				t.Error("a preview changed a record")
			}
			stops := "Stops the session of " + task.ID + " on devbox."
			for by, got := range map[string][]string{"task": effects, "plan": ofPlan} {
				if slices.Contains(got, stops) != session || slices.Contains(got, "No session is running.") == session {
					t.Errorf("the %s's preview %q, with a session %t", by, got, session)
				}
				closes := slices.Contains(got, "Closes the pull request "+good().PR+"; its branch stays on GitHub.")
				if want := itemOf(t, s, task.ID).PR != ""; closes != want || slices.Contains(got, "No pull request closes.") == want {
					t.Errorf("the %s's preview %q, with a pull request %t", by, got, want)
				}
			}
			if !slices.Contains(ofPlan, "Its open tasks go with it: "+task.ID+".") {
				t.Errorf("the plan's preview %q does not name its task", ofPlan)
			}
			dropped := changeOf(t, call(t, s, op, Request{Op: "drop", ID: task.ID}), task.ID)
			if got := strings.Contains(strings.Join(dropped.Notes, " "), "Stopped its session"); got != session {
				t.Errorf("the drop says %q, after the preview %q", dropped.Notes, effects)
			}
		})
	}
}

func TestAPreviewNamesWhatWaitsAndWhatIsInFlight(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, plan := repoPlan(t, s)
	first := newTask(t, s, repo.ID, plan.ID)
	inside := taskAfter(t, s, repo.ID, plan.ID, first.ID)
	other := approvedPlan(t, s, repo.ID, "Other")
	outside := taskAfter(t, s, repo.ID, other.ID, first.ID)
	approve(t, s, plan)
	runPlan(t, s, plan.ID)
	runPlan(t, s, other.ID, plan.ID)
	merging(t, s, first)

	got := preview(t, s, "drop", first.ID)
	for _, want := range []string{
		first.ID + " is only dropped once its merge ends, and not if its work lands first.",
		inside.ID + " waits on it, and stays waiting.", outside.ID + " waits on it, and stays waiting.",
	} {
		if !slices.Contains(got, want) {
			t.Errorf("the task's preview %q lacks %q", got, want)
		}
	}
	got = preview(t, s, "delete", plan.ID)
	for _, want := range []string{
		plan.ID + " itself is only dropped once that ends.",
		other.ID + " waits on it, and stays waiting.", outside.ID + " waits on " + first.ID + ", and stays waiting.",
	} {
		if !slices.Contains(got, want) {
			t.Errorf("the plan's preview %q lacks %q", got, want)
		}
	}
	if slices.ContainsFunc(got, func(e string) bool { return strings.HasPrefix(e, inside.ID+" waits") }) {
		t.Errorf("the plan's preview %q names a task that goes with it as waiting", got)
	}

	// A dropped item has nothing left to stop.
	call(t, s, op, Request{Op: "drop", ID: inside.ID})
	if got = preview(t, s, "delete", inside.ID); !slices.Equal(got, []string{"Nothing else waits on it."}) {
		t.Errorf("deleting a dropped task: %q", got)
	}
}

// A plan's final pull request is left open by a drop, and the preview says so.
func TestAPreviewOfPlanDeliveryLeavesTheFinalPROpen(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	editItem(t, d.s.Store, d.acc.ID, func(i *Item) { i.PR = good().PR })
	if got := preview(t, d.s, "drop", d.acc.ID); !slices.Contains(got, "Leaves the plan's pull request "+good().PR+" open.") {
		t.Errorf("the final task's preview: %q", got)
	}
}

func TestAPreviewIsRefusedAsItsChangeWouldBe(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, plan := repoPlan(t, s)
	merged, gone := newTask(t, s, repo.ID, plan.ID), newTask(t, s, repo.ID, plan.ID)
	approve(t, s, plan)
	complete(t, s, merged.ID, "Built")
	call(t, s, op, Request{Op: "delete", ID: gone.ID})
	for _, tc := range []struct {
		change, id string
		status     int
		says       string
	}{
		{"drop", merged.ID, 409, "already done"}, {"delete", plan.ID, 409, "holds merged work"}, {"drop", gone.ID, 409, "is deleted"},
		{"delete", gone.ID, 409, "already deleted"}, {"drop", repo.ID, 400, "is a repository"}, {"drop", "t999", 404, "unknown item"}, {"reopen", merged.ID, 400, "a drop or a delete"},
	} {
		if p := refused(t, s, Request{Op: OpChangePreview, ID: tc.id, State: tc.change}); p.Status != tc.status || !strings.Contains(p.Message, tc.says) {
			t.Errorf("a preview of %s %s: %+v, want %d %q", tc.change, tc.id, p, tc.status, tc.says)
		}
	}
	worker, _ := dispatch(t, s, newTask(t, s, repo.ID, plan.ID))
	call(t, s, worker, Request{Op: OpChangePreview, ID: plan.ID, State: "drop"})
	reject(t, s, worker, Request{Op: OpChangePreview, ID: plan.ID, State: "delete"}, 403)
	_, elsewhere := repoPlan2(t, s)
	reject(t, s, worker, Request{Op: OpChangePreview, ID: elsewhere, State: "drop"}, 403)
	reject(t, s, worker, Request{Op: OpDeleted}, 403)
}

// The deleted list is the one that shows deleted work: each item deleted by
// itself, a one-shot with its task, and a task deleted with its plan only
// through that plan.
func TestTheDeletedListShowsWhatCanBeRestored(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, plan := repoPlan(t, s)
	kept, alone := newTask(t, s, repo.ID, plan.ID), newTask(t, s, repo.ID, plan.ID)
	gone := approvedPlan(t, s, repo.ID, "Gone")
	within := newTask(t, s, repo.ID, gone.ID)
	single := *call(t, s, op, Request{Op: "do", Item: Item{Repo: repo.ID, Title: "Fix it", Word: "fix", Body: "## Outcome\nWorks\n## Tests\nProve it"}}).Item
	if got := call(t, s, op, Request{Op: OpDeleted}).Items; len(got) != 0 {
		t.Fatalf("deleted before any delete: %v", idsOf(got))
	}
	call(t, s, op, Request{Op: "delete", IDs: []string{alone.ID, gone.ID, single.ID}})
	items := call(t, s, op, Request{Op: OpDeleted}).Items
	got := idsOf(items)
	for id, want := range map[string]bool{alone.ID: true, gone.ID: true, single.ID: true, single.Plan: true, kept.ID: false, plan.ID: false, within.ID: false} {
		if slices.Contains(got, id) != want {
			t.Errorf("the deleted list %v shows %s: %t, want %t", got, id, !want, want)
		}
	}
	for _, it := range items {
		if it.Deleted == nil || it.Body != "" || it.Name == "" {
			t.Errorf("%s in the deleted list: %+v", it.ID, it)
		}
		if it.ID == single.Plan && it.DisplayTask != single.ID {
			t.Errorf("the one-shot shows task %q", it.DisplayTask)
		}
	}
	call(t, s, op, Request{Op: "restore", IDs: []string{alone.ID, gone.ID, single.ID}})
	if got := call(t, s, op, Request{Op: OpDeleted}).Items; len(got) != 0 {
		t.Fatalf("deleted after the restore: %v", idsOf(got))
	}
}

// In plan delivery a drop leaves the plan's pull request open, and closes one
// a task brought with it from a plan that delivers each task by itself.
func TestAPreviewTellsThePlansPullRequestFromATasksOwn(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, from := repoPlan(t, s)
	task := newTask(t, s, repo.ID, from.ID)
	to := approvedPlan(t, s, repo.ID, "Ship")
	pr, plans := good().PR, "https://example.test/the-plans"
	if err := s.Store.Write(t.Context(), func(tx *Tx) error {
		plan, moved := tx.item(to.ID), tx.item(task.ID)
		plan.Delivery, moved.State, moved.PR = DeliveryPlan, "in-review", pr
		tx.PutItem(plan)
		tx.PutItem(moved)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	final := newTask(t, s, repo.ID, to.ID)
	if err := s.Store.Write(t.Context(), func(tx *Tx) error {
		item := tx.item(final.ID)
		item.PR = plans
		tx.PutItem(item)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	moved := call(t, s, op, Request{Op: "edit", ID: task.ID, Set: []string{"plan"}, Item: Item{Plan: to.ID}})
	if !strings.Contains(moved.Next, keptPR(pr)) {
		t.Errorf("the move says %q, not what became of %s", moved.Next, pr)
	}
	closes, leaves := "Closes the pull request "+pr+"; its branch stays on GitHub.", "Leaves the plan's pull request "+plans+" open."
	for id, want := range map[string][]string{task.ID: {closes}, final.ID: {leaves}, to.ID: {closes, leaves}} {
		got := preview(t, s, "drop", id)
		for _, text := range []string{closes, leaves} {
			if slices.Contains(got, text) != slices.Contains(want, text) {
				t.Errorf("the preview of %s, %q: want %q of its pull requests", id, got, want)
			}
		}
	}
}

// A preview says what the change leaves the task's plan with as the change's
// own reply then does, and not that nothing waits.
func TestAPreviewSaysWhatThePlanIsLeftWith(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		set  func(*testing.T) (Service, string, string)
		want string
	}{
		"the final task": {func(t *testing.T) (Service, string, string) {
			d := newDelivering(t)
			return d.s, d.plan.ID, d.acc.ID
		}, "has no single final task"},
		"the last open task": {func(t *testing.T) (Service, string, string) {
			s := service(t)
			repo, plan := repoPlan(t, s)
			task := newTask(t, s, repo.ID, plan.ID)
			approve(t, s, plan)
			call(t, s, op, Request{Op: "state", ID: plan.ID, Version: itemOf(t, s, plan.ID).Version, State: "planned"})
			return s, plan.ID, task.ID
		}, "has "},
	} {
		for _, change := range []string{"drop", "delete"} {
			t.Run(name+", "+change, func(t *testing.T) {
				t.Parallel()
				s, plan, task := tc.set(t)
				got := preview(t, s, change, task)
				notes := changeOf(t, call(t, s, op, Request{Op: change, ID: task}), task).Notes
				i := slices.IndexFunc(notes, func(n string) bool { return strings.HasPrefix(n, plan+" "+tc.want) })
				if i < 0 || !slices.Contains(got, notes[i]) || slices.Contains(got, "Nothing else waits on it.") {
					t.Errorf("the preview %q, but the %s then says %q", got, change, notes)
				}
			})
		}
	}
	// The final task goes after another, or before it, which leaves none.
	for name, second := range map[string]bool{"a new final task": true, "a final task again": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			d := newDelivering(t)
			before, last := d.two.ID, d.acc.ID
			if !second {
				before, last = last, before
			}
			call(t, d.s, op, Request{Op: "drop", ID: before})
			got := preview(t, d.s, "drop", last)
			notes := changeOf(t, call(t, d.s, op, Request{Op: "drop", ID: last}), last).Notes
			if !slices.Contains(got, d.one.ID+" becomes the final task of "+d.plan.ID+".") ||
				!slices.ContainsFunc(notes, func(n string) bool { return strings.HasPrefix(n, d.one.ID+" is now the final task of "+d.plan.ID) }) {
				t.Errorf("the preview %q, but the drop then says %q", got, notes)
			}
		})
	}
}
