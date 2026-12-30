package dev

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/dinoderek/engine/devtools/internal/lanes"
)

// How this tool shows the engine host that a gate runs: a file in the
// worktree's git directory, kept fresh while the gate runs. The build skill's
// capture.sh writes the same file, and engine reads it: docs/test-stages.md
// owns the format.
const (
	stageDir   = "engine-gates"
	runDirVar  = "ENGINE_RUN_DIR"
	stageVar   = "ENGINE_GATE_STAGE"
	stageLast  = "last.json"
	stageBeat  = 10 * time.Second
	stageWait  = 500 * time.Millisecond
	stageFull  = "full"
	stageFocus = "focused"
	// stageNested tells the lanes' own gates that they are part of this one.
	stageNested = "nested"
)

// stageID is an ID capture.sh gives the file it opened.
var stageID = regexp.MustCompile(`^[0-9a-f]{32}$`)

// stageFile is the observation file.
type stageFile struct {
	Format  int       `json:"format"`
	Run     string    `json:"run"`
	ID      string    `json:"id"`
	Source  string    `json:"source"`
	Stage   string    `json:"stage"`
	Started time.Time `json:"started"`
	State   string    `json:"state"`
	Ended   time.Time `json:"ended,omitzero"`
	Lanes   []string  `json:"lanes,omitempty"`
}

// stages publishes one gate's observation. Only its own goroutine touches the
// disk, so a slow or broken one never holds the gate up. A nil stages, of a
// run nobody observes, does nothing.
type stages struct {
	tool   Tool
	id     string
	inner  bool // the file is capture.sh's, which also ends it
	order  []string
	beat   time.Duration
	wake   chan struct{}
	done   chan struct{}
	signal chan os.Signal

	mu     sync.Mutex
	file   stageFile
	active map[string]bool
}

// observe starts the observation of a gate at stage that runs selected, or
// returns nil outside an engine session, on CI and inside another gate's lane.
func (t Tool) observe(stage string, selected []lanes.Lane) *stages {
	run, outer := t.env(runDirVar), t.env(stageVar)
	if run == "" || t.onCI() || outer != "" && !stageID.MatchString(outer) {
		return nil
	}
	s := &stages{tool: t, id: outer, inner: outer != "", beat: stageBeat,
		wake: make(chan struct{}, 1), done: make(chan struct{}), active: map[string]bool{}}
	if !s.inner {
		raw := make([]byte, 16)
		_, _ = rand.Read(raw)
		s.id = hex.EncodeToString(raw)
	}
	for _, l := range selected {
		s.order = append(s.order, l.Name)
	}
	s.file = stageFile{Format: 1, Run: filepath.Base(run), ID: s.id, Source: "dev", Stage: stage,
		Started: time.Now().UTC().Truncate(time.Second), State: "running"}
	return s
}

func (t Tool) env(name string) string {
	if t.LookupEnv == nil {
		return ""
	}
	v, _ := t.LookupEnv(name)
	return v
}

// start publishes until end, or until a signal that ends this process. The
// signal is then raised again, so the process still dies of it.
func (s *stages) start() {
	if s == nil {
		return
	}
	go s.publish()
	if s.inner {
		return // capture.sh sees its gate end, however it does
	}
	s.signal = make(chan os.Signal, 1)
	for _, sig := range []os.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP} {
		if !signal.Ignored(sig) { // asking for an ignored one would stop ignoring it
			signal.Notify(s.signal, sig)
		}
	}
	go func() {
		sig, ok := <-s.signal
		if !ok {
			return
		}
		s.finish("stopped")
		signal.Reset(sig)
		_ = syscall.Kill(os.Getpid(), sig.(syscall.Signal))
	}()
}

// lane notes that a lane starts or ends.
func (s *stages) lane(name string, running bool) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.active[name] = running
	s.mu.Unlock()
	s.changed()
}

func (s *stages) changed() {
	select {
	case s.wake <- struct{}{}:
	default: // one is already due, and takes this change with it
	}
}

// end publishes how the gate ended.
func (s *stages) end(code int) {
	if s == nil {
		return
	}
	if s.signal != nil {
		signal.Stop(s.signal)
		close(s.signal)
	}
	if code == 0 {
		s.finish("passed")
	} else {
		s.finish("failed")
	}
}

// finish waits for the last write, but never long.
func (s *stages) finish(state string) {
	s.mu.Lock()
	if s.file.State == "running" {
		s.file.State, s.file.Ended = state, time.Now().UTC().Truncate(time.Second)
	}
	s.mu.Unlock()
	s.changed()
	select {
	case <-s.done:
	case <-time.After(stageWait):
	}
}

// now is the file as it should read.
func (s *stages) now() stageFile {
	s.mu.Lock()
	defer s.mu.Unlock()
	f := s.file
	if f.State == "running" {
		f.Lanes = slices.DeleteFunc(slices.Clone(s.order), func(name string) bool { return !s.active[name] })
	}
	return f
}

// publish writes each change and, between changes, touches the file.
func (s *stages) publish() {
	defer close(s.done)
	git, err := s.tool.Run(s.tool.Root, "git", "rev-parse", "--absolute-git-dir")
	if err != nil {
		return
	}
	dir := filepath.Join(strings.TrimSpace(git), stageDir)
	// Not MkdirAll: a worktree released meanwhile stays gone.
	if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return
	}
	path := filepath.Join(dir, s.id+".json")
	if s.inner {
		s.join(path)
	}
	ticker := time.NewTicker(s.beat)
	defer ticker.Stop()
	for {
		f := s.now()
		switch {
		case f.State == "running":
			writeStage(path, f)
		case s.inner:
			f.State, f.Ended = "running", time.Time{}
			writeStage(path, f)
			return
		default:
			if writeStage(filepath.Join(dir, stageLast), f) {
				_ = os.Remove(path)
			}
			return
		}
		for fresh := true; fresh; {
			select {
			case <-s.wake:
				fresh = false
			case at := <-ticker.C:
				_ = os.Chtimes(path, at, at)
			}
		}
	}
}

// join takes over when capture.sh began. The rest this runner knows better.
func (s *stages) join(path string) {
	var outer stageFile
	data, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(data, &outer) != nil || outer.ID != s.id {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.file.Started = outer.Started
}

// writeStage replaces path in one step, so a reader never sees half a file.
func writeStage(path string, f stageFile) bool {
	data, err := json.Marshal(f)
	if err != nil {
		return false
	}
	tmp := path + ".dev"
	if os.WriteFile(tmp, append(data, '\n'), 0o600) != nil || os.Rename(tmp, path) != nil {
		_ = os.Remove(tmp)
		return false
	}
	return true
}
