// This file reads what a worktree's gate runners say of the gates they run:
// docs/test-stages.md owns the files.

package session

import (
	"cmp"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"
)

const (
	// StageDir holds a worktree's test observations, in its git directory.
	StageDir = "engine-gates"
	// StageFresh is how old a running gate's file may be, several of its
	// runner's beats, before the gate counts as lost.
	StageFresh = 45 * time.Second
	// StageKept is how long an ended or lost gate is still reported.
	StageKept = 10 * time.Minute

	stageFormat = 1
	stageSize   = 4 << 10 // the most a file may hold
	stageFiles  = 200     // the most looked at in a directory
	stageLanes  = 20
	stageRows   = 3 // the most gates reported of a run
)

// The states of a TestStage. A runner writes all but lost, which is a running
// gate whose file nobody keeps fresh.
const (
	StageRunning = "running"
	StagePassed  = "passed"
	StageFailed  = "failed"
	StageStopped = "stopped"
	StageLost    = "lost"
)

// TestStage is a gate that a runner in a session's worktree reported.
type TestStage struct {
	ID string `json:"id"`
	// Source is the runner, dev or capture, and Stage how much of the gate it
	// runs: full, focused, or gate when it cannot tell. Lanes are those running
	// now, if the runner knows them.
	Source  string    `json:"source"`
	Stage   string    `json:"stage"`
	Lanes   []string  `json:"lanes,omitempty"`
	State   string    `json:"state"`
	Started time.Time `json:"started"`
	Ended   time.Time `json:"ended,omitzero"`
	// LastSeen is when the runner last showed that it was alive, or its end.
	LastSeen time.Time `json:"last_seen"`
}

var laneName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,39}$`)

// TestStages are the gates run runID reported from worktree, those running
// first and the newest of each first. Any process in the worktree can write
// there, so a file that is not exactly an observation is passed over.
func TestStages(worktree, runID string, now time.Time) []TestStage {
	dir, ok := gitDir(worktree)
	if !ok || runID == "" {
		return nil
	}
	// Never wait for a writer, should a pipe have taken a file's place.
	d, err := os.OpenFile(filepath.Join(dir, StageDir), os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil
	}
	defer func() { _ = d.Close() }()
	entries, _ := d.ReadDir(stageFiles)
	byID := map[string]TestStage{}
	for _, e := range entries {
		if !e.Type().IsRegular() || filepath.Ext(e.Name()) != ".json" {
			continue
		}
		s, ok := readStage(filepath.Join(dir, StageDir, e.Name()), runID, now)
		// A gate that just ended may still have the file it ran with.
		if had, twice := byID[s.ID]; ok && (!twice || had.Ended.IsZero()) {
			byID[s.ID] = s
		}
	}
	out := make([]TestStage, 0, len(byID))
	for _, s := range byID {
		out = append(out, s)
	}
	rank := func(s TestStage) int {
		if s.State == StageRunning {
			return 0
		}
		return 1
	}
	slices.SortFunc(out, func(a, b TestStage) int {
		return cmp.Or(rank(a)-rank(b), b.Started.Compare(a.Started), strings.Compare(a.ID, b.ID))
	})
	return slices.Clip(out[:min(len(out), stageRows)])
}

// readSmall reads a small regular file, and when it was last written.
func readSmall(path string) ([]byte, time.Time, bool) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, time.Time{}, false
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > stageSize {
		return nil, time.Time{}, false
	}
	data, err := io.ReadAll(io.LimitReader(f, stageSize))
	return data, info.ModTime().UTC(), err == nil
}

func readStage(path, runID string, now time.Time) (TestStage, bool) {
	data, seen, ok := readSmall(path)
	var s struct {
		TestStage
		Format int    `json:"format"`
		Run    string `json:"run"`
	}
	if !ok || json.Unmarshal(data, &s) != nil || s.Format != stageFormat || s.Run != runID {
		return TestStage{}, false
	}
	s.LastSeen = seen
	if !s.Ended.IsZero() {
		s.LastSeen = s.Ended
	}
	return s.judged(now)
}

// judged is s as it stands now, or false when it says nothing of use.
func (s TestStage) judged(now time.Time) (TestStage, bool) {
	age := now.Sub(s.LastSeen)
	valid := laneName.MatchString(s.ID) && slices.Contains([]string{"dev", "capture"}, s.Source) &&
		slices.Contains([]string{"full", "focused", "gate"}, s.Stage) && len(s.Lanes) <= stageLanes &&
		!slices.ContainsFunc(s.Lanes, func(l string) bool { return !laneName.MatchString(l) }) &&
		!s.Started.IsZero() && s.Started.Before(s.LastSeen.Add(time.Second)) && age > -StageFresh && age <= StageKept
	switch s.State {
	case StageRunning:
		if age > StageFresh {
			s.State = StageLost
		}
		return s, valid && s.Ended.IsZero()
	case StagePassed, StageFailed, StageStopped:
		s.Lanes = nil
		return s, valid && !s.Ended.IsZero()
	}
	return s, false
}

// gitDir is the git directory of a checkout: .git, or for a worktree the
// directory its .git file names.
func gitDir(checkout string) (string, bool) {
	if checkout == "" {
		return "", false
	}
	path := filepath.Join(checkout, ".git")
	if info, err := os.Lstat(path); err == nil && info.IsDir() {
		return path, true
	}
	data, _, read := readSmall(path)
	dir, ok := strings.CutPrefix(strings.TrimSpace(string(data)), "gitdir: ")
	if !read || !ok {
		return "", false
	}
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(checkout, dir)
	}
	return dir, true
}
