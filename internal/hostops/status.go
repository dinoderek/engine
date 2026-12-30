package hostops

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/dinoderek/engine/internal/harness"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/session"
)

// ScreenLines is how much of a window's screen status returns.
const ScreenLines = 20

// PaneTailLines and PaneTailAge bound the pane log tail status returns: how
// many lines, and how recently the log was last written. The newest run of
// every session name is listed, so the tail is limited to a run that just
// ended.
const (
	PaneTailLines = 20
	PaneTailAge   = time.Hour
)

// Status is status's reply: what this host's sessions are doing now.
type Status struct {
	Checkpoints bool `json:"checkpoints,omitempty"`
	// TestStages is set by a host that reports the gates its sessions run
	// (Run.Tests); an older one leaves it out.
	TestStages bool                     `json:"test_stages,omitempty"`
	Quota      map[string]session.Quota `json:"quota,omitempty"`
	APIKeys    []KeyStatus              `json:"api_keys,omitempty"`
	// Slots is how many sessions the host runs at once, and FreeSlots how
	// many more it can start: only a live window with a run recorded under
	// its name holds one. HeavySlots is how many of them may be heavy, and
	// FreeHeavySlots how many more heavy sessions it can start, never more
	// than FreeSlots.
	Slots          int      `json:"slots"`
	FreeSlots      int      `json:"free_slots"`
	HeavySlots     int      `json:"heavy_slots"`
	FreeHeavySlots int      `json:"free_heavy_slots"`
	Windows        []Window `json:"windows"`
	// HarnessErrors says, by harness, why its sessions' states are unknown.
	HarnessErrors map[string]string `json:"harness_errors,omitempty"`
	// Runs is the newest run of each session name, by name. RunsError
	// names the run.json files that could not be read: those runs are
	// unknown.
	Runs      []Run  `json:"runs"`
	RunsError string `json:"runs_error,omitempty"`
	// SignedOut names the harnesses this host runs whose own CLI says they
	// are signed out. A harness whose check cannot run is not listed.
	SignedOut []string `json:"signed_out,omitempty"`
	// Unlaunchable says, by harness, why the pinned binary of a harness this
	// host lists cannot be launched: the same check a spawn refuses on, a
	// stat that never runs the binary. A harness that can be launched is not
	// listed, nor is any on a host too old to report it.
	Unlaunchable map[string]string `json:"unlaunchable,omitempty"`
	// TmuxCwdGone is set when the tmux server's working directory no longer
	// exists: the host is unready, and placement skips it. TmuxCwdError says
	// why the directory could not be read, when it could not.
	TmuxCwdGone  *TmuxCwdGone `json:"tmux_cwd_gone,omitempty"`
	TmuxCwdError string       `json:"tmux_cwd_error,omitempty"`
	// TmuxUnit is set when the tmux server runs inside a systemd service,
	// so stopping or restarting that service ends every window. It does not
	// make the host unready. TmuxUnitError says why the server's cgroup could
	// not be read, when it could not.
	TmuxUnit      *TmuxUnit `json:"tmux_unit,omitempty"`
	TmuxUnitError string    `json:"tmux_unit_error,omitempty"`
	// TmuxStart is when the session tmux server started, in epoch seconds.
	// TmuxKnown is false when no tmux server runs: a restarted server has a
	// new start time, and a host with none running has no time to compare.
	TmuxStart int64 `json:"tmux_start,omitempty"`
	TmuxKnown bool  `json:"tmux_known"`
	// MemoryAvailable is how much memory the host can give new work, in
	// bytes, as its kernel estimates it; zero is unknown (memoryAvailable).
	MemoryAvailable int64 `json:"memory_available,omitempty"`
	// Load is the host's load sample, taken as status ran; nil when the
	// probe failed or the host's engine predates it (SampleLoad).
	Load *LoadSample `json:"load,omitempty"`
}

// Window is a window of the tmux session engine.
type Window struct {
	Name  string `json:"name"`
	ID    string `json:"id"`
	Alive bool   `json:"alive"`
	// ExitCode is the exit code of a window whose command has exited, unless
	// a signal ended it.
	ExitCode *int `json:"exit_code,omitempty"`
	// Harness is the harness the window's newest run launched, and State
	// what its session is doing, from that harness's probe: working, waiting,
	// limited, or unknown (left out). A dead window, or one with no run, is unknown.
	Harness    string `json:"harness,omitempty"`
	APIKeyName string `json:"api_key_name,omitempty"`
	KeyAuth    string `json:"key_auth,omitempty"`
	State      string `json:"state,omitempty"`
	// WaitingFor says what a waiting session needs, when its harness says.
	WaitingFor string `json:"waiting_for,omitempty"`
	// Dialog is true for a waiting session held at a dialog that typed
	// input would answer: nothing may be typed into it.
	Dialog bool `json:"dialog,omitempty"`
	// Background is true for a working session whose last turn has ended:
	// only a background job keeps it busy, and it takes typed input.
	Background bool `json:"background,omitempty"`
	// ResetsAt is the usage limit reset, in epoch seconds, or zero if unknown.
	ResetsAt int64 `json:"resets_at,omitempty"`
	// LastActivity is when a live window's session last showed activity, in
	// epoch seconds: its harness transcript's modification time, else its
	// pane log's. Zero is unknown, never quiet.
	LastActivity int64 `json:"last_activity,omitempty"`
	// Screen is the last ScreenLines lines of a window whose session is not
	// working, or is working but has been quiet for QuietWait.
	Screen string `json:"screen,omitempty"`
	// Denial is the newest entry of a waiting session's permissions.jsonl,
	// when that entry is a denial.
	Denial *Denial `json:"denial,omitempty"`
}

// AtLimit reports whether the window's session is live and waits on a usage
// limit: limited, or waiting with a limit reset.
func (w Window) AtLimit() bool {
	return w.Alive && (w.State == session.StateLimited || w.State == session.StateWaiting && w.ResetsAt > 0)
}

// Run is a run directory and its run.json.
type Run struct {
	// KeyAuth is a conclusive keyed authentication result, even for a
	// recently ended run whose window disappeared before the poll.
	KeyAuth string         `json:"key_auth,omitempty"`
	Name    string         `json:"name"`
	Dir     string         `json:"dir"`
	Record  session.Record `json:"run"`
	// PaneTail is the last PaneTailLines lines of the run's pane log, for a
	// run with no live window whose log was written within PaneTailAge.
	PaneTail string `json:"pane_tail,omitempty"`
	// Limit is set for a run with no live window whose harness marker says
	// it stopped at a usage limit: it died there.
	Limit *RunLimit `json:"limit,omitempty"`
	// OOM is set for a run with no live window whose session scope systemd
	// recorded an OOM kill in, as its window ended.
	OOM *RunOOM `json:"oom,omitempty"`
	// PaneKey is the public key, in hex, of a server run's pane key.
	PaneKey string `json:"pane_key,omitempty"`
	// Tests are the gates its runners reported, for a run with a live window.
	Tests []session.TestStage `json:"tests,omitempty"`
}

// RunLimit is the usage limit a run with no live window stopped at.
type RunLimit struct {
	// ResetsAt is the reset in epoch seconds, or zero when unknown.
	ResetsAt int64 `json:"resets_at,omitempty"`
}

// ReadStatus reads this host's windows and the state of each, each harness's
// quota and sign-in, newest runs and free slots, heavy and all, and the
// screen of every window whose session is not working, and when its tmux
// server started. A tmux that cannot list its windows, or say when it
// started, fails the op: nothing it would say is known.
func ReadStatus(d Deps) (Status, error) {
	cfg, host, err := openHost(d.Home)
	if err != nil {
		return Status{}, err
	}
	adapters, err := d.adapters()
	if err != nil {
		return Status{}, err
	}
	serverPID, _, _ := d.Tmux.ServerPid()
	windows, err := d.Tmux.Windows()
	if err != nil {
		return Status{}, err
	}
	start, known, err := d.Tmux.ServerStart()
	if err != nil {
		return Status{}, err
	}
	codes, err := d.Tmux.ExitCodes()
	if err != nil {
		return Status{}, err
	}
	s := Status{Checkpoints: true, TestStages: true, Slots: host.Slots(), HeavySlots: host.HeavySlots(), Windows: []Window{}, Runs: []Run{}, TmuxStart: start, TmuxKnown: known}
	runs, err := session.LatestRuns(d.Home)
	if runs == nil {
		runs = map[string]session.Run{}
	}
	marked, markErr := d.markedRuns(windows, runs)
	if err := errors.Join(err, markErr); err != nil {
		s.RunsError = err.Error()
	}
	states := s.observe(adapters, host, windows, runs, d.clock())
	s.Unlaunchable = unlaunchable(host, d.Home)
	s.APIKeys = keyStatus(d.Home, cfg, host, adapters)
	s.readServer(d)
	s.MemoryAvailable = d.memoryAvailable(d.goos())
	s.Load = d.loadSample(d.goos(), d.cpus())
	for _, w := range windows {
		out := window(w, runs, states, codes)
		id, read := marked[w.ID]
		if serverPID > 0 && s.RunsError == "" && read && screenAllowed(out, runs[w.Name], id, len(cfg.APIKeys) > 0) &&
			(out.State != session.StateWorking || quiet(out.LastActivity, d.clock())) {
			out.Screen, _ = d.Tmux.CapturePane(w.PaneID, ScreenLines)
		}
		s.Windows = append(s.Windows, out)
	}
	s.discardStaleScreens(d.Tmux, serverPID)
	live, heavy := session.SlotsHeld(windows, runs)
	s.FreeSlots = max(s.Slots-live, 0)
	s.FreeHeavySlots = min(max(s.HeavySlots-heavy, 0), s.FreeSlots)
	s.Runs = d.listRuns(adapters, runs, s.Windows, states)
	return s, nil
}

// Pane IDs may be reused by a replacement server. A capture is safe to
// return only if the server still matches the one read before listing panes.
func (s *Status) discardStaleScreens(tm *session.Tmux, serverPID int) {
	if !slices.ContainsFunc(s.Windows, func(w Window) bool { return w.Screen != "" }) {
		return
	}
	if pid, running, err := tm.ServerPid(); err == nil && running && pid == serverPID {
		return
	}
	for i := range s.Windows {
		s.Windows[i].Screen = ""
	}
}

// unlaunchable is why each harness host lists cannot be launched there, by
// harness, or nil when every one can.
func unlaunchable(host hosts.Host, home string) map[string]string {
	var out map[string]string
	for _, name := range host.Harnesses {
		if _, why := harnessBin(host, name, home); why != "" {
			if out == nil {
				out = map[string]string{}
			}
			out[name] = why
		}
	}
	return out
}

// window is tmux's window w as status reports it: its exit code if dead, the
// state and last activity of its newest run's session.
func window(w session.WindowInfo, runs map[string]session.Run, states map[string]harness.State, codes map[string]int) Window {
	out := Window{Name: w.Name, ID: w.ID, Alive: !w.Dead}
	if code, ok := codes[w.ID]; ok && w.Dead {
		out.ExitCode = &code
	}
	if r, ok := runs[w.Name]; ok {
		out.Harness, out.APIKeyName = r.Record.Harness, r.Record.APIKeyName
		if st, ok := states[w.Name]; ok {
			out.KeyAuth = st.KeyAuth
			if out.Alive {
				out.State, out.WaitingFor, out.Dialog, out.Background, out.ResetsAt = st.State, st.WaitingFor, st.Dialog, st.Background, st.ResetsAt
			}
		}
		if out.State == session.StateWaiting {
			out.Denial = LastDenial(filepath.Join(r.Dir, session.PermissionLog))
		}
		if out.Alive {
			out.LastActivity = lastActivity(r)
		}
	}
	return out
}

// listRuns is the newest run of each session name, sorted by name. An
// ended run carries its limit marker and, for unkeyed runs, its pane tail.
func (d Deps) listRuns(a harness.Adapters, runs map[string]session.Run, windows []Window, states map[string]harness.State) []Run {
	alive := map[string]bool{}
	for _, w := range windows {
		alive[w.Name] = alive[w.Name] || w.Alive
	}
	out := []Run{}
	for name, r := range runs {
		st := states[name]
		run := Run{Name: name, Dir: r.Dir, Record: r.Record, KeyAuth: st.KeyAuth}
		if r.Record.Control {
			run.PaneKey, _ = session.PanePublicKey(r.Dir) // a run spawned before pane keys has none
		}
		if alive[name] {
			run.Tests = session.TestStages(r.Record.Worktree, r.Record.RunID, d.clock())
		} else {
			if r.Record.APIKeyName == "" {
				run.PaneTail = d.paneTail(r.Dir)
			}
			run.Limit = runLimit(a, r, st)
			run.OOM = d.readOOM(r)
		}
		out = append(out, run)
	}
	slices.SortFunc(out, func(a, b Run) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// runLimit uses the keyed turn observation or the harness's run marker.
func runLimit(a harness.Adapters, r session.Run, st harness.State) *RunLimit {
	if r.Record.APIKeyName != "" && st.State == session.StateLimited {
		return &RunLimit{ResetsAt: st.ResetsAt}
	}
	h, ok := a.Get(r.Record.Harness)
	if !ok {
		return nil
	}
	m, ok := h.(harness.LimitMarker)
	if !ok {
		return nil
	}
	if reset, limited := m.RunLimit(r.Dir); limited {
		return &RunLimit{ResetsAt: reset}
	}
	return nil
}

// observe has each adapter read its harness on this host, given the newest
// run of every live window that names it, and records each one's quota,
// sign-in and errors. It returns the windows' states by name.
func (s *Status) observe(a harness.Adapters, host hosts.Host, windows []session.WindowInfo, runs map[string]session.Run, now time.Time) map[string]harness.State {
	states := map[string]harness.State{}
	for _, name := range a.Names() {
		h, _ := a.Get(name)
		snap := h.Observe(context.Background(), host, observableRuns(name, windows, runs, now))
		if snap.Quota != nil {
			if s.Quota == nil {
				s.Quota = map[string]session.Quota{}
			}
			s.Quota[name] = *snap.Quota
		}
		if snap.SignedOut {
			s.SignedOut = append(s.SignedOut, name)
		}
		if snap.Error != "" {
			if s.HarnessErrors == nil {
				s.HarnessErrors = map[string]string{}
			}
			s.HarnessErrors[name] = snap.Error
		}
		for w, st := range snap.Sessions {
			states[w] = st
		}
	}
	return states
}
