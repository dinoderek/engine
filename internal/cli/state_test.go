package cli

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/session"
)

var stateAt = time.Date(2026, 10, 25, 22, 30, 0, 0, time.UTC)

// recordedEvent is a Codex hook event cut to the fields the hook reads; the
// hook package's tests run the full recordings.
func recordedEvent(t *testing.T, name string) string {
	t.Helper()
	return `{"session_id":"` + codexSession + `","turn_id":"turn-a","hook_event_name":"` + name + `","tool_name":"Bash"}`
}

const codexSession = "01a1752f-8cf9-7592-bdbd-7a42730e503a"

func runStateHook(in string, vars map[string]string) (int, string) {
	var errOut bytes.Buffer
	env := Env{In: strings.NewReader(in), Out: &bytes.Buffer{}, Err: &errOut, Getenv: func(k string) string { return vars[k] },
		Now: func() time.Time { return stateAt }}
	return Run([]string{"hook", "state", "--harness", "codex"}, env), errOut.String()
}

// Every state the hook writes is one the reader accepts, so a status that
// reads the file never calls a recorded event's state unknown.
func TestStateHookWritesTheStateFile(t *testing.T) {
	t.Parallel()
	tests := []struct {
		event string
		want  string
	}{
		{"SessionStart", session.StateWaiting},
		{"UserPromptSubmit", session.StateWorking},
		{"PostToolUse", session.StateWorking},
		{"Stop", session.StateWaiting},
		{"Interrupt", session.StateWaiting},
		{"PermissionRequest", session.StateWaiting},
		{"SessionEnd", session.StateEnded},
	}
	for _, tt := range tests {
		t.Run(tt.event, func(t *testing.T) {
			dir := t.TempDir()
			code, stderr := runStateHook(recordedEvent(t, tt.event), map[string]string{session.RunDirVar: dir})
			if code != 0 {
				t.Fatalf("exit %d, stderr %q", code, stderr)
			}
			got, ok := session.ReadHarnessState(dir)
			want := session.HarnessState{State: tt.want, Event: tt.event, At: stateAt, SessionID: codexSession, TurnID: "turn-a"}
			if !ok || got != want {
				t.Errorf("state %+v (read %v), want %+v", got, ok, want)
			}
		})
	}
}

// Serial: it changes the working directory, which every test shares.
func TestStateHookDoesNothingElsewhere(t *testing.T) {
	dir := t.TempDir()
	cwd := t.TempDir()
	tests := map[string]struct {
		in   string
		vars map[string]string
		code int
		msg  string
	}{
		"outside an engine run":        {recordedEvent(t, "Stop"), nil, 0, ""},
		"an unattended denial":         {recordedEvent(t, "PermissionRequest"), map[string]string{session.RunDirVar: dir, session.UnattendedVar: "1"}, 0, ""},
		"an event that says nothing":   {recordedEvent(t, "Notification"), map[string]string{session.RunDirVar: dir}, 0, ""},
		"an unreadable event":          {"not json", map[string]string{session.RunDirVar: dir}, 1, "unreadable state event"},
		"a run directory that is gone": {recordedEvent(t, "Stop"), map[string]string{session.RunDirVar: filepath.Join(dir, "gone")}, 1, "record the session state"},
	}
	t.Chdir(cwd) // a hook that wrote to "" would leave its file here
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			code, stderr := runStateHook(tt.in, tt.vars)
			if code != tt.code || !strings.Contains(stderr, tt.msg) {
				t.Errorf("exit %d, stderr %q; want %d, %q", code, stderr, tt.code, tt.msg)
			}
			for _, where := range []string{dir, cwd} {
				if _, ok := session.ReadHarnessState(where); ok {
					t.Errorf("a state file was written in %s", where)
				}
			}
		})
	}
}

// A plugin's state hook names its harness, and records only a run whose
// record names that harness: a Claude reviewer a Codex executor starts
// inherits the Codex run's variables, and must not write its state. The
// harness the environment names does not count.
func TestStateHookRecordsOnlyItsOwnHarnessRun(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name, flag, run, env string
		wrote                bool
	}{
		{"its own harness's run", "claude", "claude", "", true},
		{"another harness's run", "claude", "codex", "", false},
		{"Codex in a Claude run", "codex", "claude", "", false},
		{"a run that names no harness", "claude", "", "", true},
		{"a run with no record yet", "claude", "-", "", true},
		{"the environment's harness is not read", "claude", "claude", "codex", true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			if tt.run != "-" {
				if err := session.WriteRecord(dir, session.Record{Schema: session.RecordSchema, RunID: "r", Harness: tt.run, Spawned: stateAt}); err != nil {
					t.Fatal(err)
				}
			}
			args := []string{"hook", "state", "--harness", tt.flag}
			vars := map[string]string{session.RunDirVar: dir, session.HarnessVar: tt.env}
			var errOut bytes.Buffer
			env := Env{In: strings.NewReader(recordedEvent(t, "Stop")), Out: &bytes.Buffer{}, Err: &errOut, Getenv: func(k string) string { return vars[k] },
				Now: func() time.Time { return stateAt }}
			if code := Run(args, env); code != 0 {
				t.Fatalf("exit %d, stderr %q", code, errOut.String())
			}
			if _, ok := session.ReadHarnessState(dir); ok != tt.wrote {
				t.Errorf("state file written %v, want %v", ok, tt.wrote)
			}
		})
	}
}
