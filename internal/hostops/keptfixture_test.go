package hostops

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/harness"
	"github.com/dinoderek/engine/internal/harness/harnesstest"
	"github.com/dinoderek/engine/internal/session"
)

// keptHarness is a harness on a kept session's terms: it appends its
// arguments to @LOG@, then draws an input box and reads lines. Some lines put
// it in a state: a dialog, a compaction, or an exit.
const keptHarness = `#!/bin/sh
printf '%s|%s\n' "$PWD" "$*" >> @LOG@
[ -z "${ENGINE_UNATTENDED+x}" ] || echo unattended >> @LOG@
echo "on attempt $ENGINE_ATTEMPT_ID"
box() { printf '──────\n❯ \n──────\033[1A\r\033[2C'; IFS= read -r line || exit 0; printf '\r\033[J'; }
while :; do
  box
  case $line in
  dialog) printf '\033[2J\033[HPick one\n  1. Tea\n'; IFS= read -r line;;
  /compact) echo COMPACTING; box; printf '\033[2J\033[H';;
  bye) exit 3;;
  *) echo "got: $line";;
  esac
done
`

const (
	conv1 = "conv-1"
	conv2 = "conv-2"
)

// keptHost is a host that keeps sessions for real: a private tmux server,
// real git with a bare remote, and keptHarness.
type keptHost struct {
	Deps
	t      *testing.T
	fake   *harnesstest.Fake
	log    string
	remote string
	now    time.Time
	state  harness.State
}

func newKeptHost(t *testing.T) *keptHost {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	h := newHome(t, "mac")
	k := &keptHost{t: t, log: filepath.Join(h.dir, "launched"), remote: "file://" + filepath.Join(bareRemote(t), "o", "r.git"), now: fixedNow(),
		state: harness.State{State: session.StateWaiting, Address: "https://apps.example/a7"}}
	write(t, h.bin, strings.ReplaceAll(keptHarness, "@LOG@", k.log), 0o755)
	k.fake = &harnesstest.Fake{Called: "claude", Named: true}
	k.fake.Look = func(runs map[string]session.Run) harness.Snapshot {
		snap := harness.Snapshot{Sessions: map[string]harness.State{}}
		for name := range runs {
			snap.Sessions[name] = k.state
		}
		return snap
	}
	tm := privateTmux(t)
	tm.Sleep = func(time.Duration) { time.Sleep(50 * time.Millisecond) } // for the terminal to echo
	k.Deps = Deps{Run: realGit, Exec: session.Exec, Tmux: tm, Home: h.dir, Getenv: func(string) string { return "" },
		Now: func() time.Time { return k.now }, Harnesses: harness.NewAdapters(k.fake)}
	return k
}

func (k *keptHost) request() OpenSessionRequest {
	return OpenSessionRequest{Request: "open-1", Name: "n1", Repo: "o/r", Remote: k.remote, Harness: "claude", Title: "n1 · Faster gates",
		Conversation: conv1, Kickoff: "Read the brief.", URL: "http://127.0.0.1:1", Credential: strings.Repeat("c", 64), Attempt: "a7"}
}

func (k *keptHost) open(r OpenSessionRequest) OpenedSession {
	k.t.Helper()
	out, err := OpenSession(k.Deps, r)
	if err != nil {
		k.t.Fatal(err)
	}
	return out
}

func (k *keptHost) read(name string) SessionReport {
	k.t.Helper()
	out, err := ReadSession(k.Deps, ReadSessionRequest{Name: name})
	if err != nil {
		k.t.Fatal(err)
	}
	return out
}

func (k *keptHost) launches(n int) []string {
	k.t.Helper()
	var lines []string
	eventually(k.t, fmt.Sprintf("%d launches", n), func() bool {
		data, _ := os.ReadFile(k.log)
		lines = strings.Split(strings.TrimSpace(string(data)), "\n")
		return len(data) > 0 && len(lines) >= n
	})
	if len(lines) != n {
		k.t.Fatalf("launched %q, want %d", lines, n)
	}
	return lines
}

// screen waits for the window to show text.
func (k *keptHost) screen(window, text string) {
	k.t.Helper()
	eventually(k.t, text+" on the screen", func() bool {
		got, err := k.Tmux.Screen(window)
		return err == nil && strings.Contains(got, text)
	})
}

func (k *keptHost) typeLine(key, text string) (TypedSession, error) {
	return TypeSession(k.Deps, TypeSessionRequest{Name: "n1", Request: key, Text: text})
}

// refused checks that err is a refusal that holds text.
func refused(t *testing.T, what string, err error, text string) {
	t.Helper()
	var r *RefusedError
	if !errors.As(err, &r) || !strings.Contains(r.Reason, text) {
		t.Errorf("%s: %v, want a refusal with %q", what, err, text)
	}
}

func (k *keptHost) typeKeys(window, keys string) {
	k.t.Helper()
	if _, err := k.Tmux.Run(k.Tmux.Bin, "-L", k.Tmux.Socket, "send-keys", "-t", "=engine:"+window, keys); err != nil {
		k.t.Fatal(err)
	}
}
