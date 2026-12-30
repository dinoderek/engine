package hostops

import (
	"context"
	"errors"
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
	// StateError says why the state is unknown, when it could not be read. A
	// window that is gone has only ResetsAt, when a usage limit was the last
	// that was seen of it.
	State      string `json:"state,omitempty"`
	WaitingFor string `json:"waiting_for,omitempty"`
	Dialog     bool   `json:"dialog,omitempty"`
	Background bool   `json:"background,omitempty"`
	ResetsAt   int64  `json:"resets_at,omitempty"`
	// Unsent is true while its input holds text that was not sent.
	Unsent     bool   `json:"unsent,omitempty"`
	StateError string `json:"state_error,omitempty"`
	SignedOut  bool   `json:"signed_out,omitempty"`
	// PaneKey is OpenedSession's, for an opening whose reply was lost.
	PaneKey string `json:"pane_key,omitempty"`
	// Address is where the operator opens the live window's conversation in
	// the harness's apps, or empty when the harness gives none.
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

// ReadSession observes a kept session. It changes nothing.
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
	if out.PaneKey, err = session.PanePublicKey(dir); err != nil && !errors.Is(err, os.ErrNotExist) {
		return out, err
	}
	if !w.alive() {
		out.ResetsAt = lastLimit(d, k)
	}
	if !w.found {
		return out, nil
	}
	out.Window = w.Window // where the operator has moved the pane, if they did
	if w.Dead {
		out.ExitCode = w.ExitCode
		out.Screen, _ = d.Tmux.CapturePane(w.ID, ScreenLines)
		return out, nil
	}
	return out, out.readLive(d, k, w)
}

// lastLimit is when the usage limit resets that k's harness last marked, in
// epoch seconds, or zero when there is none or its reset is unknown.
func lastLimit(d Deps, k kept) int64 {
	h, err := adapterFor(d, k.Harness)
	if err != nil {
		return 0
	}
	marker, ok := h.(harness.LimitMarker)
	if !ok {
		return 0
	}
	reset, _ := marker.RunLimit(k.runDir(d.Home))
	return reset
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
	out.StateError, out.SignedOut, out.Unsent = live.stateError, live.signedOut, live.unsent
	if live.compacting {
		out.Compaction = &Compaction{Began: c.CompactionBegan, Running: true}
	} else if !c.CompactionBegan.IsZero() {
		out.Compaction = &Compaction{Began: c.CompactionBegan, Completed: !c.Compacting(), Ended: c.CompactionEnded}
	}
	dir := k.runDir(d.Home)
	out.LastActivity = lastActivity(session.Run{Dir: dir, Record: session.Record{PaneLog: filepath.Join(dir, session.PaneLog)}})
	if out.State == "" {
		// The window may hold another conversation than the transcript's.
		if info, err := os.Stat(filepath.Join(dir, session.PaneLog)); err == nil {
			out.LastActivity = max(out.LastActivity, info.ModTime().Unix())
		}
	}
	out.Address = st.Address
	return nil
}

// keptLive is what a kept session's live window shows now.
type keptLive struct {
	conversation session.Conversation
	state        harness.State
	stateError   string
	signedOut    bool
	compacting   bool
	unsent       bool
	clears       string // the harness's line that clears a conversation
}

// observe reads the state the harness gives the live window w, then, since
// that takes a while, its screen and its conversation. A compaction that is
// refused or cancelled tells no hook, so one that has not completed is under
// way only while the screen shows it.
func (k kept) observe(d Deps, w keptWindow) (keptLive, error) {
	h, err := adapterFor(d, k.Harness)
	if err != nil {
		return keptLive{}, err
	}
	var out keptLive
	names, ok := h.Conversations()
	if !ok {
		return keptLive{}, refuseConfig("harness %s cannot hold a named conversation", k.Harness)
	}
	_, host, err := openHost(d.Home)
	if err != nil {
		return keptLive{}, err
	}
	run := session.Run{Dir: k.runDir(d.Home), Record: session.Record{Name: k.window(), Title: k.Title, Repo: k.Repo, Harness: k.Harness, Worktree: k.Dir, Spawned: k.Opened}}
	snap := h.Observe(context.Background(), host, map[string]session.Run{k.window(): run})
	out.state, out.stateError, out.signedOut = snap.Sessions[k.window()], snap.Error, snap.SignedOut
	out.clears = names.Clear()
	screen, err := d.Tmux.PaneScreen(w.ID)
	if err != nil {
		return keptLive{}, err
	}
	if out.conversation, _, err = session.ReadConversation(run.Dir); err != nil {
		return keptLive{}, err
	}
	text, _ := session.InputText(screen)
	out.unsent = text != ""
	c := out.conversation
	if c.Compacting() {
		out.compacting = d.Now().Sub(c.CompactionBegan) < compactionGrace || names.Compacting(screen)
	} else {
		// One a hook did not report, unless the screen has yet to drop one
		// that just completed.
		out.compacting = names.Compacting(screen) && d.Now().Sub(c.CompactionEnded) >= compactionGrace
	}
	return out, nil
}
