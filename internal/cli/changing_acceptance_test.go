package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
)

// Changing work end to end, on the operations fleet in opsfleet_test.go: the
// operator's commands against the real control server, coordinator, store and
// git, with GitHub and the harness faked.

// change runs one of drop, reopen, delete and restore as the operator, and
// returns what the reply says of each item: its state, then its notes.
func (f *opsFleet) change(args ...string) map[string]string {
	f.t.Helper()
	var out control.Response
	if err := json.Unmarshal([]byte(f.mustOperator(args...)), &out); err != nil {
		f.t.Fatal(err)
	}
	got := map[string]string{}
	for _, c := range out.Changes {
		got[c.Item] = strings.Join(append([]string{c.State}, c.Notes...), " ")
	}
	return got
}

// addPlan creates an approved, running plan in the fleet's repo.
func (f *opsFleet) addPlan(title string) control.Item {
	f.t.Helper()
	p := f.create(control.Item{Kind: "plan", Repo: f.repo.ID, Title: title, Body: "## Outcome\n\n" + title + ".\n"})
	f.call(control.Request{Op: "approve", ID: p.ID, Version: p.Version})
	f.call(control.Request{Op: "state", ID: p.ID, Version: f.get(p.ID).Version, State: "planned"})
	f.mustOperator("run", p.ID)
	return p
}

// gone fails unless the session's window and worktree are gone, with head on
// its branch on origin.
func (s *opsSession) gone(head string) {
	s.f.t.Helper()
	if s.h.tmux.window(s.name) != nil {
		s.f.t.Errorf("%s still has its window", s.task)
	}
	if _, err := os.Stat(s.worktree); !os.IsNotExist(err) {
		s.f.t.Errorf("%s still has its worktree: %v", s.task, err)
	}
	if got := s.f.originAt(s.branch); got != head {
		s.f.t.Errorf("origin has %s at %q, want the saved %s\n%s", s.branch, got, head, s.f.logs)
	}
}

// Dropping a task in review stops its session, saves the commit it had not
// pushed, withdraws its question, closes its PR and removes its worktree; the
// reply says so and names what waits on it. The plan carries on without it,
// and finishes once what waited on it is dropped too.
func TestADroppedTaskIsCleanedUpAndItsPlanFinishesWithoutIt(t *testing.T) {
	t.Parallel()
	f := newOpsFleet(t, "mac")
	one, other := f.task("Add a flag"), f.task("Add a page")
	waits := f.task("Use the flag", one.ID)
	f.passes(2)
	s, going := f.session(one), f.session(other)
	pushed := s.commit("flag.txt", "Add a flag")
	n := f.github.open(s.branch, pushed, "Add a flag", "A flag.")
	s.inReview(n)
	head := s.commitLocal("more.txt")
	s.must("ask", one.ID, "Which colour?")

	said := f.change("drop", one.ID, "--why", "Not needed")
	for _, want := range []string{"dropped", "session", "question", waits.ID} {
		if !strings.Contains(said[one.ID], want) {
			t.Errorf("the reply does not mention %q: %q", want, said[one.ID])
		}
	}
	f.passes(4)
	s.gone(head)
	if pr := f.github.pr(n); pr.State != "CLOSED" || len(pr.Comments) != 1 || !strings.Contains(pr.Comments[0], "dropped") {
		t.Errorf("the dropped task's PR is %s, saying %q\n%s", pr.State, pr.Comments, f.logs)
	}
	if inbox := f.mustOperator("inbox", "--operator"); strings.Contains(inbox, "Which colour?") {
		t.Errorf("the withdrawn question still waits: %s", inbox)
	}

	going.review(going.commit("page.txt", "Add a page"), "Add a page", "A page.")
	f.passes(3)
	if got := f.get(other.ID); got.State != "done" {
		t.Fatalf("the plan's other task is %s\n%s", got.State, f.logs)
	}
	going.must("task", "cleaned", other.ID)
	f.passes(2)
	if plan, w := f.get(f.plan.ID), f.get(waits.ID); plan.State == "done" || w.State != "todo" || len(f.attempts(waits.ID)) != 0 {
		t.Fatalf("with %s waiting on dropped work it is %s and its plan %s", waits.ID, w.State, plan.State)
	}
	f.mustOperator("drop", waits.ID)
	f.passes(2)
	if got := f.get(f.plan.ID); got.State != "done" {
		t.Errorf("with one task done and the rest dropped the plan is %s\n%s", got.State, f.logs)
	}
}

// One command drops several items, by name or ID and with no version, or
// none of them; a reopen carries on from the saved branch.
func TestSeveralTasksAreDroppedAtOnceAndReopenedOnTheirBranches(t *testing.T) {
	t.Parallel()
	f := newOpsFleet(t, "mac")
	one, two := f.task("Add a flag"), f.task("Add a page")
	f.passes(2)
	s1, s2 := f.session(one), f.session(two)
	h1, h2 := s1.commitLocal("flag.txt"), s2.commitLocal("page.txt")
	if code, _, errOut := f.engine("drop", one.ID, "t99"); code == 0 || f.get(one.ID).State != "running" {
		t.Fatalf("a drop naming an unknown task exited %d (%s) and left %s %s", code, errOut, one.ID, f.get(one.ID).State)
	}
	second := f.get(two.ID).Name
	if second == "" {
		second = two.ID
	}
	if said := f.change("drop", one.ID, second); !strings.HasPrefix(said[one.ID], "dropped") || !strings.HasPrefix(said[two.ID], "dropped") {
		t.Fatalf("dropped %q", said)
	}
	f.passes(4)
	s1.gone(h1)
	s2.gone(h2)
	if said := f.change("reopen", one.ID, two.ID); !strings.HasPrefix(said[one.ID], "reopened") || !strings.HasPrefix(said[two.ID], "reopened") {
		t.Fatalf("reopened %q", said)
	}
	f.passes(3)
	resumesOn(t, f.session(one), s1.branch, h1)
	resumesOn(t, f.session(two), s2.branch, h2)
}

// A dropped plan reopens as it was; a deleted one leaves every list, with its
// tasks, until it is restored, and then runs on from the saved branch.
func TestADeletedPlanLeavesEveryListAndIsRestored(t *testing.T) {
	t.Parallel()
	f := newOpsFleet(t, "mac")
	task := f.task("Add a flag")
	f.passes(2)
	s := f.session(task)
	head := s.commitLocal("flag.txt")
	f.mustOperator("drop", f.plan.ID)
	f.passes(4)
	s.gone(head)
	f.mustOperator("reopen", f.plan.ID)
	if plan, got := f.get(f.plan.ID), f.get(task.ID); plan.State != "planned" || plan.Coordinating || got.State != "todo" {
		t.Fatalf("reopened, the plan is %s (running %t) and its task %s", plan.State, plan.Coordinating, got.State)
	}

	f.mustOperator("delete", f.plan.ID)
	lists := func() string {
		return f.mustOperator("plan", "list") + f.mustOperator("task", "list", f.plan.ID) + f.mustOperator("summary") + f.mustOperator("inbox", "--operator")
	}
	if got := lists(); strings.Contains(got, `"`+f.plan.ID+`"`) || strings.Contains(got, "Add a flag") || strings.Contains(got, "Harden") {
		t.Errorf("deleted work is still listed: %s", got)
	}
	if said := f.change("restore", f.plan.ID); !strings.HasPrefix(said[f.plan.ID], "restored") || !strings.HasPrefix(said[task.ID], "reopened") {
		t.Fatalf("restored %q", said)
	}
	if got := lists(); !strings.Contains(got, "Harden") || !strings.Contains(got, "Add a flag") {
		t.Errorf("restored work is not listed: %s", got)
	}
	f.mustOperator("run", f.plan.ID)
	f.passes(3)
	resumesOn(t, f.session(task), s.branch, head)
}

// A running task moves to another plan and then out on its own as a one-shot,
// keeping its card, history and branch, and lands from there.
func TestATaskMovesToAnotherPlanAndOutOnItsOwn(t *testing.T) {
	t.Parallel()
	f, task, s := startedTask(t, "mac")
	head := s.commitLocal("flag.txt")
	dest := f.addPlan("Ship")
	f.mustOperator("task", "edit", task.ID, "--plan", dest.ID)
	f.passes(4)
	got := f.get(task.ID)
	if got.Plan != dest.ID || got.Body != task.Body || got.Title != task.Title {
		t.Fatalf("moved: %+v", got)
	}
	s.resumedAt(task, 2, head)

	f.mustOperator("task", "edit", task.ID, "--alone")
	f.passes(4)
	got = f.get(task.ID)
	own := f.get(got.Plan)
	if got.Plan == dest.ID || got.Plan == f.plan.ID || !own.OneShot || got.Body != task.Body {
		t.Fatalf("on its own: %+v in %+v", got, own)
	}
	s.resumedAt(task, 3, head)
	if !slices.ContainsFunc(f.updates(task.ID), func(u control.Update) bool { return u.Body == "Started" }) {
		t.Errorf("the session's update did not follow it")
	}
	s = f.session(task)
	s.review(s.commit("done.txt", "Finish the flag"), "Add a flag", "A flag.")
	f.passes(3)
	if got, own = f.get(task.ID), f.get(own.ID); got.State != "done" || own.State != "done" {
		t.Errorf("the one-shot's task is %s and its plan %s\n%s", got.State, own.State, f.logs)
	}
}

// A task added while the plan's final task holds the turn to deliver goes
// first: the turn is withdrawn, the task is integrated, and the plan is then
// delivered with it. Once the plan is delivered no task is added.
func TestATaskAddedDuringDeliveryIsDeliveredWithThePlan(t *testing.T) {
	t.Parallel()
	sc := newScenario(t)
	sc.integrateTasks()
	sc.passes(2)
	sc.session(sc.acc).finalTurn()
	body := filepath.Join(t.TempDir(), "card.md")
	writeFile(t, body, "## Outcome\n\nAn index.\n\n## Tests\n\n- Unit.\n")
	if h := control.Final(sc.get(sc.repo.ID)).Holder; h == nil || h.Task != sc.acc.ID {
		t.Fatalf("before the addition the turn is with %+v", h)
	}
	add := []string{"task", "create", "--repo", sc.repo.ID, "--word", "index", "--plan", sc.plan.ID, "--title", "Add the index", "--body-file", body}
	var out control.Response
	sc.decode(sc.mustOperator(add...), &out)
	late := *out.Item
	if acc := sc.get(sc.acc.ID); !slices.Contains(acc.Depends, late.ID) {
		t.Fatalf("the final task waits on %v, not the added %s", acc.Depends, late.ID)
	}
	if h := control.Final(sc.get(sc.repo.ID)).Holder; h != nil {
		t.Errorf("the turn is still with %+v", h)
	}
	sc.passes(3)
	s := sc.session(late)
	start := s.headOf()
	if start != sc.tip() {
		t.Fatalf("the added task started at %s, not the tip %s", start, sc.tip())
	}
	hl := s.candidate("index/index.txt", "Add the index")
	s.mustIntegrate(start, hl, control.ScopeFocused, focusedCommand)
	sc.pass()
	if sc.tip() != hl {
		t.Fatalf("the added task was not integrated: tip %s, want %s\n%s", sc.tip(), hl, sc.logs)
	}
	s.integrated()
	sc.passes(2)
	// The final task resumes on the branch it had, and refreshes it itself.
	final := sc.session(sc.acc)
	final.refresh(hl)
	final.finalTurn()
	n := final.openFinal()
	if code, errOut := final.requestDelivery(n); code != 0 {
		t.Fatalf("merge-ready: exit %d: %s", code, errOut)
	}
	sc.pass()
	if plan := sc.get(sc.plan.ID); plan.State != "done" || !slices.Equal(sc.github.merges, []int{n}) || sc.show(late).Landed != control.LandedDelivered {
		t.Fatalf("the plan is %s after merges %v, the added task landed %q\n%s", plan.State, sc.github.merges, sc.show(late).Landed, sc.logs)
	}
	if code, _, _ := sc.engine(add...); code == 0 {
		t.Error("a delivered plan took another task")
	}
}
