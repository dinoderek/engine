package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
)

// An operator tells a session to pause its plan. The session's own engine
// plan stop, repeated under its key, holds its task beside the plan and
// withdraws its open question; the coordinator pushes its commits, closes
// its window and keeps its uncommitted changes. Its host's one heavy slot is
// then free, and another plan's waiting heavy task takes it. The two
// commands the notice gives resume the task on its branch.
func TestASessionStopsItsPlanAndFreesItsHeavySlot(t *testing.T) {
	t.Parallel()
	f := newOpsFleet(t, "mac")
	f.extra["mac"] = "capabilities = [\"vm\"]\nmax_heavy_sessions = 1\n"
	f.writeConfig()
	data, err := os.ReadFile(filepath.Join(f.hosts["mac"].home, ".config", "engine", "hosts.toml"))
	if err != nil {
		t.Fatal(err)
	}
	f.config = strings.Replace(string(data), "reserve_gb = 8\n", "reserve_gb = 8\nheavy_capabilities = [\"vm\"]\n", 1)
	f.writeConfig()
	heavy := func(plan, title string) control.Item {
		return f.create(control.Item{Kind: "task", Repo: f.repo.ID, Plan: plan, Title: title, Body: "## Outcome\n\n" + title + ".\n\n## Tests\n\n- Unit.\n", Requires: []string{"vm"}})
	}
	task := heavy(f.plan.ID, "Boot the image")
	f.passes(2)
	s := f.session(task)
	s.must("tell", task.ID, "Started")
	other := f.create(control.Item{Kind: "plan", Repo: f.repo.ID, Title: "Other", Body: "## Outcome\n\nDone.\n"})
	waiting := heavy(other.ID, "Test the image")
	f.call(control.Request{Op: "approve", ID: other.ID, Version: f.get(other.ID).Version})
	f.call(control.Request{Op: "run", ID: other.ID})
	f.passes(3)
	if got := f.attempts(waiting.ID); len(got) != 0 {
		t.Fatalf("the waiting task started beside the only heavy session: %+v", got)
	}
	wantRow(t, f.mustOperator("host", "status", "--all"), "mac", "yes", "1 of 2 (heavy 0 of 1)", "-", "ready")

	head := s.commitLocal("image.txt")
	draft := filepath.Join(s.worktree, "draft.txt")
	writeFile(t, draft, "draft\n")
	question := askAndHold(t, s, "Which image?")
	if code, _, errOut := s.engine("plan", "stop", f.plan.ID); code != 1 || !strings.Contains(errOut, "--why") {
		t.Fatalf("a stop with no reason exited %d: %s", code, errOut)
	}
	stop := []string{"plan", "stop", f.plan.ID, "--why", "The operator said: pause the plan", "--request-key", "stop-1"}
	first := s.must(stop...)
	if again := s.must(stop...); again != first {
		t.Errorf("the repeated stop printed\n%s\nafter\n%s", again, first)
	}
	var reply control.Response
	if err := json.Unmarshal([]byte(first), &reply); err != nil || !strings.Contains(reply.Next, "End your turn") {
		t.Fatalf("the reply %+v, %v", reply, err)
	}
	if code, _, errOut := f.engine("resolve", strconv.Itoa(question), "The small one"); code != 1 || !strings.Contains(errOut, "was withdrawn") {
		t.Errorf("a late answer exited %d: %s", code, errOut)
	}
	f.passes(2)
	if got := f.attempts(task.ID); len(got) != 1 || got[0].Reason != control.EndStopped || f.originAt(s.branch) != head || s.h.tmux.window(s.name) != nil {
		t.Fatalf("after the stop: attempts %+v, origin at %q, want %s\n%s", got, f.originAt(s.branch), head, f.logs)
	}
	if got := f.attempts(waiting.ID); len(got) != 1 || got[0].State != "running" {
		t.Fatalf("the freed slot started no waiting task: %+v\n%s", got, f.logs)
	}

	// The waiting task's work is done, so the slot is free for the resume.
	f.mustOperator("task", "stop", waiting.ID)
	for _, command := range strings.Split(resumeCommand(t, f), " && ") {
		f.mustOperator(strings.Fields(command)[1:]...)
	}
	f.passes(2)
	s.resumedAt(task, 2, head)
	if got, err := os.ReadFile(draft); err != nil || string(got) != "draft\n" {
		t.Errorf("the uncommitted draft: %q, %v", got, err)
	}
}

// resumeCommand is the next step of the one notice about the fleet's plan.
func resumeCommand(t *testing.T, f *opsFleet) string {
	t.Helper()
	var next []string
	for _, u := range f.updates(f.plan.ID) {
		if u.Kind == "say" && u.Recipient == "operator" {
			next = append(next, u.Next)
		}
	}
	if len(next) != 1 {
		t.Fatalf("notices' next steps %q, want one", next)
	}
	return next[0]
}
