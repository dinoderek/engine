package gatewrite

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/dinoderek/engine/internal/gate"
)

var captureID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}$`)

// Capture pins the summary published last by the gate. Writers invalidate
// that publication before reusing any report path.
type Capture struct {
	root    string
	id      string
	summary gate.Summary
	text    []byte
	files   map[string]os.FileInfo
	matches map[string][]string
	obs     *observing // nil unless Observe found a marker
}

const summaryPath = gate.ResultsDir + "/" + gate.SummaryFile

// OpenCapture accepts only a complete, recent publication for id.
func OpenCapture(root, id string, now time.Time) (*Capture, error) {
	if !captureID.MatchString(id) {
		return nil, errors.New("invalid capture ID")
	}
	c := &Capture{root: root, id: id, files: map[string]os.FileInfo{}, matches: map[string][]string{}}
	dir, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	defer func() { _ = dir.Close() }()
	for _, path := range []string{summaryPath, ConfigFile, "go.mod"} {
		info, err := dir.Lstat(path)
		if path != summaryPath && errors.Is(err, os.ErrNotExist) {
			c.files[path] = nil
			continue
		}
		if err != nil || !info.Mode().IsRegular() {
			return nil, fmt.Errorf("missing or unsafe capture input %s", path)
		}
		c.files[path] = info
	}
	c.text, err = dir.ReadFile(summaryPath)
	if err != nil {
		return nil, err
	}
	if err := c.parse(id, now); err != nil {
		return nil, err
	}
	return c, nil
}

func (c *Capture) parse(id string, now time.Time) error {
	text := string(c.text)
	s, err := gate.ParseSummary(text)
	if err != nil {
		return err
	}
	var ids, starts, lanes int
	for line := range strings.Lines(text) {
		switch {
		case strings.HasPrefix(line, "Capture ID:"):
			ids++
			if strings.TrimRight(line, "\r\n") != "Capture ID: "+id {
				return errors.New("capture ID mismatch")
			}
		case strings.HasPrefix(line, "Run started:"):
			starts++
		case strings.HasPrefix(line, "- PASS"), strings.HasPrefix(line, "- FAIL"):
			lanes++
		}
	}
	if ids != 1 || starts != 1 || lanes != len(s.Lanes) || s.Elapsed == nil || s.Result == "" {
		return errors.New("incomplete or ambiguous capture summary")
	}
	c.summary = s
	mod := c.files[summaryPath].ModTime()
	if mod.Before(s.Started) || mod.After(now.Add(time.Second)) || !c.Recent(now, 2*time.Minute) {
		return errors.New("stale or future capture")
	}
	return nil
}

func (c *Capture) Started() time.Time { return c.summary.Started }

// Recent allows a second of rounding in the published interval.
func (c *Capture) Recent(now time.Time, limit time.Duration) bool {
	end := c.Started().Add(time.Duration(*c.summary.Elapsed * float64(time.Second)))
	age := now.Sub(end)
	return age >= -time.Second && age <= limit
}

func (c *Capture) watch(dir *os.Root, path string) error {
	info, err := dir.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.ModTime().Before(c.Started()) ||
		info.ModTime().After(c.files[summaryPath].ModTime()) {
		return fmt.Errorf("missing, unsafe or stale report %s", path)
	}
	c.files[path] = info
	return nil
}

func sameInput(a, b os.FileInfo) bool {
	return os.SameFile(a, b) && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}

// Build parses each report once. A partial capture must not attach rows
// from another invocation or trigger a resend.
func (c *Capture) Build(facts gate.Run) (Built, error) {
	b, err := build(c.root, facts, c.summary, c)
	if err == nil && len(b.Record.Run.Unread) > 0 {
		return Built{}, fmt.Errorf("incomplete capture: %v", b.Record.Run.Unread)
	}
	return b, err
}

// Verify checks both file identities and wildcard membership after encoding.
func (c *Capture) Verify() error {
	dir, err := os.OpenRoot(c.root)
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	for pattern, paths := range c.matches {
		if got, err := matches(dir, pattern); err != nil || !slices.Equal(paths, got) {
			return fmt.Errorf("capture report set changed: %s", pattern)
		}
	}
	for path, before := range c.files {
		info, err := dir.Stat(path)
		if before == nil && errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil || before == nil || !sameInput(info, before) {
			return fmt.Errorf("capture input changed: %s", path)
		}
	}
	data, err := dir.ReadFile(summaryPath)
	if err != nil || !bytes.Equal(data, c.text) {
		return errors.New("capture summary changed")
	}
	return nil
}
