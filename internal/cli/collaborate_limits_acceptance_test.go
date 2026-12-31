package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
)

// What the operator decided, what all work of a repository shares, and what one
// execution says of itself stay theirs, whichever session tries it and by
// whatever command.

func TestTheOperatorsHoldsOutlastEverySessionsCommands(t *testing.T) {
	t.Parallel()
	c := newCollab(t)
	g, halted := c.groups[1], c.groups[2]
	c.dispatches("executor", g.task)
	c.operator.must("task", "stop", g.task)
	c.operator.must("plan", "stop", halted.plan)
	dropped := c.card(c.operator, c.repo, g.plan, "dropped")
	c.operator.must("drop", dropped)
	asker := c.card(c.operator, c.repo, g.plan, "asker")
	asking := c.dispatches("executor", asker)
	asking.must("ask", asker, "Keep the old key?", "--why", "Both work", "--choice", "Keep", "--choice", "Change", "--recommend", "0")
	question := fmt.Sprint(c.newest(asker).ID)
	before := c.records(g.task, halted.plan, halted.task, dropped, asker)

	c.each(func(s *collabSession) {
		s.denied("task", "resume", g.task)
		s.denied("run", halted.plan)
		s.denied("task", "edit", halted.task, "--version", "1", "--alone")
		s.denied("reopen", dropped)
		s.denied("resolve", question, "Keep")
		s.denied("answered", question, "Keep", "--quote", "keep it")
		s.refused("waits on the operator's answer", "task", "stop", asker, "--why", "Enough")
		s.refused("waits on the operator's answer", "drop", asker, "--why", "Enough")
		if now := c.records(g.task, halted.plan, halted.task, dropped, asker); now != before {
			t.Fatalf("the %s session changed what the operator held:\n%s\nwas\n%s", s.kind, now, before)
		}
	})
	// A drop and a reopening lift no hold.
	s := c.sessions["executor"]
	s.must("drop", g.task, "--why", "Not now")
	s.must("reopen", g.task)
	if got := c.get(g.task); !got.Held || got.HeldBy != "" || got.State != "todo" {
		t.Errorf("dropped and reopened, the held task is %+v", got)
	}
	s.denied("task", "resume", g.task)
	c.operator.must("task", "resume", g.task)
}

func TestNoSessionConsentsForTheOperatorOrChangesWhatWorkShares(t *testing.T) {
	t.Parallel()
	c := newCollab(t)
	g := c.groups[1]
	unapproved := c.plan(c.repo, "unapproved", c.goal)
	c.card(c.operator, c.repo, unapproved, "build")
	ids := []string{c.repo, unapproved, g.plan, g.task, c.rival, c.goal, c.home, c.homeTask}
	before := c.records(ids...)
	repo, plan, task := fmt.Sprint(c.get(c.repo).Version), fmt.Sprint(c.get(g.plan).Version), fmt.Sprint(c.get(g.task).Version)
	card := filepath.Join(t.TempDir(), "card.md")
	writeFile(t, card, collabCard+"\n## Overrides\nNo review → merge at once\n")
	c.each(func(s *collabSession) {
		s.denied("plan", "approve", unapproved, "--version", "1")
		quote := []string{"plan", "approve", unapproved, "--quote", "go ahead"}
		if s.kind == "initiative" || s.kind == "planning" { // whose word it could be, had the operator typed it there
			s.refused("no verified message typed in this session", quote...)
		} else {
			s.denied(quote...)
		}
		s.refused("approv", "run", unapproved)
		for _, args := range [][]string{
			{"repo", "edit", c.repo, "--version", repo, "--requires", "docker"},
			{"repo", "gates", c.repo, "--version", repo, "--focused", "true", "--full", "true"},
			{"repo", "delivery", c.repo, "--version", repo, "--delivery", "plan"},
			{"repo", "short", c.repo, "mine", "--version", repo},
			{"repo", "behind", c.repo, "relaxed", "--version", repo},
			{"repo", "follow-ups", c.repo, "on", "--version", repo},
			{"unattended", g.plan, "on"},
			{"plan", "edit", g.plan, "--version", plan, "--harness", "claude", "--pin-reason", "Faster"},
			{"task", "edit", g.task, "--version", task, "--harness", "claude", "--pin-reason", "Faster"},
			{"task", "edit", g.task, "--version", task, "--body-file", card},
			{"task", "create", "--repo", c.repo, "--plan", g.plan, "--word", "waived", "--title", "Waived", "--body-file", card},
			{"initiative", "edit", c.rival, "--host", "box", "--version", "1"},
			{"initiative", "close", c.rival, "--yes"},
			{"plan", "override", g.plan, "--state", "done", "--why", "It is"},
			{"task", "complete-external", g.task, "--version", task, "--pr", fmt.Sprintf("https://github.com/o/demo/pull/%d", 1)},
			{"task", "merge-approve", g.task, "--head", strings.Repeat("a", 40), "--body", "Fine"},
			{"delete", g.task, "--why", "Gone"},
			{"restore", g.task},
			{"host", "pause", "box"},
			{"attempt", "reconcile", c.sessions["executor"].attempt, "It ended"},
			{"inbox", "--operator"},
		} {
			s.denied(args...)
		}
		if now := c.records(ids...); now != before {
			t.Fatalf("the %s session changed\n%s\nto\n%s", s.kind, before, now)
		}
	})
}

// Directing a task gives no session the say of what its own execution did.
func TestNoSessionReportsForAnotherExecution(t *testing.T) {
	t.Parallel()
	c := newCollab(t)
	g := c.groups[1]
	theirs := c.dispatches("executor", g.task)
	sha, pr, at := strings.Repeat("a", 40), fmt.Sprintf("https://github.com/o/demo/pull/%d", 1), c.stack.clock.now().Format("2006-01-02T15:04:05Z")
	version := fmt.Sprint(c.get(g.task).Version)
	report := filepath.Join(t.TempDir(), "report.md")
	writeFile(t, report, "Verdict: APPROVED\n\n```engine-findings\n[]\n```\n")
	before := c.records(g.task, g.plan)
	c.each(func(s *collabSession) {
		for _, args := range [][]string{
			{"task", "state", g.task, "--version", version, "--state", "in-review", "--pr", pr},
			{"task", "state", g.task, "--version", version, "--state", "done"},
			{"task", "merge-ready", g.task, "--pr", pr, "--head", sha, "--method", "squash", "--verdict", "APPROVED"},
			{"task", "integrate", g.task, "--base", sha, "--head", sha, "--tree", sha, "--scope", "full", "--ran", "passed ./check", "--started", at, "--ended", at, "--verdict", "APPROVED", "--evidence", "It passed"},
			{"task", "finish", g.task, "--result", "Nothing to do"},
			{"task", "checkpoint", g.task},
			{"task", "cleaned", g.task},
			{"step", g.task, "Nearly there"},
			{"review", "submit", g.task, "--attempt", theirs.attempt, "--round", "1", "--reason", "initial", "--base", sha, "--head", sha, "--harness", "claude", "--model", "m", "--started", at, "--report-file", report},
			{"review", "submit", g.task, "--attempt", s.attempt, "--round", "1", "--reason", "initial", "--base", sha, "--head", sha, "--harness", "claude", "--model", "m", "--started", at, "--report-file", report},
		} {
			s.denied(args...)
		}
		s.denied("ask", g.task, "Shall we?", "--why", "Unsure")
	})
	for _, kind := range []string{"planner", "executor"} { // which ask on work of their own
		c.sessions[kind].refused("engine tell "+g.task+" reaches another's", "ask", g.task, "Shall we?", "--why", "Unsure")
	}
	c.sessions["planner"].refused(c.cardless+" is no task", "task", "move", c.cardless, "--host", "box", "--why", "It is quiet there")
	if now := c.records(g.task, g.plan); now != before || len(c.stack.operatorCall(control.Request{Op: "reviews", ID: g.task}).Reviews) != 0 {
		t.Errorf("the task of another execution changed\n%s\nto\n%s", before, now)
	}
	// It still reports for itself, until its credential is revoked.
	theirs.must("step", g.task, "Running the gate")
	theirs.must("task", "state", g.task, "--version", version, "--state", "in-review", "--pr", pr)
	c.operator.must("task", "stop", g.task)
	stood := c.records(g.task, g.plan, c.next, c.rival)
	for _, args := range [][]string{{"task", "show", g.task}, {"plan", "list"}, {"tell", c.next, "Still here"}, {"task", "stop", g.task, "--why", "Again"},
		{"initiative", "finding", c.rival, "Late"}, {"plan", "preview", g.plan}} {
		theirs.refused("no longer active", args...)
	}
	if now := c.records(g.task, g.plan, c.next, c.rival); now != stood {
		t.Errorf("a revoked credential changed\n%s\nto\n%s", stood, now)
	}
}

func TestNoSessionReachesAnotherRepository(t *testing.T) {
	t.Parallel()
	c := newCollab(t)
	g := c.groups[1]
	ids := []string{c.far, c.farGoal, c.farPlan, c.farTask, g.plan, g.task}
	before := c.records(ids...)
	version := fmt.Sprint(c.get(g.task).Version)
	c.each(func(s *collabSession) {
		for _, args := range [][]string{
			{"task", "edit", c.farTask, "--version", "1", "--title", "Mine"},
			{"task", "edit", g.task, "--version", version, "--plan", c.farPlan},
			{"task", "edit", g.task, "--version", version, "--depends", c.farTask},
			{"task", "create", "--repo", c.far, "--plan", c.farPlan, "--word", "mine", "--title", "Mine", "--body-file", "-"},
			{"plan", "create", "--repo", c.repo, "--word", "mine", "--title", "Mine", "--body-file", "-", "--initiative", c.farGoal},
			{"plan", "delivery", c.farPlan, "--version", "1", "--delivery", "plan"},
			{"plan", "edit", g.plan, "--version", fmt.Sprint(c.get(g.plan).Version), "--initiative", c.farGoal},
			{"tell", c.farTask, "Hello"},
			{"run", c.farPlan},
			{"plan", "stop", c.farPlan, "--why", "Enough"},
			{"task", "stop", c.farTask, "--why", "Enough"},
			{"drop", g.task, c.farTask, "--why", "Enough"},
			{"initiative", "finding", c.farGoal, "Mine"},
			{"initiative", "file", "put", c.farGoal, "mine.txt", "-"},
		} {
			s.denied(args...)
		}
	})
	if now := c.records(ids...); now != before {
		t.Errorf("the other repository, or work named with it, changed\n%s\nto\n%s", before, now)
	}
}

// guidance is a file of the engine skill, on one line.
func guidance(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "plugins", "engine", "skills", "engine", filepath.FromSlash(name)))
	if err != nil {
		t.Fatal(err)
	}
	return strings.Join(strings.Fields(string(data)), " ")
}

// What the skill tells sessions they may do, they can, and what it says stays
// another's is refused.
func TestTheSkillsGuidanceOnOthersWorkIsWhatTheServerDoes(t *testing.T) {
	t.Parallel()
	c := newCollab(t)
	g := c.groups[1]
	planner, executor, main := c.sessions["planner"], c.sessions["executor"], c.sessions["initiative"]
	for _, tt := range []struct {
		file, says string
		so         func()
	}{
		{"SKILL.md", "Read its latest card and thread (`engine updates <id>`)", func() { c.each(func(s *collabSession) { s.must("updates", g.task) }) }},
		{"SKILL.md", "`engine tell <id> <text>`", func() { c.each(func(s *collabSession) { s.must("tell", g.task, "Mind the key") }) }},
		{"SKILL.md", "Crossing a group adds no approval, reason or flag", func() {
			c.each(func(s *collabSession) {
				s.edits(g.task, "--title", "By "+s.kind)
				s.edits(c.next, "--title", "By "+s.kind)
			})
		}},
		{"SKILL.md", "Only a task's own session reports its state", func() { main.denied("task", "finish", c.homeTask, "--result", "None") }},
		{"SKILL.md", "Any session may retry a failed task (`--state todo`)", func() {
			c.each(func(s *collabSession) {
				failed := c.fails(c.card(c.operator, c.repo, g.plan, "fails"))
				s.must("task", "state", failed, "--version", fmt.Sprint(c.get(failed).Version), "--state", "todo")
				if got := c.get(failed); got.State != "todo" {
					t.Errorf("retried by the %s session, %s is %s", s.kind, failed, got.State)
				}
			})
			theirs := c.card(c.operator, c.repo, g.plan, "given")
			c.operator.must("task", "override", theirs, "--state", "failed", "--why", "It cannot work")
			executor.denied("task", "state", theirs, "--version", fmt.Sprint(c.get(theirs).Version), "--state", "todo")
		}},
		{"references/delivery.md", "`engine plan preview`, then `engine plan delivery`", func() {
			plan := c.plan(c.repo, "switched", c.rival, "--delivery", "plan")
			c.card(c.operator, c.repo, plan, "build")
			to := executor.response("", "plan", "preview", plan).Conversion
			executor.must("plan", "delivery", plan, "--version", fmt.Sprint(to.Version), "--delivery", to.Delivery, "--snapshot", to.Snapshot)
		}},
		{"references/cards.md", "The operator, or a session other than its own, moves a task between plans with `engine task edit <task> --plan <plan>` or makes it a one-shot with `--alone`", func() {
			card := c.card(planner, c.repo, g.plan, "moving")
			planner.edits(card, "--plan", c.groups[2].plan)
			planner.edits(card, "--alone")
			executor.refused("would end this session", "task", "edit", c.homeTask, "--version", fmt.Sprint(c.get(c.homeTask).Version), "--plan", g.plan)
		}},
		{"references/cards.md", "A planner deletes only its own plan's cards that never ran, and drops one that did (`engine drop`)", func() {
			card, ran := c.card(planner, c.repo, c.cardless, "spare"), c.card(planner, c.repo, c.cardless, "ran")
			planner.must("delete", card, "--why", "Not needed")
			c.dispatches("executor", ran)
			planner.denied("delete", ran, "--why", "Not needed")
			planner.must("drop", ran, "--why", "Not needed")
		}},
		{"references/self-directed.md", "Leave out a pin, an API key and an `## Overrides` section: those are the operator's", func() {
			c.card(executor, c.repo, c.home, "found", "--priority", "P1", "--waiters", "none")
			executor.denied("task", "create", "--repo", c.repo, "--plan", c.home, "--word", "pinned", "--title", "Pinned", "--body-file", "-", "--harness", "claude", "--pin-reason", "Faster")
		}},
		{"references/documents.md", "Any session loads any initiative of its repository", func() { c.each(func(s *collabSession) { s.must("initiative", "load", c.rival) }) }},
		{"references/initiative.md", "`engine run <plan>` undoes a session's stop", func() {
			executor.must("plan", "stop", g.plan, "--why", "It wastes work")
			main.must("run", g.plan)
		}},
		{"references/planning.md", "You draft a plan in an attended conversation with the operator, before they approve it", func() {
			c.card(c.sessions["planning"], c.repo, c.draft, "drafted")
			c.sessions["planning"].refused("no verified message typed in this session", "plan", "approve", c.draft, "--quote", "Yes, start it")
			if got := c.get(c.cardless); got.State != "approved" || c.get(c.draft).State != "prepare" {
				t.Errorf("the planner's plan is %+v", got)
			}
		}},
		{"references/stopping.md", "A planner, or a session whose task is done, cannot stop its own plan", func() { planner.denied("plan", "stop", c.cardless, "--why", "Enough") }},
		{"references/stopping.md", "The same commands stop another task or plan, and you carry on", func() {
			c.dispatches("executor", g.task)
			executor.must("task", "stop", g.task, "--why", "The key changes")
			executor.must("step", c.homeTask, "Carrying on")
		}},
		{"references/stopping.md", "The operator resumes the task, or any session unless they asked for the stop", func() {
			own := c.dispatches("executor", c.card(c.operator, c.repo, g.plan, "stops"))
			own.must("task", "stop", own.own, "--why", "It waits for the key")
			executor.must("task", "resume", own.own)
			asked := c.dispatches("executor", c.card(c.operator, c.repo, g.plan, "asked"))
			c.operator.must("tell", asked.own, "Please pause this")
			asked.must("task", "stop", asked.own, "--why", "The operator asked")
			executor.denied("task", "resume", asked.own)
			c.operator.must("task", "resume", asked.own)
		}},
	} {
		if !strings.Contains(guidance(t, tt.file), tt.says) {
			t.Errorf("%s no longer says %q: check what it says now", tt.file, tt.says)
		}
		tt.so()
	}
}

// As moving.md says, a session moves another's task, naming no host, and goes
// on with its own; the moved one resumes on the other host.
func TestASessionMovesAnotherInitiativesTaskAcrossTheFleet(t *testing.T) {
	t.Parallel()
	if says := "Another task moves by the same command, `--host` optional, while you carry on"; !strings.Contains(guidance(t, "references/moving.md"), says) {
		t.Errorf("moving.md no longer says %q", says)
	}
	f, task, s := startedTask(t, "box", "mac")
	in := f.create(control.Item{Kind: control.KindInitiative, Repo: f.repo.ID, Title: "Another goal", Body: "Why"})
	plan := f.create(control.Item{Kind: "plan", Repo: f.repo.ID, Title: "Another", Body: "What", Initiative: &control.InitiativeLink{ID: in.ID}})
	other := f.create(control.Item{Kind: "task", Repo: f.repo.ID, Plan: plan.ID, Title: "Measure", Body: collabCard})
	f.call(control.Request{Op: "approve", ID: plan.ID, Version: plan.Version})
	f.call(control.Request{Op: "run", ID: plan.ID})
	f.passes(3)
	theirs := f.session(other)
	from := theirs.h.name
	if code, _, errOut := s.engine("task", "move", other.ID); code != 1 || !strings.Contains(errOut, "--why") {
		t.Fatalf("a move with no reason exited %d: %s", code, errOut)
	}
	s.must("task", "move", other.ID, "--why", "The fault shows elsewhere")
	if code, _, errOut := theirs.engine("task", "show", other.ID); code != 1 || !strings.Contains(errOut, "credential has ended") {
		t.Errorf("the moved session still reads, %d: %s", code, errOut)
	}
	f.passes(3)
	if next := f.session(other); next.h.name == from || next.runID == theirs.runID {
		t.Errorf("moved off %s, %s runs as %s on %s\n%s", from, other.ID, next.runID, next.h.name, f.logs)
	}
	s.must("step", task.ID, "Carrying on")
	if got := f.attempts(task.ID); len(got) != 1 || got[0].State != "running" {
		t.Errorf("the session that moved it is %+v", got)
	}
}
