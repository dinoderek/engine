package hostops

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/dinoderek/engine/internal/harness"
	"github.com/dinoderek/engine/internal/session"
)

// compactionGrace is how long a compaction that began may take to show on
// the screen, and one that completed to leave it.
const compactionGrace = 10 * time.Second

// ReadSessionRequest names the kept session session-read observes.
type ReadSessionRequest struct {
	Name string `json:"name"`
}

// SessionReport is session-read's reply: what a kept session is doing.
type SessionReport struct {
	Name string `json:"name"`
	// Known is false when no session of the name was opened on this host;
	// nothing else is then set.
	Known bool `json:"known"`
	// Request and Attempt are the last opening's.
	Request string    `json:"request,omitempty"`
	Attempt string    `json:"attempt,omitempty"`
	Opened  time.Time `json:"opened,omitzero"`
	Window  string    `json:"window,omitempty"`
	Alive   bool      `json:"alive"`
	// Closed is true once session-close closed it. TmuxLost is true when the
	// tmux server that held the window has ended, and the window with it.
	Closed   bool `json:"closed,omitempty"`
	TmuxLost bool `json:"tmux_lost,omitempty"`
	// ExitCode and Screen are a dead window's exit code, unless a signal
	// ended it, and its last lines.
	ExitCode *int   `json:"exit_code,omitempty"`
	Screen   string `json:"screen,omitempty"`
	// Conversation is the main conversation, which a resume opens.
	Conversation string `json:"conversation,omitempty"`
	// State, WaitingFor, Dialog, Background and ResetsAt are a live window's,
	// as in Window: a waiting session that waits for nothing is idle.
	// StateError says why the state is unknown, when it could not be read.
	State      string `json:"state,omitempty"`
	WaitingFor string `json:"waiting_for,omitempty"`
	Dialog     bool   `json:"dialog,omitempty"`
	Background bool   `json:"background,omitempty"`
	ResetsAt   int64  `json:"resets_at,omitempty"`
	StateError string `json:"state_error,omitempty"`
	SignedOut  bool   `json:"signed_out,omitempty"`
	// Address is where the operator opens the live window's conversation in
	// the harness's apps, or empty when the harness has printed none.
	Address string `json:"address,omitempty"`
	// Compaction is the main conversation's last one in this window, or nil.
	Compaction   *Compaction `json:"compaction,omitempty"`
	LastActivity int64       `json:"last_activity,omitempty"`
	// Dir is where the conversation runs, and DirGone true when it is not
	// there. Worktree is the session's own, at Head; Changes says what it
	// holds that keeps it from moving.
	Dir           string `json:"dir,omitempty"`
	DirGone       bool   `json:"dir_gone,omitempty"`
	Worktree      string `json:"worktree,omitempty"`
	Head          string `json:"head,omitempty"`
	Changes       string `json:"changes,omitempty"`
	WorktreeError string `json:"worktree_error,omitempty"`
}

// Compaction is a compaction of the conversation. Not Running and not
// Completed, it stopped early: it was refused or cancelled.
type Compaction struct {
	Began     time.Time `json:"began,omitzero"`
	Running   bool      `json:"running"`
	Completed bool      `json:"completed"`
	Ended     time.Time `json:"ended,omitzero"`
}

// ReadSession observes a kept session. It changes nothing but its cache of
// the address.
func ReadSession(d Deps, r ReadSessionRequest) (SessionReport, error) {
	out := SessionReport{Name: r.Name}
	k, ok, err := readKept(d.Home, r.Name)
	if err != nil || !ok {
		return out, err
	}
	w, err := k.see(d)
	if err != nil {
		return out, err
	}
	dir := k.runDir(d.Home)
	out.Known, out.Request, out.Attempt, out.Opened, out.Window = true, k.Request, k.Attempt, k.Opened, k.Window
	out.Alive, out.Closed, out.TmuxLost, out.Dir, out.Worktree = w.alive(), k.Closed, w.lost, k.Dir, k.Worktree
	c, _, err := session.ReadConversation(dir)
	if err != nil {
		return out, err
	}
	out.Conversation = c.Main()
	out.readTree(d, k)
	if !w.found {
		return out, nil
	}
	if w.Dead {
		codes, err := d.Tmux.ExitCodes()
		if code, ok := codes[w.ID]; ok && err == nil {
			out.ExitCode = &code
		}
		out.Screen, _ = d.Tmux.Capture(w.ID, ScreenLines)
		return out, nil
	}
	return out, out.readLive(d, k, w)
}

func (out *SessionReport) readTree(d Deps, k kept) {
	_, err := os.Stat(k.Dir)
	out.DirGone = errors.Is(err, os.ErrNotExist)
	repo, err := session.ParseRepo(k.Repo)
	if err == nil {
		out.Head, out.Changes, err = k.repos(d).ReadTreeAt(repo, k.window())
	}
	if err != nil {
		out.WorktreeError = err.Error()
	}
}

// readLive reads the live window w's state, address and compaction.
func (out *SessionReport) readLive(d Deps, k kept, w keptWindow) error {
	live, err := k.observe(d, w)
	if err != nil {
		return err
	}
	st, c := live.state, live.conversation
	out.Conversation = c.Main()
	out.State, out.WaitingFor, out.Dialog, out.Background, out.ResetsAt = st.State, st.WaitingFor, st.Dialog, st.Background, st.ResetsAt
	out.StateError, out.SignedOut = live.stateError, live.signedOut
	if live.compacting {
		out.Compaction = &Compaction{Began: c.CompactionBegan, Running: true}
	} else if !c.CompactionBegan.IsZero() {
		out.Compaction = &Compaction{Began: c.CompactionBegan, Completed: !c.Compacting(), Ended: c.CompactionEnded}
	}
	dir := k.runDir(d.Home)
	out.LastActivity = lastActivity(session.Run{Dir: dir, Record: session.Record{PaneLog: filepath.Join(dir, session.PaneLog)}})
	out.Address, err = readAddress(dir, live.names)
	return err
}

// keptLive is what a kept session's live window shows now.
type keptLive struct {
	names        harness.Conversations
	conversation session.Conversation
	state        harness.State
	stateError   string
	signedOut    bool
	screen       string
	compacting   bool
}

// observe reads the state the harness gives the live window w, then, since
// that takes a while, its screen and its conversation. A compaction that is refused or cancelled tells no hook, so one
// that has not completed is under way only while the screen shows it.
func (k kept) observe(d Deps, w keptWindow) (keptLive, error) {
	h, err := adapterFor(d, k.Harness)
	if err != nil {
		return keptLive{}, err
	}
	var out keptLive
	var ok bool
	if out.names, ok = h.Conversations(); !ok {
		return keptLive{}, refuseConfig("harness %s cannot hold a named conversation", k.Harness)
	}
	_, host, err := openHost(d.Home)
	if err != nil {
		return keptLive{}, err
	}
	run := session.Run{Dir: k.runDir(d.Home), Record: session.Record{Name: k.window(), Title: k.Title, Repo: k.Repo, Harness: k.Harness, Worktree: k.Dir, Spawned: k.Opened}}
	snap := h.Observe(context.Background(), host, map[string]session.Run{k.window(): run})
	out.state, out.stateError, out.signedOut = snap.Sessions[k.window()], snap.Error, snap.SignedOut
	if out.screen, err = d.Tmux.Screen(w.ID); err != nil {
		return keptLive{}, err
	}
	if out.conversation, _, err = session.ReadConversation(run.Dir); err != nil {
		return keptLive{}, err
	}
	c := out.conversation
	if c.Compacting() {
		out.compacting = d.Now().Sub(c.CompactionBegan) < compactionGrace || out.names.Compacting(out.screen)
	} else {
		// One a hook did not report, unless the screen has yet to drop one
		// that just completed.
		out.compacting = out.names.Compacting(out.screen) && d.Now().Sub(c.CompactionEnded) >= compactionGrace
	}
	return out, nil
}

// addressAt is how far the pane log has been read for the address, and the
// last one in it.
type addressAt struct {
	Read    int64  `json:"read"`
	Address string `json:"address"`
}

// The pane log is read addressChunk bytes at a time, each starting
// addressOverlap before the end of the last, so an address across two is
// found.
const (
	addressChunk   = 4 << 20
	addressOverlap = 4 << 10
)

// readAddress is the last address in the pane log in dir. It reads only what
// the log gained since the last read.
func readAddress(dir string, names harness.Conversations) (string, error) {
	var at addressAt
	file := filepath.Join(dir, addressFile)
	if data, err := os.ReadFile(file); err == nil {
		_ = json.Unmarshal(data, &at) // unreadable starts over
	}
	log, err := os.Open(filepath.Join(dir, session.PaneLog))
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	defer func() { _ = log.Close() }()
	was := at
	buf := make([]byte, addressChunk)
	for {
		from := max(at.Read-addressOverlap, 0)
		n, err := log.ReadAt(buf, from)
		if err != nil && !errors.Is(err, io.EOF) {
			return "", err
		}
		if found := names.Address(buf[:n]); found != "" {
			at.Address = found
		}
		at.Read = max(from+int64(n), at.Read)
		if n < len(buf) {
			break
		}
	}
	if at != was {
		data, err := json.Marshal(at)
		if err != nil {
			return "", err
		}
		if err := session.WriteFile(file, data, 0o600); err != nil {
			return "", err
		}
	}
	return at.Address, nil
}
