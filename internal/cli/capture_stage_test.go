package cli

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/session"
)

// newStageWorld is a repository in run-1, an engine session, that captures
// its gates. Its runners' beats are 50 ms, and engine itself does nothing.
func newStageWorld(t *testing.T) captureWorld {
	t.Helper()
	w := newCaptureWorld(t)
	captureScript(t, filepath.Join(w.bin, "sleep"), "#!/bin/sh\nexec /bin/sleep 0.05\n")
	captureScript(t, filepath.Join(w.bin, "engine"), "#!/bin/sh\necho \"$*\" >>calls\n")
	if out, err := w.command(t, "git", "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	w.env = append(w.env, "ENGINE_RUN_DIR="+filepath.Join(w.bin, "run-1"))
	return w
}

func (w captureWorld) stages() []session.TestStage {
	return session.TestStages(w.root, "run-1", time.Now())
}

// shown waits for the world's gates to be in these states, those running first.
func (w captureWorld) shown(t *testing.T, states ...string) []session.TestStage {
	t.Helper()
	var got []session.TestStage
	eventually(t, "gates", func() bool {
		got = w.stages()
		if len(got) != len(states) {
			return false
		}
		for i, s := range got {
			if s.State != states[i] {
				return false
			}
		}
		return true
	})
	return got
}

// blocked is a gate that says it began, in the file name.on, and then waits
// for name.off, or for the end of the test, which removes name.on (begun).
func blocked(name string) string {
	return "touch " + name + ".on; until [ -e " + name + ".off ] || [ ! -e " + name + ".on ]; do /bin/sleep 0.02; done"
}

func (w captureWorld) begun(t *testing.T, name string) {
	t.Helper()
	on := filepath.Join(w.root, name+".on")
	t.Cleanup(func() { _ = os.Remove(on) })
	eventually(t, name, func() bool { _, err := os.Stat(on); return err == nil })
}

func (w captureWorld) release(t *testing.T, name string) {
	t.Helper()
	writeFile(t, filepath.Join(w.root, name+".off"), "")
}

// A captured gate is seen running, stays fresh however long it runs, and ends
// as it ended, while its exit status, output and one capture stay its own.
func TestCaptureShowsItsGate(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, flag, end, state, stage string
		code                          int
	}{
		{"pass", "--full", "exit 0", session.StagePassed, "full", 0},
		{"fail", "--focused", "exit 17", session.StageFailed, "focused", 17},
		{"interrupted", "", "kill -TERM $$", session.StageStopped, "gate", 143},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w := newStageWorld(t)
			args := []string{w.helper}
			if tc.flag != "" {
				args = append(args, tc.flag)
			}
			cmd := w.command(t, "sh", append(args, "sh", "-c", "echo out; "+blocked("gate")+"; echo err >&2; "+tc.end)...)
			var out, errOut syncBuffer
			cmd.Stdout, cmd.Stderr = &out, &errOut
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			w.begun(t, "gate")
			first := w.shown(t, session.StageRunning)[0]
			if first.Stage != tc.stage || first.Source != "capture" || first.Lanes != nil || !first.Ended.IsZero() {
				t.Fatalf("running: %+v", first)
			}
			eventually(t, "a later beat", func() bool { s := w.stages(); return len(s) == 1 && s[0].LastSeen.After(first.LastSeen) })
			w.release(t, "gate")
			_ = cmd.Wait()
			if cmd.ProcessState.ExitCode() != tc.code || out.String() != "out\n" || w.read("calls") == "" || tc.code != 143 && errOut.String() != "err\n" {
				t.Fatalf("the gate changed: %v, out %q, err %q, calls %q", cmd.ProcessState, out.String(), errOut.String(), w.read("calls"))
			}
			last := w.shown(t, tc.state)[0]
			if last.ID != first.ID || last.Stage != tc.stage || !last.Started.Equal(first.Started) || last.Ended.IsZero() {
				t.Fatalf("ended: %+v, began as %+v", last, first)
			}
		})
	}
}

// A wrapper that is killed takes its observation with it, and leaves nothing
// that keeps it fresh.
func TestCaptureKilledStopsItsObservation(t *testing.T) {
	t.Parallel()
	w := newStageWorld(t)
	cmd := w.command(t, "sh", w.helper, "sh", "-c", blocked("gate"))
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	w.begun(t, "gate")
	w.shown(t, session.StageRunning)
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	w.shown(t, session.StageStopped)
	w.release(t, "gate")
}

// However short a gate is, only its last word stays, and what gates killed
// long ago left behind goes.
func TestCaptureLeavesNoLitter(t *testing.T) {
	t.Parallel()
	w := newStageWorld(t)
	dir := filepath.Join(w.root, ".git", session.StageDir)
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	killed := filepath.Join(dir, "killed.json")
	writeFile(t, killed, "")
	old := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(killed, old, old); err != nil {
		t.Fatal(err)
	}
	for range 10 {
		if out, err := w.command(t, "sh", w.helper, "true").CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
	}
	eventually(t, "a tidy directory", func() bool {
		entries, err := os.ReadDir(dir)
		return err == nil && len(entries) == 1 && entries[0].Name() == "last.json"
	})
}

// Even with nothing to write, the watcher is there to be stopped at the end:
// the signal must never go to a process that took over its number.
func TestCaptureStopsOnlyItsOwnWatcher(t *testing.T) {
	t.Parallel()
	w := newStageWorld(t)
	writeFile(t, filepath.Join(w.root, ".git", session.StageDir), "in the way")
	captureScript(t, filepath.Join(w.bin, "sleep"), "#!/bin/sh\necho beat >>beats\nexec /bin/sleep 0.05\n")
	cmd := w.command(t, "sh", w.helper, "sh", "-c", blocked("gate"))
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	w.begun(t, "gate")
	eventually(t, "several beats", func() bool { return strings.Count(w.read("beats"), "beat") >= 3 })
	w.release(t, "gate")
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the watcher to stop", func() bool {
		before := w.read("beats")
		time.Sleep(200 * time.Millisecond) // four beats
		return w.read("beats") == before
	})
}

// Gates that overlap are two, and a gate inside a gate is the outer one.
func TestCaptureTellsOverlappingFromNestedGates(t *testing.T) {
	t.Parallel()
	w := newStageWorld(t)
	var cmds []*exec.Cmd
	for _, args := range [][]string{{"--full", "sh", "-c", blocked("a")}, {"--focused", "sh", w.helper, "--full", "sh", "-c", blocked("b")}} {
		cmd := w.command(t, "sh", append([]string{w.helper}, args...)...)
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		cmds = append(cmds, cmd)
	}
	w.begun(t, "a")
	w.begun(t, "b")
	got := w.shown(t, session.StageRunning, session.StageRunning)
	if got[0].ID == got[1].ID || got[0].Stage == got[1].Stage {
		t.Fatalf("overlapping gates: %+v", got)
	}
	w.release(t, "b")
	if err := cmds[1].Wait(); err != nil {
		t.Fatal(err)
	}
	if got = w.shown(t, session.StageRunning, session.StagePassed); got[0].Stage != "full" || got[1].Stage != "focused" {
		t.Fatalf("after one ended: %+v", got)
	}
	w.release(t, "a")
	if err := cmds[0].Wait(); err != nil {
		t.Fatal(err)
	}
	if got = w.shown(t, session.StagePassed); got[0].Stage != "full" {
		t.Fatalf("after both ended: %+v", got)
	}
}

// Whatever keeps an observation from being written, the gate runs, ends and
// is captured as ever, and nothing of it shows.
func TestCaptureOutlivesABrokenObservation(t *testing.T) {
	t.Parallel()
	for name, broken := range map[string]func(*testing.T, *captureWorld){
		"no git": func(t *testing.T, w *captureWorld) {
			captureScript(t, filepath.Join(w.bin, "git"), "#!/bin/sh\necho no git >&2\nexit 127\n")
		},
		"slow git": func(t *testing.T, w *captureWorld) {
			captureScript(t, filepath.Join(w.bin, "git"), "#!/bin/sh\nwhile [ -e slow ]; do /bin/sleep 0.02; done\nexit 1\n")
			writeFile(t, filepath.Join(w.root, "slow"), "")
			t.Cleanup(func() { _ = os.Remove(filepath.Join(w.root, "slow")) })
		},
		"no directory": func(t *testing.T, w *captureWorld) {
			writeFile(t, filepath.Join(w.root, ".git", session.StageDir), "in the way")
		},
		"released": func(t *testing.T, w *captureWorld) {
			captureScript(t, filepath.Join(w.bin, "git"), "#!/bin/sh\necho \"$PWD/released/git\"\n")
			t.Cleanup(func() {
				if _, err := os.Stat(filepath.Join(w.root, "released")); err == nil {
					t.Error("a released worktree's git directory came back")
				}
			})
		},
		"no session": func(_ *testing.T, w *captureWorld) { w.env = append(w.env, "ENGINE_RUN_DIR=") },
		"ci":         func(_ *testing.T, w *captureWorld) { w.env = append(w.env, "CI=true") },
		"opt-out":    func(t *testing.T, w *captureWorld) { writeFile(t, filepath.Join(w.root, "AGENTS.md"), "") },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newStageWorld(t)
			broken(t, &w)
			out, err := w.command(t, "sh", w.helper, "--full", "./dev", "test", "for", "src").CombinedOutput()
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != 17 || string(out) != "native-diagnostic\n" || w.read("args") != "test for src" {
				t.Fatalf("the gate changed: %v %s, args %q", err, out, w.read("args"))
			}
			captured := w.read("calls") != ""
			if want := name != "ci" && name != "opt-out"; captured != want {
				t.Errorf("captured %v, want %v", captured, want)
			}
			if got := w.stages(); len(got) != 0 {
				t.Errorf("observed %+v", got)
			}
		})
	}
}
