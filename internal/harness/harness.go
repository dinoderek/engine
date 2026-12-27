// Package harness is what engine asks of an agent harness, such as Claude
// Code or Codex: the Adapter interface and the neutral types it speaks. The
// core (the host ops, setup, hooks and the coordinator) knows harnesses only
// through it, and gets its adapters from the registry
// (internal/harness/registry), which is the only package that names one.
package harness

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/session"
)

// Env is the outside world an adapter reads and runs. Tests replace each
// part.
type Env struct {
	// Exec runs the host's own CLIs, such as the harness binary and ps.
	Exec session.Runner
	Home string
	// Getenv reads the caller's environment; nil reads every name as empty.
	Getenv func(string) string
	Now    func() time.Time
}

// Var reads name from the environment, or "" when Getenv is nil.
func (e Env) Var(name string) string {
	if e.Getenv == nil {
		return ""
	}
	return e.Getenv(name)
}

// Time is Now, or the wall clock when Now is nil.
func (e Env) Time() time.Time {
	if e.Now == nil {
		return time.Now()
	}
	return e.Now()
}

// Adapter is everything engine does that differs between harnesses.
type Adapter interface {
	// Name is the harness's name as hosts.toml, run.json and ENGINE_HARNESS
	// spell it.
	Name() string
	// Session is the launch of the session called name. Files a launch
	// writes for this one session are named after it.
	Session(name string) Launcher
	// Observe reads, once per status, what the harness says on this host:
	// its quota, its sign-in and the state of each run in runs, the newest
	// run of every live window that names this harness, by window name. It
	// never fails: what it cannot read stays unknown, with the reason.
	Observe(ctx context.Context, host hosts.Host, runs map[string]session.Run) Snapshot
	// Hooks are the harness's hook events and replies, and its own entries.
	Hooks() Hooks
	// Setup is what `engine setup` does for this harness on a host that
	// runs it.
	Setup() Setup
	// CheckKickoff is the preflight session's first message; marker is the
	// file the session writes and reads back.
	CheckKickoff(marker string) string
	// Conversations is how the harness holds a conversation engine names,
	// and false when it cannot: no launch then names one.
	Conversations() (Conversations, bool)
	// HookedState is true when the session's state comes from its hooks
	// alone, so a check whose session wrote no state file fails.
	HookedState() bool
}

// LimitMarker is an adapter that keeps a usage limit marker in each run's
// directory. Status reads it for a run with no live window, so a session
// that died at a limit ends resumable.
type LimitMarker interface {
	// RunLimit reads the marker in the run directory dir: whether the run
	// stopped at a usage limit that no resume cleared, and its reset in epoch
	// seconds, or zero when unknown.
	RunLimit(dir string) (resetsAt int64, limited bool)
}

// Launcher is one session's launch.
type Launcher interface {
	// Join decides, through the harness binary bin, whether a session
	// launched with the expanded launch line joins the host's remote-control
	// daemon. It only reads. When the session starts without, warning says
	// why; a joined session the apps cannot see yet is warned too.
	Join(bin, line string) (joined bool, warning string)
	// Trust makes dir, a folder in clone, trusted for the session, so no
	// trust prompt blocks its start.
	Trust(dir, clone string, joined bool) error
	// Release deletes the files that Trust and the launch wrote for this
	// session alone. An empty dir deletes only what needs no folder. It runs
	// for every adapter at release, whatever the run's harness: a spawn that
	// failed before run.json may have written them.
	Release(dir string) error
	// Env is the shell that exports the harness's config location, ending
	// in " && ": the tmux server's environment may differ from the caller's.
	Env(joined bool) string
	// Args follow the launch line, ending in the kickoff.
	Args(l Launch) string
}

// Launch is what a session's window runs.
type Launch struct {
	// Line is the host's launch line, expanded; Dir the session's folder;
	// RunDir its run directory.
	Line, Dir, RunDir string
	// Kickoff is the session's first message. Only a named conversation may
	// open without one.
	Kickoff string
	// Conversation is the named conversation the session opens on, or zero
	// for one the harness names itself. Only an adapter with Conversations
	// is given one.
	Conversation Conversation
	// Reads are more directories the session may read without a prompt.
	Reads []string
	// Unattended is a hands-off session, which nobody watches.
	Unattended bool
	// Joined is a session that joins the host's remote-control daemon.
	Joined bool
	// ServerURL, TokenFile and Attempt are the control server's, or empty
	// without one.
	ServerURL, TokenFile, Attempt string
	// Path are the host's directories the window puts first on PATH. A
	// session whose agent runs outside the window passes the window's PATH
	// on when there are any.
	Path []string
}

// Snapshot is what one Observe read.
type Snapshot struct {
	// Quota is the account's newest reading, or nil when unknown.
	Quota *session.Quota
	// SignedOut is true only when the harness's own CLI says so.
	SignedOut bool
	// Sessions is the state of each run Observe was given, by window name;
	// a missing name is unknown.
	Sessions map[string]State
	// Error says why the sessions are unknown, when they all are.
	Error string
}

// State is a live window's state.
type State struct {
	// KeyAuth is the latest conclusive authentication result for a keyed
	// run, in session's terms. It carries no provider response text.
	KeyAuth string
	// State is session.StateWorking, StateWaiting or StateLimited.
	State string
	// WaitingFor says what a waiting session needs, when the harness says.
	WaitingFor string
	// Dialog is a waiting session held at a dialog that typed input would
	// answer, such as a trust prompt whose default exits: it stalls as a
	// wait does, but nothing is typed into it.
	Dialog bool
	// Background is a working session whose last turn has ended: only a
	// background job keeps it busy, and it takes typed input.
	Background bool
	// ResetsAt is a limited session's reset, in epoch seconds, or zero.
	ResetsAt int64
	// Address is where the operator opens a run's named conversation in the
	// harness's apps, as the harness gives it, or empty. An address in the
	// conversation's text never counts.
	Address string
}

// Adapters is every adapter engine knows, by name.
type Adapters interface {
	// Get returns the adapter called name; "" is the default one.
	Get(name string) (Adapter, bool)
	// Names lists the adapters, the default first.
	Names() []string
}

// NewAdapters is the adapters given, the first being the default.
func NewAdapters(list ...Adapter) Adapters {
	return adapters(list)
}

type adapters []Adapter

func (a adapters) Get(name string) (Adapter, bool) {
	if name == "" && len(a) > 0 {
		return a[0], true
	}
	i := slices.IndexFunc(a, func(x Adapter) bool { return x.Name() == name })
	if i < 0 {
		return nil, false
	}
	return a[i], true
}

func (a adapters) Names() []string {
	names := make([]string, len(a))
	for i, x := range a {
		names[i] = x.Name()
	}
	return names
}

// Lookup returns the adapter called name, or an error naming the ones there
// are.
func Lookup(a Adapters, name string) (Adapter, error) {
	if a != nil {
		if x, ok := a.Get(name); ok {
			return x, nil
		}
	}
	var names []string
	if a != nil {
		names = a.Names()
	}
	if len(names) == 0 {
		return nil, fmt.Errorf("unknown harness %q: no harness adapters", name)
	}
	return nil, fmt.Errorf("unknown harness %q: want %s", name, strings.Join(names, " or "))
}

// SubagentReader is an adapter that reads the subagents a session started
// from its transcript, for the run summary and the run archive.
type SubagentReader interface {
	// Subagents are the subagents the session whose transcript is at path
	// started, in the order it started them. A transcript it cannot read is
	// an error; a line it cannot parse is skipped.
	Subagents(transcript string) ([]Subagent, error)
}

// MaxSubagentPrompt bounds a Subagent's Prompt.
const MaxSubagentPrompt = 4096

// Subagent is one subagent a session started.
type Subagent struct {
	// ID is the harness's own name for the call; Name is what the session
	// called the subagent, such as its description or task name.
	ID, Name string
	// Prompt is the start of what the session asked of it, when the
	// harness records it in the clear (MaxSubagentPrompt bytes at most).
	Prompt string
	// Started is when the session started it, and Returned when its result
	// reached the session, or zero while it has not.
	Started, Returned time.Time
	// Transcript is the path of the subagent's own transcript, when the
	// harness keeps one the session's transcript names.
	Transcript string
}
