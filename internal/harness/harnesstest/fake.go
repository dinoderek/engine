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

	"github.com/dinoderek/engine/internal/harness"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/session"
)

// Fake is an adapter that records what the core asks of it and answers what
// the test set. Its launch line is " fake-args -- <kickoff>".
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
	// Keyed is RunsOnAPIKey's answer. Its key homes are under KeyRoot.
	// EnrollKey writes the key it reads to the key home's "login" file
	// (0600), unless EnrollErr fails it first; KeyReadyErr and SmokeErr are
	// KeyReady's and SmokeKey's answers.
	Keyed                            bool
	KeyRoot                          string
	EnrollErr, KeyReadyErr, SmokeErr error
	LineErr, IsolatedErr, ContainErr error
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

// KeySession's launcher records "line", "isolated" and the launcher calls
// with its key after the session's name; LineErr and IsolatedErr fail Line
// and Isolated. Its Env exports FAKE_HOME as the key home.
func (f *Fake) KeySession(name, key string) harness.KeyLauncher {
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

func (l fakeKeyLauncher) Line(line string) (string, error) {
	l.f.record("line", l.name)
	return line, l.f.LineErr
}

func (l fakeKeyLauncher) Isolated(_ context.Context, bin, dir, line string) error {
	l.f.record("isolated", l.name, bin, dir, line)
	return l.f.IsolatedErr
}

// Contain records the command and runs it as it is: the fake has no sandbox.
func (l fakeKeyLauncher) Contain(_, dir, _ string, cmd []string) ([]string, func(), error) {
	l.f.record(append([]string{"contain", l.name, dir}, cmd...)...)
	return cmd, func() {}, l.f.ContainErr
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
	return " fake-args -- " + hosts.ShellWord(s.Kickoff)
}

func (f *Fake) Hooks() harness.Hooks { return fakeHooks{f} }

// fakeHooks reads an event as {"kind": …, "name": …, "session_id": …,
// "cwd": …, "command": …, "prompt": …, "transcript": …}, and denies with
// {"denied": <message>}.
type fakeHooks struct{ f *Fake }

func (h fakeHooks) Event(raw []byte) (harness.Event, error) {
	var e struct {
		Kind      harness.EventKind `json:"kind"`
		Name      string            `json:"name"`
		SessionID string            `json:"session_id"`
		Cwd       string            `json:"cwd"`
		Command   string            `json:"command"`
		Prompt    string            `json:"prompt"`
		// Transcript is a file of the session's prompts, one JSON string
		// per line.
		Transcript string `json:"transcript"`
	}
	if err := json.Unmarshal(raw, &e); err != nil {
		return harness.Event{}, err
	}
	return harness.Event{Kind: e.Kind, Name: e.Name, SessionID: e.SessionID, Cwd: e.Cwd, Command: e.Command, Prompt: e.Prompt, Transcript: e.Transcript}, nil
}

// Prompts reads a fake transcript: one JSON string per line, or an object
// {"injected": text} for a turn the harness injected.
func (fakeHooks) Prompts(transcript string) ([]harness.Prompt, error) {
	data, err := os.ReadFile(transcript)
	if err != nil {
		return nil, err
	}
	var prompts []harness.Prompt
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var p string
		var injected struct {
			Text *string `json:"injected"`
		}
		switch {
		case line == "":
		case json.Unmarshal([]byte(line), &p) == nil:
			prompts = append(prompts, harness.Prompt{Text: p})
		case json.Unmarshal([]byte(line), &injected) == nil && injected.Text != nil:
			prompts = append(prompts, harness.Prompt{Text: *injected.Text, Injected: true})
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

func (s fakeSetup) PluginUpdate(hosts.Host, string) ([]string, error) {
	return s.f.PluginUpdate, s.f.PluginUpdateErr
}

var _ harness.Adapter = (*Fake)(nil)
