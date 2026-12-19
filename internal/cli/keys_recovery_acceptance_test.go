package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/session"
)

func TestNamedKeyUnavailableHostsLeaveTaskWaitingWithoutAWindow(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, reason string
		change       func(*keyedFleet)
	}{
		{"missing", "the local key login is missing", func(*keyedFleet) {}},
		{"unusable", "failed file, ownership or permission checks", func(f *keyedFleet) {
			f.provision("devbox", firstFleetKey, "enrolled", 0)
			if err := os.Chmod(keyLoginPath(f.hosts["devbox"]), 0o644); err != nil {
				f.t.Fatal(err)
			}
		}},
		{"local login revoked", "the local key login is unusable", func(f *keyedFleet) {
			f.provision("devbox", firstFleetKey, "enrolled", 0)
			wantIn(f.t, f.keyStatusText("devbox"), fleetKeyName+" (codex): ready")
			writeFile(f.t, filepath.Join(f.hosts["devbox"].home, "bin", "fail-status"), "")
		}},
		{"older status", "does not advertise readiness", func(f *keyedFleet) {
			f.provision("devbox", firstFleetKey, "enrolled", 0)
			f.olderHost = "devbox"
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newKeyedFleet(t)
			tc.change(f)
			task := f.createTask("Wait for the declared login", fleetKeyName)
			f.passes(2)
			if at := f.attempts(task.ID); len(at) != 0 {
				t.Fatalf("unavailable fleet attempted to launch: %+v", at)
			}
			f.noTaskWindow(task)
			out := f.mustOperator("task", "show", task.ID)
			noFleetKey(t, "task wait reply", out)
			wantIn(t, out, "devbox", fleetKeyName, tc.reason)
			f.checkTraffic()
		})
	}
}

func TestNamedKeyRefusalRetryReplayStopAndMove(t *testing.T) {
	t.Parallel()
	f := newKeyedFleet(t)
	devbox, mac := f.hosts["devbox"], f.hosts["mac"]
	f.provision("devbox", firstFleetKey, "enrolled", 0)
	task := f.createTask("Keep the selected login across attempts", fleetKeyName)
	// The asynchronous readiness probe may finish in its first pass.
	devbox.beforeSpawn = func() {
		if err := os.Remove(keyLoginPath(devbox)); err != nil {
			t.Errorf("remove the login before spawn: %v", err)
		}
	}
	f.passes(2)
	first := f.current(task)
	if first.Reason != control.EndRefused || first.State != "ended" || first.Host != "devbox" || first.APIKeyName != fleetKeyName {
		t.Fatalf("spawn-time refusal: %+v", first)
	}
	wantIn(t, first.Refusal, "devbox", fleetKeyName, "missing")
	f.noTaskWindow(task)
	shown := f.mustOperator("attempt", "list", task.ID)
	noFleetKey(t, "attempt refusal reply", shown)
	wantIn(t, shown, "devbox", fleetKeyName, "missing")

	f.provision("devbox", rotatedFleetKey, "enrolled", 0)
	f.clock.add(control.RefusedHold + time.Second)
	devbox.tmux.respawnFails = 2 // interrupt launch after the retry reserves its attempt
	f.pass()
	retry := f.current(task)
	if retry.ID == first.ID || retry.APIKeyName != fleetKeyName || retry.State != "dispatching" {
		t.Fatalf("retry reservation: %+v", retry)
	}
	f.replayOnReservedHost(task, retry, devbox, mac)
	f.stopAndResumeKeyed(task, devbox, retry.ID)
	f.pass()
	f.moveKeyed(task, devbox, mac)
	f.checkTraffic()
}

func (f *keyedFleet) replayOnReservedHost(task control.Item, retry control.Attempt, reserved, spare *opsHost) {
	f.t.Helper()
	f.provision(spare.name, rotatedFleetKey, "enrolled", 0)
	if err := os.Remove(keyLoginPath(reserved)); err != nil {
		f.t.Fatal(err)
	}
	f.pass()
	wait := f.current(task)
	if wait.ID != retry.ID || wait.State != "dispatching" || wait.Host != reserved.name || wait.APIKeyName != fleetKeyName {
		f.t.Fatalf("replay did not keep the reservation: %+v", wait)
	}
	wantIn(f.t, wait.ReplayWait, reserved.name, fleetKeyName, "missing")
	if spare.tmux.window(opsWindow(task)) != nil {
		f.t.Fatal("replay opened a window on the other ready host")
	}
	f.provision(reserved.name, rotatedFleetKey, "enrolled", 0)
	f.pass()
	if at := f.checkKeyedAttempt(task, reserved, retry.ID); at.ReplayWait != "" {
		f.t.Fatalf("replay wait remained after launch: %q", at.ReplayWait)
	}
}

func (f *keyedFleet) noTaskWindow(task control.Item) {
	f.t.Helper()
	for _, h := range f.hosts {
		if w := h.tmux.window(opsWindow(task)); w != nil {
			f.t.Errorf("%s opened a window for an unavailable key", h.name)
		}
		h.tmux.mu.Lock()
		for _, call := range h.tmux.calls {
			if (strings.HasPrefix(call, "new-session ") || strings.HasPrefix(call, "new-window ")) &&
				strings.Contains(call, "-n "+opsWindow(task)+" ") {
				f.t.Errorf("%s tried to open a window for an unavailable key", h.name)
			}
		}
		h.tmux.mu.Unlock()
	}
}

func (f *keyedFleet) checkKeyedAttempt(task control.Item, host *opsHost, id string) control.Attempt {
	f.t.Helper()
	at := f.current(task)
	if at.ID != id || at.Host != host.name || at.Harness != "codex" || at.APIKeyName != fleetKeyName || at.State != "running" {
		f.t.Fatalf("keyed attempt: %+v, want %s running on %s", at, id, host.name)
	}
	s := f.session(task)
	rec, err := session.ReadRecord(s.dir)
	if err != nil || rec.APIKeyName != fleetKeyName || s.h != host {
		f.t.Fatalf("run record on %s: %+v, %v", s.h.name, rec, err)
	}
	if w := host.tmux.window(opsWindow(task)); w == nil || !strings.Contains(w.command, filepath.Dir(keyLoginPath(host))) {
		f.t.Fatalf("%s did not launch a window on the key home", host.name)
	}
	return at
}

func (f *keyedFleet) stopAndResumeKeyed(task control.Item, host *opsHost, previous string) {
	f.t.Helper()
	f.mustOperator("task", "stop", task.ID)
	stopped := f.get(task.ID)
	if !stopped.Held {
		f.t.Fatal("stop did not hold the task")
	}
	// Clearing the card's key while held must not change the resumed attempt's
	// billing route.
	f.mustOperator("task", "edit", task.ID, "--version", fmt.Sprint(stopped.Version), "--title", stopped.Title,
		"--body", stopped.Body, "--harness", "codex")
	f.pass()
	if f.get(task.ID).APIKeyName != "" || host.tmux.window(opsWindow(task)) != nil {
		f.t.Fatal("the held task retained its old card selection or window")
	}
	f.mustOperator("task", "resume", task.ID)
	f.pass()
	at := f.current(task)
	if at.ID == previous {
		f.t.Fatal("resume did not start a new attempt")
	}
	f.checkKeyedAttempt(task, host, at.ID)
}

func (f *keyedFleet) moveKeyed(task control.Item, source, dest *opsHost) {
	f.t.Helper()
	current := f.current(task)
	code, out, errOut := f.engine("task", "move", task.ID, "--host", "aaa")
	noFleetKey(f.t, "incompatible move reply", out+errOut)
	if code != 1 {
		f.t.Fatalf("incompatible move exited %d: %s%s", code, out, errOut)
	}
	wantIn(f.t, out+errOut, fleetKeyName, "aaa", "not declared")
	f.pass()
	after := f.checkKeyedAttempt(task, source, current.ID)
	if after.Window != current.Window || len(f.attempts(task.ID)) != 3 {
		f.t.Fatal("incompatible move changed the active execution")
	}
	f.mustOperator("task", "move", task.ID, "--host", dest.name)
	f.passes(2)
	moved := f.current(task)
	if moved.ID == current.ID || source.tmux.window(opsWindow(task)) != nil {
		f.t.Fatal("compatible move did not replace the source window")
	}
	f.checkKeyedAttempt(task, dest, moved.ID)
}
