package dev

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/dinoderek/engine/devtools/internal/lanes"
)

// observed is a session's tool whose git answers as git says.
func observed(t *testing.T, git func() (string, error)) *stages {
	t.Helper()
	tool, _, _ := fakeTool(t, func(string, []string) (string, error) { return git() })
	tool.LookupEnv = func(name string) (string, bool) {
		if name == runDirVar {
			return "/runs/app-7-a9", true
		}
		return "", false
	}
	s := tool.observe(stageFull, []lanes.Lane{{Name: "unit"}})
	s.beat = 5 * time.Millisecond
	return s
}

// A gate that runs for long keeps its file fresh, and no longer than it runs.
func TestStagesKeepTheFileFresh(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	killed, recent := filepath.Join(dir, stageDir, "killed.json"), filepath.Join(dir, stageDir, "recent.json")
	if err := os.Mkdir(filepath.Dir(killed), 0o700); err != nil {
		t.Fatal(err)
	}
	for path, age := range map[string]time.Duration{killed: 2 * time.Hour, recent: time.Minute} {
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, time.Now().Add(-age), time.Now().Add(-age)); err != nil {
			t.Fatal(err)
		}
	}
	s := observed(t, func() (string, error) { return dir + "\n", nil })
	s.start()
	path := filepath.Join(dir, stageDir, s.id+".json")
	touched := func() time.Time {
		info, err := os.Stat(path)
		if err != nil {
			return time.Time{}
		}
		return info.ModTime()
	}
	deadline := time.Now().Add(20 * time.Second)
	wait := func(cond func() bool) {
		t.Helper()
		for !cond() {
			if time.Now().After(deadline) {
				t.Fatal("the file is not kept fresh")
			}
			time.Sleep(time.Millisecond)
		}
	}
	wait(func() bool { return !touched().IsZero() })
	first := touched()
	wait(func() bool { return touched().After(first) })
	if _, err := os.Stat(killed); err == nil {
		t.Error("a gate killed long ago is still there")
	}
	if _, err := os.Stat(recent); err != nil {
		t.Error(err)
	}
	s.lane("unit", true)
	s.end(0)
	if !touched().IsZero() {
		t.Error("the file outlived its gate")
	}
	if _, err := os.Stat(filepath.Join(dir, stageDir, stageLast)); err != nil {
		t.Error(err)
	}
}

// A disk that never answers costs the gate a moment, and no answer nothing.
func TestStagesNeverHoldTheGate(t *testing.T) {
	t.Parallel()
	stuck := make(chan struct{})
	t.Cleanup(func() { close(stuck) })
	for name, git := range map[string]func() (string, error){
		"stuck":  func() (string, error) { <-stuck; return "", errors.New("late") },
		"failed": func() (string, error) { return "", errors.New("no git") },
	} {
		s := observed(t, git)
		done := make(chan struct{})
		go func() {
			defer close(done)
			s.start()
			for range 100 {
				s.lane("unit", true)
				s.lane("unit", false)
			}
			s.end(1)
		}()
		select {
		case <-done:
		case <-time.After(20 * time.Second):
			t.Fatalf("%s: the gate waits for its observation", name)
		}
	}
	gone := filepath.Join(t.TempDir(), "released")
	s := observed(t, func() (string, error) { return gone, nil })
	s.start()
	s.end(0)
	if _, err := os.Stat(gone); err == nil {
		t.Error("a released worktree's git directory came back")
	}
	var none *stages
	none.start()
	none.lane("unit", true)
	none.end(0)
}
