package hostops

import (
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/harness"
	"github.com/dinoderek/engine/internal/session"
)

func (k *keptHost) tmux(args ...string) string {
	k.t.Helper()
	out, err := k.Tmux.Run(k.Tmux.Bin, append([]string{"-L", k.Tmux.Socket}, args...)...)
	if err != nil {
		k.t.Fatal(err)
	}
	return strings.TrimSpace(out)
}

// The session is the pane its harness runs in, whatever the operator does to
// the window around it.
func TestTheSessionIsItsHarnesssPane(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(k *keptHost, window string){
		"renamed": func(k *keptHost, window string) { k.tmux("rename-window", "-t", window, "mine") },
		"broken out to a window": func(k *keptHost, window string) {
			k.tmux("split-window", "-d", "-t", window, "sleep 60")
			k.tmux("break-pane", "-d", "-s", window, "-n", "mine")
		},
		"moved to another session": func(k *keptHost, window string) {
			k.tmux("new-session", "-d", "-s", "theirs", "-n", "shell", "sleep 60")
			k.tmux("move-window", "-s", window, "-t", "theirs:")
		},
		"split, on another program": func(k *keptHost, window string) {
			k.tmux("split-window", "-t", window, "printf '──────\\n❯ \\n──────\\n'; sleep 60")
		},
		"split, on a dead pane": func(k *keptHost, window string) {
			k.tmux("split-window", "-t", window, "true")
			eventually(k.t, "the other pane to end", func() bool {
				return strings.Contains(k.tmux("list-panes", "-t", window, "-F", "#{pane_dead}"), "1")
			})
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			k := newKeptHost(t)
			opened := k.open(k.request())
			k.screen(opened.Window, "❯")
			rec, _, err := readKept(k.Home, "n1")
			if err != nil {
				t.Fatal(err)
			}
			change(k, opened.Window)
			if got := k.read("n1"); !got.Alive || got.State != session.StateWaiting || got.Window != k.tmux("display-message", "-p", "-t", rec.Pane, "#{window_id}") {
				t.Errorf("report %+v", got)
			}
			if panes := k.tmux("list-panes", "-t", opened.Window, "-F", "#{pane_id}"); strings.Contains(panes, "\n") {
				k.tmux("set-option", "-w", "-t", opened.Window, "synchronize-panes", "on")
				_, err := k.typeLine("t0", "touch x")
				refused(t, "keys that other panes share", err, "synchronize-panes")
				k.tmux("set-option", "-w", "-t", opened.Window, "synchronize-panes", "off")
			}
			resume := k.request()
			resume.Request, resume.Resume = "open-2", true
			_, err = OpenSession(k.Deps, resume)
			refused(t, "opening beside it", err, "already has a live window")
			if got, err := k.typeLine("t1", "a round is due"); err != nil || got.Unconfirmed {
				t.Errorf("typed %+v, %v", got, err)
			}
			eventually(t, "the line in the harness's pane", func() bool {
				screen, err := k.Tmux.PaneScreen(rec.Pane)
				return err == nil && strings.Contains(screen, "got: a round is due")
			})
			if got, err := CloseSession(k.Deps, CloseSessionRequest{Name: "n1"}); err != nil || !got.WindowClosed || k.read("n1").Alive {
				t.Errorf("closed %+v, %v", got, err)
			}
			if panes, err := k.Tmux.Panes(); err != nil || strings.Contains(paneIDs(panes), rec.Pane+" ") {
				t.Errorf("panes %+v, %v", panes, err)
			}
		})
	}
}

func paneIDs(panes []session.Pane) string {
	var b strings.Builder
	for _, p := range panes {
		b.WriteString(p.ID + " ")
	}
	return b.String()
}

// A line that a dialog overtakes is left for the operator: no call types it
// again, even once the input is empty.
func TestAnOvertakenLineIsNotTypedTwice(t *testing.T) {
	t.Parallel()
	k := newKeptHost(t)
	opened := k.open(k.request())
	k.screen(opened.Window, "❯")
	run := k.Tmux.Run
	k.Tmux.Run = func(name string, args ...string) (string, error) {
		if line := strings.Join(args, " "); strings.Contains(line, "send-keys") && strings.Contains(line, "a round is due") {
			if _, err := run(name, args...); err != nil {
				return "", err
			}
			return run(name, "-L", k.Tmux.Socket, "send-keys", "-t", "=engine:"+opened.Window, " and more")
		}
		return run(name, args...)
	}
	got, err := k.typeLine("t1", "a round is due")
	if err != nil || !got.Unconfirmed || got.Repeated || got.Warning == "" {
		t.Errorf("typed %+v, %v", got, err)
	}
	k.Tmux.Run = run
	k.typeKeys(opened.Window, "Enter")
	k.screen(opened.Window, "got: a round is due and more")
	if got, err = k.typeLine("t1", "a round is due"); err != nil || !got.Unconfirmed || !got.Repeated {
		t.Errorf("typed again %+v, %v", got, err)
	}
	// A line refused before its first key may come again.
	k.state = harness.State{State: session.StateWaiting, Dialog: true}
	_, err = k.typeLine("t2", "next")
	refused(t, "at a dialog", err, "at a dialog")
	k.state = harness.State{State: session.StateWaiting}
	if got, err = k.typeLine("t2", "next"); err != nil || got.Unconfirmed || got.Repeated {
		t.Errorf("typed %+v, %v", got, err)
	}
	k.screen(opened.Window, "got: next")
}

// A window that is gone still says when its usage limit resets, and the key
// that signs its text, for a caller that missed its opening.
func TestAGoneSessionReportsItsLimitAndKey(t *testing.T) {
	t.Parallel()
	k := newKeptHost(t)
	k.fake.Marked = func(dir string) (int64, bool) { return 1700000000, strings.Contains(dir, "n1") }
	opened := k.open(k.request())
	if got := k.read("n1"); got.PaneKey != opened.PaneKey || got.PaneKey == "" || got.ResetsAt != 0 {
		t.Errorf("alive: %+v, opened with %+v", got, opened)
	}
	if err := k.Tmux.KillWindow(opened.Window); err != nil {
		t.Fatal(err)
	}
	if got := k.read("n1"); got.Alive || got.PaneKey != opened.PaneKey || got.ResetsAt != 1700000000 {
		t.Errorf("gone: %+v", got)
	}
}
