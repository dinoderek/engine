package gatecmd

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/dinoderek/engine/internal/gate"
	"github.com/dinoderek/engine/internal/gatewrite"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/session"
)

// Freeze the entire submission before even the first backlog request.
func (r *recorder) capture(id string) error {
	root, err := filepath.EvalSymlinks(r.root)
	if err != nil {
		return err
	}
	r.root = root
	c, err := gatewrite.OpenCapture(r.root, id, r.now())
	if err != nil {
		return err
	}
	top, err := r.git("rev-parse", "--show-toplevel")
	if err != nil || !samePath(top, r.root) {
		return errors.New("capture outside current worktree")
	}
	facts, err := r.facts(c.Started())
	if err != nil {
		return err
	}
	if !c.Recent(r.now(), 5*time.Second) {
		facts.Load1, facts.CPUs, facts.Top = 0, 0, nil
	}
	if r.attemptBound() {
		c.Observe()
	}
	built, err := c.Build(facts)
	if err != nil {
		return err
	}
	data, err := gate.Encode(r.finish(built))
	if err != nil {
		return err
	}
	r.open()
	if !r.ownsCapture(c.Started()) {
		return errors.New("capture outside this session")
	}
	// A repeated invocation retries the frozen offline copy once, keeping
	// its original end sample even when this probe was late.
	if r.unsent != nil {
		if saved, err := r.unsent.Read(facts.Run); err == nil {
			r.repeat, data = facts.Run, saved
		}
	}
	if err := c.Verify(); err != nil {
		return err
	}
	r.observe(c)
	r.send(facts.Run, data, r.resend())
	return nil
}

// attemptBound reports whether an engine session runs this capture, as
// serverOf finds one. Nobody else's capture is observed.
func (r *recorder) attemptBound() bool {
	if r.env.Getenv("ENGINE_ATTEMPT_ID") != "" {
		return true
	}
	if r.env.Getenv("ENGINE_SERVER_URL") != "" {
		return false
	}
	_, _, ok := session.FindRun(r.env.Home, r.root)
	return ok
}

// observe keeps the verified capture's observations, or warns why a marked
// capture has none. The record goes on either way.
func (r *recorder) observe(c *gatewrite.Capture) {
	if !r.server.session {
		return
	}
	got, err := c.Observations()
	if err != nil {
		r.warn("no test observations: %v", err)
	}
	r.observed = got
}

func (r *recorder) ownsCapture(start time.Time) bool {
	s := r.server
	if !s.session {
		return true
	}
	if !s.ownRun(r.root) || start.Before(s.run.Spawned) {
		return false
	}
	if _, ok := session.NextSpawn(r.env.Home, s.run); ok {
		return false
	}
	attempt := r.env.Getenv("ENGINE_ATTEMPT_ID")
	if attempt == "" {
		return true // runClient read both files from the matching run
	}
	var saved struct{ URL, Attempt string }
	data, err := os.ReadFile(filepath.Join(s.dir, hostops.ServerSessionFile))
	if err != nil || json.Unmarshal(data, &saved) != nil || saved.Attempt != attempt {
		return false
	}
	url := r.env.Getenv("ENGINE_SERVER_URL")
	return url == "" || (url == saved.URL && samePath(r.env.Getenv("ENGINE_SERVER_TOKEN_FILE"), filepath.Join(s.dir, hostops.ServerTokenFile)))
}

func (r *recorder) clearRepeat() {
	if r.repeat != "" {
		if err := r.unsent.Delete(r.repeat); err != nil {
			r.warn("delete unsent run %s: %v", r.repeat, err)
		}
	}
}
