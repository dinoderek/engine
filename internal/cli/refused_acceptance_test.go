package cli

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
)

// blockWindow leaves a dead window of the task's name on host h, as a
// session closed by hand can: while it is open the host refuses to launch
// the task there, transiently, changing nothing.
func blockWindow(h *opsHost, task control.Item) {
	if _, err := h.tmux.run("", "new-window", "-n", opsWindow(task), "-c", h.home); err != nil {
		panic(err)
	}
	h.tmux.end(opsWindow(task), 0, "")
}

// psStatus is the status engine ps prints for the task.
func psStatus(t *testing.T, f *opsFleet, task control.Item) (string, string) {
	t.Helper()
	var out control.Response
	if err := json.Unmarshal([]byte(f.mustOperator("ps")), &out); err != nil {
		t.Fatal(err)
	}
	for _, it := range out.Items {
		if it.ID == task.ID {
			return it.State, it.Status
		}
	}
	t.Fatalf("engine ps does not list %s", task.ID)
	return "", ""
}

// A task whose launch its host keeps refusing shows in engine ps as a
// refused dispatch, not running. engine task stop exits 0 on it, holding the
// task; the next pass ends the dispatch with no further launch. engine task
// move exits 0 on another, and the next pass ends its dispatch and
// dispatches it where it was moved: here the same host, once it accepts.
func TestStopAndMoveARefusedDispatchFromTheCommandLine(t *testing.T) {
	t.Parallel()
	f := newOpsFleet(t, "mac")
	mac := f.hosts["mac"]
	f.pass() // readiness
	stopped := f.task("Add a flag")
	blockWindow(mac, stopped)
	f.passes(2)
	refused := f.current(stopped)
	if refused.State != "dispatching" || refused.Refusals != 2 {
		t.Fatalf("the blocked launch left %+v\n%s", refused, f.logs)
	}
	state, status := psStatus(t, f, stopped)
	want := fmt.Sprintf("dispatching (refused 2 times since %s: ", refused.RefusedSince.UTC().Format("2006-01-02T15:04:05Z"))
	if state != "running" || !strings.HasPrefix(status, want) || !strings.Contains(status, "already has a window "+opsWindow(stopped)) {
		t.Errorf("engine ps shows %s, %q; want the status %q…", state, status, want)
	}

	f.mustOperator("task", "stop", stopped.ID)
	if got := f.get(stopped.ID); got.State != "todo" || !got.Held {
		t.Fatalf("the stop left %+v", got)
	}
	f.passes(2)
	if got := f.attempts(stopped.ID); len(got) != 1 || got[0].Reason != control.EndRefused || got[0].Ending != control.EndStopped || got[0].Refusals != 2 {
		t.Fatalf("after the stop's pass: %+v\n%s", got, f.logs)
	}
	if _, status = psStatus(t, f, stopped); status != "" {
		t.Errorf("the ended dispatch still shows %q", status)
	}

	// The next task is refused alike; the first one's window is closed.
	moved := f.task("Add a switch")
	f.task("Accept", stopped.ID, moved.ID) // a plan of several tasks has one that needs them all
	blockWindow(mac, moved)
	unblock(mac, stopped)
	f.passes(2)
	if at := f.current(moved); at.State != "dispatching" || at.Refusals != 2 {
		t.Fatalf("the second blocked launch left %+v\n%s", at, f.logs)
	}
	f.mustOperator("task", "move", moved.ID, "--host", "mac")
	unblock(mac, moved)
	f.pass()
	got := f.attempts(moved.ID)
	if len(got) != 2 || !got[0].Moved() || got[0].Reason != control.EndRefused || got[1].State != "running" || got[1].Host != "mac" {
		t.Fatalf("after the move's pass: %+v\n%s", got, f.logs)
	}
	if w := mac.tmux.window(opsWindow(moved)); w == nil || !strings.Contains(w.command, "The operator moved this task here from host mac.") {
		t.Errorf("the moved task's session does not say it was moved: %+v", w)
	}
}

// unblock closes the task's window on host h.
func unblock(h *opsHost, task control.Item) {
	if _, err := h.tmux.run("", "kill-window", "-t", h.tmux.window(opsWindow(task)).id); err != nil {
		panic(err)
	}
}
