package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
)

// A session on one host moves its own task to the other, repeating the
// command under its key as after a lost reply. The coordinator pushes the
// commit it had not, closes its window, and starts a session there at that
// commit, told who moved it. The operator hears once.
func TestASessionMovesItsTaskToTheOtherHost(t *testing.T) {
	t.Parallel()
	f, task, s := startedTask(t, "box", "mac")
	dest := "mac"
	if s.h.name == dest {
		dest = "box"
	}
	if code, _, errOut := s.engine("task", "move", task.ID, "--host", dest); code != 1 || !strings.Contains(errOut, "--why") {
		t.Fatalf("a move with no reason exited %d: %s", code, errOut)
	}
	head := s.commitLocal("flag.txt")
	move := []string{"task", "move", task.ID, "--host", dest, "--why", "Only that host shows the fault", "--request-key", "move-1"}
	first := s.must(move...)
	if again := s.must(move...); again != first {
		t.Errorf("the repeated move printed\n%s\nafter\n%s", again, first)
	}
	var reply control.Response
	if err := json.Unmarshal([]byte(first), &reply); err != nil || !strings.Contains(reply.Next, "End your turn") {
		t.Fatalf("the reply %+v, %v", reply, err)
	}
	f.passes(2)
	next := f.session(task)
	if got := f.attempts(task.ID); len(got) != 2 || got[0].Reason != control.EndMoved || got[1].State != "running" || got[1].Host != dest || next.h.name != dest {
		t.Fatalf("after the move: %+v\n%s", got, f.logs)
	}
	if f.originAt(s.branch) != head || s.h.tmux.window(s.name) != nil {
		t.Errorf("origin is at %q, want %s; the old window: %+v", f.originAt(s.branch), head, s.h.tmux.window(s.name))
	}
	resumesOn(t, next, s.branch, head)
	if w := next.h.tmux.window(next.name); w == nil || !strings.Contains(w.command, "own session moved it here from host "+s.h.name) {
		t.Errorf("the new session is not told who moved it: %+v", w)
	}
	var told []string
	for _, u := range f.updates(task.ID) {
		if u.Recipient == "operator" {
			told = append(told, u.Next)
		}
	}
	if len(told) != 1 || told[0] != "engine task move "+task.ID+" --host "+s.h.name {
		t.Errorf("the operator's notices give %q", told)
	}
}
