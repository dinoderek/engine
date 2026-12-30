package session

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"
)

var stageNow = time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

// stageAt writes an observation file of a linked worktree, last touched age
// before stageNow.
func stageAt(t *testing.T, git, name, text string, age time.Duration) {
	t.Helper()
	path := filepath.Join(git, StageDir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, stageNow.Add(-age), stageNow.Add(-age)); err != nil {
		t.Fatal(err)
	}
}

func linkedWorktree(t *testing.T, gitdir string) (worktree, git string) {
	t.Helper()
	dir := t.TempDir()
	worktree, git = filepath.Join(dir, "wt"), filepath.Join(dir, "admin")
	if err := os.Mkdir(worktree, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(worktree, ".git"), []byte(strings.ReplaceAll(gitdir, "DIR", dir)), 0o600); err != nil {
		t.Fatal(err)
	}
	return worktree, git
}

func stageText(id, run, state, more string) string {
	return fmt.Sprintf(`{"format":1,"run":%q,"id":%q,"source":"dev","stage":"full","started":"2026-12-01T11:40:00Z","state":%q%s}`, run, id, state, more)
}

func TestTestStages(t *testing.T) {
	t.Parallel()
	started := stageNow.Add(-20 * time.Minute)
	running := TestStage{ID: "a", Source: "dev", Stage: "full", State: StageRunning, Started: started, LastSeen: stageNow.Add(-20 * time.Second)}
	with := func(change func(*TestStage)) []TestStage {
		s := running
		change(&s)
		return []TestStage{s}
	}
	const ended = `,"ended":"2026-12-01T11:55:00Z"`
	end := time.Date(2026, 12, 1, 11, 55, 0, 0, time.UTC)
	for name, tc := range map[string]struct {
		text string
		age  time.Duration
		want []TestStage
	}{
		"running":              {stageText("a", "r1", "running", ""), 20 * time.Second, []TestStage{running}},
		"lanes":                {stageText("a", "r1", "running", `,"lanes":["lint","unit"]`), 20 * time.Second, with(func(s *TestStage) { s.Lanes = []string{"lint", "unit"} })},
		"nobody keeps it":      {stageText("a", "r1", "running", ""), time.Minute, with(func(s *TestStage) { s.State, s.LastSeen = StageLost, stageNow.Add(-time.Minute) })},
		"expired":              {stageText("a", "r1", "running", ""), 11 * time.Minute, nil},
		"passed":               {stageText("a", "r1", "passed", ended), time.Hour, with(func(s *TestStage) { s.State, s.Ended, s.LastSeen = StagePassed, end, end })},
		"ended long ago":       {stageText("a", "r1", "failed", `,"ended":"2026-12-01T11:45:00Z"`), 0, nil},
		"ended with no end":    {stageText("a", "r1", "passed", ""), 0, nil},
		"running with an end":  {stageText("a", "r1", "running", ended), 0, nil},
		"another run":          {stageText("a", "r2", "running", ""), 0, nil},
		"another format":       {strings.Replace(stageText("a", "r1", "running", ""), `"format":1`, `"format":2`, 1), 0, nil},
		"another source":       {strings.Replace(stageText("a", "r1", "running", ""), `"dev"`, `"shell"`, 1), 0, nil},
		"another stage":        {strings.Replace(stageText("a", "r1", "running", ""), `"full"`, `"npm test --token x"`, 1), 0, nil},
		"unknown state":        {stageText("a", "r1", "green", ended), 0, nil},
		"a command for a lane": {stageText("a", "r1", "running", `,"lanes":["go test ./..."]`), 0, nil},
		"starts later":         {strings.Replace(stageText("a", "r1", "running", ""), "11:40", "12:40", 1), 0, nil},
		"from the future":      {stageText("a", "r1", "running", ""), -time.Hour, nil},
		"half written":         {stageText("a", "r1", "running", "")[:40], 0, nil},
		"too large":            {stageText("a", "r1", "running", strings.Repeat(" ", stageSize)), 0, nil},
	} {
		worktree, git := linkedWorktree(t, "gitdir: DIR/admin\n")
		stageAt(t, git, "a.json", tc.text, tc.age)
		if got := TestStages(worktree, "r1", stageNow); len(got) != len(tc.want) || len(got) > 0 && !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: %+v, want %+v", name, got, tc.want)
		}
	}
}

// The gates of a run come running first and newest first, one row a gate, and
// no more than fit. What is no plain file is never opened.
func TestTestStagesOrderAndBounds(t *testing.T) {
	t.Parallel()
	worktree, git := linkedWorktree(t, "gitdir: ../admin")
	at := func(id, state, clock, more string) string {
		return strings.Replace(stageText(id, "r1", state, more), "11:40", clock, 1)
	}
	const ended = `,"ended":"2026-12-01T11:59:00Z"`
	stageAt(t, git, "old.json", at("old", "running", "11:30", ""), 0)
	stageAt(t, git, "new.json", at("new", "running", "11:50", ""), 0)
	stageAt(t, git, "gone.json", at("gone", "running", "11:55", ""), time.Minute)
	stageAt(t, git, "done.json", at("done", "running", "11:58", ""), 0) // about to go
	stageAt(t, git, "last.json", at("done", "passed", "11:58", ended), 0)
	stageAt(t, git, "done.json.dev", at("tmp", "running", "11:59", ""), 0)
	if err := syscall.Mkfifo(filepath.Join(git, StageDir, "pipe.json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("new.json", filepath.Join(git, StageDir, "link.json")); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, s := range TestStages(worktree, "r1", stageNow) {
		got = append(got, s.ID+" "+s.State)
	}
	if want := []string{"new running", "old running", "done passed"}; !reflect.DeepEqual(got, want) {
		t.Errorf("stages %v, want %v", got, want)
	}
}

// A pipe in the place of any part of the path is passed over, not waited on.
func TestTestStagesNeverWaitOnAPipe(t *testing.T) {
	t.Parallel()
	pipe := func(path string) {
		if err := syscall.Mkfifo(path, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	dir, link, git := t.TempDir(), t.TempDir(), t.TempDir()
	for _, d := range []string{dir, link} {
		if err := os.Mkdir(filepath.Join(d, ".git"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	pipe(filepath.Join(dir, ".git", StageDir))
	pipe(filepath.Join(link, "pipe"))
	if err := os.Symlink(filepath.Join(link, "pipe"), filepath.Join(link, ".git", StageDir)); err != nil {
		t.Fatal(err)
	}
	pipe(filepath.Join(git, ".git"))
	for _, worktree := range []string{dir, link, git} {
		done := make(chan []TestStage, 1)
		go func() { done <- TestStages(worktree, "r1", stageNow) }()
		select {
		case got := <-done:
			if got != nil {
				t.Errorf("%+v", got)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("the read waits on a pipe")
		}
	}
}

func TestTestStagesOfNoWorktree(t *testing.T) {
	t.Parallel()
	bad, _ := linkedWorktree(t, "not a gitdir")
	clone := t.TempDir()
	stageAt(t, filepath.Join(clone, ".git"), "a.json", stageText("a", "r1", "running", ""), 0)
	if got := TestStages(clone, "r1", stageNow); len(got) != 1 {
		t.Errorf("a clone's own directory: %+v", got)
	}
	for _, worktree := range []string{"", t.TempDir(), bad} {
		if got := TestStages(worktree, "r1", stageNow); got != nil {
			t.Errorf("%q: %+v", worktree, got)
		}
	}
	if got := TestStages(clone, "", stageNow); got != nil {
		t.Errorf("no run: %+v", got)
	}
}
