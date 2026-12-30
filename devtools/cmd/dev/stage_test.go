package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

// observation is what dev writes of its gate for the engine host.
type observation struct {
	Format                        int
	Run, ID, Source, Stage, State string
	Started, Ended                time.Time
	Lanes                         []string
}

// stageRig is a disposable worktree whose lanes one and two, and the extra
// failing lane bad, each run until released.
type stageRig struct {
	t         *testing.T
	root, dir string // the worktree, and where its observations go
	bin       string // first on PATH
	calls     string // one entry for each call of engine
	env       []string
}

func newStageRig(t *testing.T) *stageRig {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	main := t.TempDir()
	write(t, filepath.Join(main, "go.mod"), "module m\n\ngo 1.22\n")
	write(t, filepath.Join(main, "scripts", "lanes.tsv"),
		"one\trequired\t*\tsh lane.sh one\ntwo\trequired\t*\tsh lane.sh two\nbad\textra\t*\tsh lane.sh bad\n")
	write(t, filepath.Join(main, "lane.sh"),
		"echo \"$ENGINE_GATE_STAGE\" >$1.on\nuntil [ -e $1.off ] || [ ! -e $1.on ]; do sleep 0.02; done\n[ $1 != bad ]\n")
	run(t, main, "git", "init", "--quiet")
	run(t, main, "git", "add", "-A")
	run(t, main, "git", "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "--quiet", "-m", "base")
	root := filepath.Join(t.TempDir(), "wt")
	run(t, main, "git", "worktree", "add", "--quiet", "--detach", root)
	bin, calls := fakeEngine(t)
	r := &stageRig{t: t, root: root, dir: filepath.Join(main, ".git", "worktrees", "wt", "engine-gates"), bin: bin, calls: calls,
		env: append(devEnv(t.TempDir(), bin), "ENGINE_RUN_DIR=/runs/app-7-a9")}
	t.Cleanup(func() { r.release("one", "two", "bad") }) // a killed dev leaves its lanes
	return r
}

func (r *stageRig) start(name string, args ...string) *exec.Cmd {
	r.t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir, cmd.Env = r.root, r.env
	if err := cmd.Start(); err != nil {
		r.t.Fatal(err)
	}
	return cmd
}

func (r *stageRig) release(lanes ...string) {
	for _, l := range lanes {
		_ = os.WriteFile(filepath.Join(r.root, l+".off"), nil, 0o600)
	}
}

func (r *stageRig) read(file string) (observation, bool) {
	var o observation
	data, err := os.ReadFile(filepath.Join(r.dir, file))
	return o, err == nil && json.Unmarshal(data, &o) == nil
}

// live is the one gate not yet ended, if there is one.
func (r *stageRig) live() (observation, bool) {
	entries, _ := os.ReadDir(r.dir)
	for _, e := range entries {
		if filepath.Ext(e.Name()) == ".json" && e.Name() != "last.json" {
			return r.read(e.Name())
		}
	}
	return observation{}, false
}

func (r *stageRig) until(what string, cond func() bool) {
	r.t.Helper()
	for deadline := time.Now().Add(30 * time.Second); !cond(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			o, _ := r.live()
			r.t.Fatalf("no %s; the gate reads %+v", what, o)
		}
	}
}

func (r *stageRig) running(lanes ...string) observation {
	r.t.Helper()
	var o observation
	r.until("gate in "+strings.Join(lanes, ", "), func() bool {
		var ok bool
		o, ok = r.live()
		return ok && o.State == "running" && slices.Equal(o.Lanes, lanes)
	})
	return o
}

// The host sees which lanes of a gate still run, and then how it ended.
func TestAGateShowsItsLanes(t *testing.T) {
	t.Parallel()
	r := newStageRig(t)
	cmd := r.start(os.Args[0], "test")
	first := r.running("one", "two")
	if first.Format != 1 || first.Run != "app-7-a9" || first.Source != "dev" || first.Stage != "full" || first.Started.IsZero() {
		t.Fatalf("running: %+v", first)
	}
	r.release("one")
	r.running("two")
	r.release("two")
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	last, _ := r.read("last.json")
	if last.ID != first.ID || last.State != "passed" || last.Ended.IsZero() || last.Lanes != nil {
		t.Errorf("ended: %+v", last)
	}
	if o, ok := r.live(); ok {
		t.Errorf("still live: %+v", o)
	}
	// A gate that a lane starts is this one, not another.
	if on, err := os.ReadFile(filepath.Join(r.root, "one.on")); err != nil || string(on) != "nested\n" {
		t.Errorf("a lane's stage is %q, %v", on, err)
	}

	cmd = r.start(os.Args[0], "test", "bad")
	if o := r.running("bad"); o.ID == first.ID || o.Stage != "focused" {
		t.Errorf("a named lane: %+v", o)
	}
	r.release("bad")
	if err := cmd.Wait(); err == nil || cmd.ProcessState.ExitCode() != 1 {
		t.Errorf("a failing lane: %v", err)
	}
	if last, _ = r.read("last.json"); last.State != "failed" {
		t.Errorf("ended: %+v", last)
	}
}

// A signal ends an observed gate as it ends any other: at once, with no
// summary and no record, however slow the observation is. What is left of it
// then goes stale.
func TestAnInterruptedGateEndsAsIfUnobserved(t *testing.T) {
	t.Parallel()
	for name, sig := range map[string]syscall.Signal{"INT": syscall.SIGINT, "TERM": syscall.SIGTERM, "HUP": syscall.SIGHUP} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newStageRig(t)
			r.interrupted(sig, func() { r.running("one", "two") })
			if _, ok := r.live(); !ok {
				t.Error("nothing is left to go stale")
			}
		})
	}
	t.Run("before a slow git answers", func(t *testing.T) {
		t.Parallel()
		r := newStageRig(t)
		r.slowGit()
		r.interrupted(syscall.SIGINT, func() {
			r.until("lanes", func() bool { return exists(r.root, "one.on") && exists(r.root, "two.on") })
		})
	})
}

// interrupted sends sig to the whole process group of a gate once it is
// ready, and checks that it dies of it and leaves no word of how it ended.
func (r *stageRig) interrupted(sig syscall.Signal, ready func()) {
	r.t.Helper()
	var out strings.Builder
	cmd := exec.Command(os.Args[0], "test")
	cmd.Dir, cmd.Env, cmd.Stdout = r.root, r.env, &out
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		r.t.Fatal(err)
	}
	ready()
	if err := syscall.Kill(-cmd.Process.Pid, sig); err != nil {
		r.t.Fatal(err)
	}
	_ = cmd.Wait()
	if s, ok := cmd.ProcessState.Sys().(syscall.WaitStatus); !ok || !s.Signaled() || s.Signal() != sig {
		r.t.Errorf("dev ended as %v, want killed by %v", cmd.ProcessState, sig)
	}
	if calls, _ := os.ReadDir(r.calls); out.Len() != 0 || len(calls) != 0 {
		r.t.Errorf("an interrupted gate printed %q and recorded %d times", out.String(), len(calls))
	}
	if exists(r.dir, "last.json") {
		r.t.Error("an interrupted gate says how it ended")
	}
}

// slowGit puts a git first on PATH that takes its time.
func (r *stageRig) slowGit() {
	r.t.Helper()
	git, err := exec.LookPath("git")
	if err != nil {
		r.t.Fatal(err)
	}
	syscall.ForkLock.RLock() // or running it can fail with "text file busy"
	err = os.WriteFile(filepath.Join(r.bin, "git"), []byte("#!/bin/sh\nsleep 0.4\nexec '"+git+"' \"$@\"\n"), 0o755)
	syscall.ForkLock.RUnlock()
	if err != nil {
		r.t.Fatal(err)
	}
}

func exists(dir, name string) bool {
	_, err := os.Stat(filepath.Join(dir, name))
	return err == nil
}

// Inside capture.sh a gate says what it runs in the capture's observation,
// from when the capture began, and leaves it running for the capture to end.
func TestACapturedGateJoinsItsCapture(t *testing.T) {
	t.Parallel()
	r := newStageRig(t)
	id := strings.Repeat("ab", 16)
	write(t, filepath.Join(r.dir, id+".json"),
		`{"format":1,"run":"app-7-a9","id":"`+id+`","source":"capture","stage":"focused","started":"2026-12-01T10:00:00Z","state":"running"}`)
	r.env = append(r.env, "ENGINE_GATE_STAGE="+id)
	cmd := r.start(os.Args[0], "test")
	want := observation{Format: 1, Run: "app-7-a9", ID: id, Source: "dev", Stage: "full", State: "running",
		Started: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)}
	same := func(o observation) bool {
		return o.ID == want.ID && o.Source == want.Source && o.Stage == want.Stage && o.Started.Equal(want.Started) && o.State == want.State && o.Ended.IsZero()
	}
	if o := r.running("one", "two"); !same(o) {
		t.Errorf("inside a capture: %+v, want %+v", o, want)
	}
	r.release("one", "two")
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	if o, ok := r.live(); !ok || !same(o) || o.Lanes != nil {
		t.Errorf("after the gate: %+v, want %+v", o, want)
	}
	if o, ok := r.read("last.json"); ok {
		t.Errorf("the gate ended its capture: %+v", o)
	}
}

// A gate that cannot be observed, or need not be, runs and ends as ever.
func TestAGateOutlivesItsObservation(t *testing.T) {
	t.Parallel()
	for name, vars := range map[string][]string{
		"broken": nil, "nested": {"ENGINE_GATE_STAGE=nested"}, "ci": {"CI=1"}, "no session": {"ENGINE_RUN_DIR="},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newStageRig(t)
			if name == "broken" {
				write(t, r.dir, "in the way")
			}
			r.env = append(r.env, vars...)
			r.release("one", "two", "bad")
			for lane, code := range map[string]int{"one": 0, "bad": 1} {
				cmd := exec.Command(os.Args[0], "test", lane)
				cmd.Dir, cmd.Env = r.root, r.env
				out, _ := cmd.CombinedOutput()
				if cmd.ProcessState.ExitCode() != code || !strings.Contains(string(out), "Overall: ") || strings.Contains(string(out), "engine-gates") {
					t.Errorf("%s: %v\n%s", lane, cmd.ProcessState, out)
				}
			}
			if entries, err := os.ReadDir(r.dir); err == nil {
				t.Errorf("observed: %v", entries)
			}
		})
	}
}
