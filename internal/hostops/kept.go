package hostops

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/dinoderek/engine/internal/session"
)

// A kept session is one engine keeps open beside the tasks: a window on a
// conversation engine names, which a later window resumes. It is no run: it
// holds no slot, has no branch, and its record is not among the runs'. The
// operator talks to it, so it is attended.

// keptDir holds the kept sessions, under the home directory: for each, its
// record, <name>.json, and a run directory for each attempt.
const keptDir = ".local/share/engine/kept-sessions"

// keptSuffix ends the name of a kept session's window and worktree. A task's
// or a planner's ends in its number, so neither is ever the other's.
const keptSuffix = ".session"

// keptRequests bounds how many earlier openings, and how many typing
// requests, a record remembers.
const keptRequests = 100

// previousLog is the pane log of the window before. Older ones go: a session
// may be kept for months.
const previousLog = "pane.previous.log"

var (
	keptName    = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
	keptAttempt = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,63}$`)
)

// kept is a kept session's record.
type kept struct {
	Name    string `json:"name"`
	Repo    string `json:"repo"`
	Remote  string `json:"remote"`
	Harness string `json:"harness"`
	Attempt string `json:"attempt"`
	Title   string `json:"title,omitempty"`
	// Dir is where the conversation runs: Worktree, unless Copied, when it
	// is the original conversation's, which is the operator's.
	Dir      string `json:"dir"`
	Worktree string `json:"worktree"`
	Copied   bool   `json:"copied,omitempty"`
	// Request and Digest are the last opening's key and content. Window is
	// the window it opened and Pane the harness's in it, both empty until it
	// has, on the tmux server that started at TmuxStart.
	Request   string    `json:"request"`
	Digest    string    `json:"digest"`
	Window    string    `json:"window,omitempty"`
	Pane      string    `json:"pane,omitempty"`
	TmuxStart int64     `json:"tmux_start,omitempty"`
	Opened    time.Time `json:"opened"`
	// Closed is true once session-close closed it.
	Closed bool `json:"closed,omitempty"`
	// Past are the keys of the openings before Request's, the last ones.
	Past []string `json:"past,omitempty"`
	// Typed are the typing requests carried out, the last ones.
	Typed []typedLine `json:"typed,omitempty"`
}

// typedLine is a typing request. It is Unconfirmed from before its first key
// until Enter: a call that ended between may have left the line in the input.
type typedLine struct {
	Request     string `json:"request"`
	Unconfirmed bool   `json:"unconfirmed,omitempty"`
}

func (k kept) window() string { return k.Name + keptSuffix }

func (k kept) runDir(home string) string {
	return filepath.Join(home, filepath.FromSlash(keptDir), k.Name, k.Attempt)
}

func (k kept) repos(d Deps) session.Repos {
	return session.Repos{Run: d.Run, Probe: d.Probe, Home: d.Home, Control: true, RemoteURL: k.Remote, Context: d.Context}
}

func keptFile(home, name string) string {
	return filepath.Join(home, filepath.FromSlash(keptDir), name+".json")
}

// readKept reads the record of the session called name, and false when this
// host has none.
func readKept(home, name string) (kept, bool, error) {
	var k kept
	if !keptName.MatchString(name) {
		return k, false, refuse("session name %q: use up to 64 lowercase letters, digits and -, not starting with -", name)
	}
	data, err := os.ReadFile(keptFile(home, name))
	if errors.Is(err, os.ErrNotExist) {
		return k, false, nil
	}
	if err == nil {
		err = json.Unmarshal(data, &k)
	}
	if err == nil && (k.Name != name || !keptAttempt.MatchString(k.Attempt)) {
		err = errors.New("it is not that session's")
	}
	if err != nil {
		return kept{}, false, fmt.Errorf("read the record of session %s: %w", name, err)
	}
	return k, true, nil
}

func (k kept) write(home string) error {
	data, err := json.MarshalIndent(k, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(keptFile(home, k.Name)), 0o700); err != nil {
		return err
	}
	if err := session.WriteFile(keptFile(home, k.Name), data, 0o600); err != nil {
		return fmt.Errorf("write the record of session %s: %w", k.Name, err)
	}
	return nil
}

// lockKept has the operations that change the session called name take turns.
func lockKept(d Deps, name string) (func(), error) {
	if !keptName.MatchString(name) {
		return nil, refuse("session name %q: use up to 64 lowercase letters, digits and -, not starting with -", name)
	}
	return session.LockContext(d.Context, keptFile(d.Home, name)+".lock")
}

// changeKept runs change on the record of the session called name, under its
// lock. It refuses a name this host has no record of.
func changeKept(d Deps, name string, change func(kept) error) error {
	unlock, err := lockKept(d, name)
	if err != nil {
		return err
	}
	defer unlock()
	k, ok, err := readKept(d.Home, name)
	if err != nil {
		return err
	}
	if !ok {
		return refuse("no session %s was opened on this host", name)
	}
	return change(k)
}

// keptNames are the sessions this host has a record of.
func keptNames(home string) ([]string, error) {
	files, err := filepath.Glob(filepath.Join(home, filepath.FromSlash(keptDir), "*.json"))
	for i, f := range files {
		files[i] = strings.TrimSuffix(filepath.Base(f), ".json")
	}
	return files, err
}

// keptWindow is what tmux has of a kept session's window: the pane its
// harness runs in, or ran.
type keptWindow struct {
	session.Pane
	found bool
	// lost is true when the tmux server the window was opened on has ended,
	// and the window with it, whether or not another server runs now.
	lost bool
	// start is when the running server started, and known false when none
	// runs.
	start int64
	known bool
}

func (w keptWindow) alive() bool { return w.found && !w.Dead }

// see finds k's pane, wherever the operator has moved it, or by its window's
// name when none is recorded yet. A restarted server gives its IDs out
// again, so an ID counts only on the server that gave it.
func (k kept) see(d Deps) (keptWindow, error) {
	var w keptWindow
	var err error
	if w.start, w.known, err = d.Tmux.ServerStart(); err != nil {
		return w, err
	}
	w.lost = k.Pane != "" && !k.Closed && (!w.known || w.start != k.TmuxStart)
	if !w.known || k.Pane != "" && w.start != k.TmuxStart {
		return w, nil
	}
	panes, err := d.Tmux.Panes()
	if err != nil {
		return w, err
	}
	i := slices.IndexFunc(panes, func(p session.Pane) bool {
		return p.ID == k.Pane || k.Pane == "" && p.Name == k.window()
	})
	if i >= 0 {
		w.Pane, w.found = panes[i], true
	}
	return w, nil
}

// remember is list with key added, less its oldest past keptRequests.
func remember[T any](list []T, key T) []T {
	list = append(slices.Clone(list), key)
	return list[max(len(list)-keptRequests, 0):]
}

// keptOp is the kept session op called op, or nil for another.
func keptOp(op string, d Deps, in io.Reader) func() (any, error) {
	switch op {
	case "session-open":
		return withRequest(in, func(r OpenSessionRequest) (any, error) { return OpenSession(d, r) })
	case "session-read":
		return withRequest(in, func(r ReadSessionRequest) (any, error) { return ReadSession(d, r) })
	case "session-type":
		return withRequest(in, func(r TypeSessionRequest) (any, error) { return TypeSession(d, r) })
	case "session-move":
		return withRequest(in, func(r MoveSessionRequest) (any, error) { return MoveSession(d, r) })
	case "session-close":
		return withRequest(in, func(r CloseSessionRequest) (any, error) { return CloseSession(d, r) })
	}
	return nil
}

// withRequest runs an op on the JSON object on its standard input, refusing
// a field it does not know: a newer caller means something by it.
func withRequest[R any](in io.Reader, run func(R) (any, error)) func() (any, error) {
	return func() (any, error) {
		var r R
		dec := json.NewDecoder(io.LimitReader(in, 2<<20))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&r); err != nil {
			return nil, refuse("session JSON: %v", err)
		}
		return run(r)
	}
}
