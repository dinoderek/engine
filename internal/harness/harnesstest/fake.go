package harnesstest

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/dinoderek/engine/internal/harness"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/session"
)

// Fake is an adapter that records what the core asks of it and answers what
// the test set. Its launch line is " fake-args -- <kickoff>", with the
// conversation it opens on, when named, before the --.
type Fake struct {
	// Called is the harness's name.
	Called string
	// Snapshot is what Observe returns; Observed records the runs it got.
	Snapshot harness.Snapshot
	Observed []map[string]session.Run
	// Joined and Warning are Join's answer.
	Joined  bool
	Warning string
	// TrustErr and ReleaseErr fail Trust and Release.
	TrustErr, ReleaseErr error
	// Hooked is HookedState's answer.
	Hooked bool
	// Named is whether it can hold a named conversation (fakeConversations).
	Named bool
	// Current and Dirs are its conversations' Calling and Dir. Marked, when
	// set, is RunLimit's answer for a run directory.
	Current string
	Dirs    map[string]string
	Marked  func(dir string) (int64, bool)
	// Look, when set, is Observe's answer in place of Snapshot.
	Look func(runs map[string]session.Run) harness.Snapshot
	// Keyed is RunsOnAPIKey's answer. Its key homes are under KeyRoot.
	// EnrollKey writes the key it reads to the key home's "login" file
	// (0600), unless EnrollErr fails it first; KeyReadyErr and SmokeErr are
	// KeyReady's and SmokeKey's answers.
	Keyed                            bool
	KeyRoot                          string
	EnrollErr, KeyReadyErr, SmokeErr error
	// Policy, Finds and Own are its hooks' Unattended, FindsRun and Entries.
	Policy harness.PermissionPolicy
	Finds  bool
	Own    map[string]harness.Entry
	// Detach, when Signalled is given an event of this kind, is the entry it
	// starts in the background, with the run directory and the session ID.
	Detach harness.EventKind
	// SetupTools, PluginVersion and Failed are Tools', Plugin's and
	// CheckFailed's answers; Steps are the setup steps.
	SetupTools    []string
	PluginVersion string
	Failed        [2]string
	Steps         []FakeStep
	// PluginUpdate and PluginUpdateErr are PluginUpdate's answer.
	PluginUpdate    []string
	PluginUpdateErr error
	// Diagnosis is what its diagnosis runs and answers.
	Diagnosis FakeDiagnosis
	// Agents are what Subagents reads from any transcript that exists.
	Agents []harness.Subagent

	mu        sync.Mutex
	calls     []string
	signalled []harness.Event
	runs      []harness.HookRun
}

// Signalled are the events Signalled got so far, and the run each was for.
func (f *Fake) Signalled() ([]harness.Event, []harness.HookRun) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]harness.Event(nil), f.signalled...), append([]harness.HookRun(nil), f.runs...)
}

// Calls are the launcher calls so far, one "<op> <session> <arg>" each.
func (f *Fake) Calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

func (f *Fake) record(parts ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, strings.Join(parts, " "))
}

func (f *Fake) Name() string { return f.Called }

func (f *Fake) Session(name string) harness.Launcher { return fakeLauncher{f, name} }

func (f *Fake) Observe(_ context.Context, _ hosts.Host, runs map[string]session.Run) harness.Snapshot {
	f.mu.Lock()
	f.Observed = append(f.Observed, runs)
	f.mu.Unlock()
	if f.Look != nil {
		return f.Look(runs)
	}
	return f.Snapshot
}

func (f *Fake) Setup() harness.Setup { return fakeSetup{f} }

func (f *Fake) CheckKickoff(marker string) string { return "fake check " + marker }

func (f *Fake) HookedState() bool { return f.Hooked }

func (f *Fake) RunsOnAPIKey() bool { return f.Keyed }

func (f *Fake) KeyHome(name string) string { return filepath.Join(f.KeyRoot, name) }

func (f *Fake) KeyFile() string { return "login" }

func (f *Fake) EnrollKey(_ context.Context, bin, dir string, key io.Reader) error {
	f.record("enroll-key", bin, dir)
	if f.EnrollErr != nil {
		return f.EnrollErr
	}
	data, err := io.ReadAll(key)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "login"), data, 0o600)
}

func (f *Fake) KeyReady(_ context.Context, bin, dir string) error {
	f.record("key-ready", bin, dir)
	return f.KeyReadyErr
}

func (f *Fake) SmokeKey(_ context.Context, bin, dir string) error {
	f.record("smoke-key", bin, dir)
	return f.SmokeErr
}

func (*Fake) CheckKeyLaunch(string) error { return nil }

// KeySession's launcher records the launcher calls with its key after the
// session's name. Its Env exports FAKE_HOME as the key home.
func (f *Fake) KeySession(name, key string) harness.Launcher {
	return fakeKeyLauncher{fakeLauncher{f, name + " " + key}, f.KeyHome(key)}
}

type fakeKeyLauncher struct {
	fakeLauncher
	home string
}

func (l fakeKeyLauncher) Join(string, string) (bool, string) {
	l.f.record("join", l.name)
	return false, ""
}

func (l fakeKeyLauncher) Env(bool) string {
	return "export FAKE_HOME=" + hosts.ShellWord(l.home) + " && "
}

type fakeLauncher struct {
	f    *Fake
	name string
}

func (l fakeLauncher) Join(bin, _ string) (bool, string) {
	l.f.record("join", l.name, bin)
	return l.f.Joined, l.f.Warning
}

func (l fakeLauncher) Trust(dir, _ string, _ bool) error {
	l.f.record("trust", l.name, dir)
	return l.f.TrustErr
}

func (l fakeLauncher) Release(dir string) error {
	l.f.record("release", l.name, dir)
	return l.f.ReleaseErr
}

func (l fakeLauncher) Env(bool) string { return "export FAKE_HOME=/fake && " }

func (l fakeLauncher) Args(s harness.Launch) string {
	args := " fake-args" + fakeConversationArgs(s.Conversation)
	for _, dir := range s.Reads {
		args += " --read " + hosts.ShellWord(dir)
	}
	return args + " -- " + hosts.ShellWord(s.Kickoff)
}

func (f *Fake) Hooks() harness.Hooks { return fakeHooks{f} }

// fakeHooks reads an event as {"kind": …, "name": …, "session_id": …,
// "cwd": …, "command": …, "prompt": …, "transcript": …, "cleared": …}, and
// denies with {"denied": <message>}.
type fakeHooks struct{ f *Fake }

func (h fakeHooks) Event(raw []byte) (harness.Event, error) {
	var e struct {
		Kind      harness.EventKind `json:"kind"`
		Name      string            `json:"name"`
		SessionID string            `json:"session_id"`
		Cwd       string            `json:"cwd"`
		Command   string            `json:"command"`
		Prompt    string            `json:"prompt"`
		Cleared   bool              `json:"cleared"`
		// Transcript is a file of the session's prompts, one JSON string
		// per line.
		Transcript string `json:"transcript"`
	}
	if err := json.Unmarshal(raw, &e); err != nil {
		return harness.Event{}, err
	}
	return harness.Event{Kind: e.Kind, Name: e.Name, SessionID: e.SessionID, Cwd: e.Cwd, Command: e.Command, Prompt: e.Prompt, Transcript: e.Transcript, Cleared: e.Cleared}, nil
}

// Prompts reads a fake transcript: one JSON string per line, or an object
// {"injected": text} for a turn the harness injected and {"typed": text,
// "entered": time} for one with the time a person entered it.
func (fakeHooks) Prompts(transcript string) ([]harness.Prompt, error) {
	data, err := os.ReadFile(transcript)
	if err != nil {
		return nil, err
	}
	var prompts []harness.Prompt
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var p string
		var turn struct {
			Injected *string   `json:"injected"`
			Typed    string    `json:"typed"`
			Entered  time.Time `json:"entered"`
		}
		switch {
		case line == "":
		case json.Unmarshal([]byte(line), &p) == nil:
			prompts = append(prompts, harness.Prompt{Text: p})
		case json.Unmarshal([]byte(line), &turn) != nil:
		case turn.Injected != nil:
			prompts = append(prompts, harness.Prompt{Text: *turn.Injected, Injected: true})
		case turn.Typed != "":
			prompts = append(prompts, harness.Prompt{Text: turn.Typed, Entered: turn.Entered})
		}
	}
	return prompts, nil
}

func (fakeHooks) Deny(w io.Writer, message string) error {
	return json.NewEncoder(w).Encode(map[string]string{"denied": message})
}

func (h fakeHooks) Unattended() harness.PermissionPolicy { return h.f.Policy }

func (h fakeHooks) FindsRun() bool { return h.f.Finds }

func (h fakeHooks) Signalled(c harness.HookContext, ev harness.Event) {
	h.f.mu.Lock()
	h.f.signalled = append(h.f.signalled, ev)
	h.f.runs = append(h.f.runs, c.Run)
	h.f.mu.Unlock()
	if h.f.Detach != "" && ev.Kind == h.f.Detach && c.Detach != nil {
		if err := c.Detach("fake-entry", c.Run.Dir, ev.SessionID); err != nil {
			fmt.Fprintln(c.Err, "fake detach:", err)
		}
	}
}

func (h fakeHooks) Entries() map[string]harness.Entry { return h.f.Own }

// FakeStep is a setup step that records "setup <name>" and ends as Outcome,
// or as Run says when set.
type FakeStep struct {
	Name    string
	Outcome harness.Outcome
	Acts    bool
	Run     func(t harness.Target) (harness.Outcome, error)
}

type fakeSetup struct{ f *Fake }

func (s fakeSetup) Tools() []string { return s.f.SetupTools }

func (s fakeSetup) Plugin(harness.Shell) (string, bool, error) {
	return s.f.PluginVersion, s.f.PluginVersion != "", nil
}

func (s fakeSetup) Steps(t harness.Target) []harness.Step {
	var steps []harness.Step
	for _, fs := range s.f.Steps {
		steps = append(steps, harness.Step{Name: fs.Name, Acts: fs.Acts, Run: func() (harness.Outcome, error) {
			s.f.record("setup", fs.Name)
			if fs.Run != nil {
				return fs.Run(t)
			}
			return fs.Outcome, nil
		}})
	}
	return steps
}

func (s fakeSetup) CheckFailed(harness.Target) (string, string) { return s.f.Failed[0], s.f.Failed[1] }

func (s fakeSetup) PluginUpdate(hosts.Host, string) ([]harness.SetupCommand, error) {
	var ops []harness.SetupCommand
	for _, cmd := range s.f.PluginUpdate {
		ops = append(ops, harness.SetupCommand{Operation: cmd, Line: cmd, Limit: harness.MarketplaceLimit})
	}
	return ops, s.f.PluginUpdateErr
}

var _ harness.Adapter = (*Fake)(nil)
