package dev

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/dinoderek/engine/devtools/internal/lanes"
)

// engineCall is one run of a fake engine: its arguments, working directory
// and the summary.md it found there.
type engineCall struct {
	args, dir, summary string
}

// driftLine is what a fake engine prints, as engine gate record does.
const driftLine = "gate run 20261220T120000Z-ab12: drift 1 flag: unit +31% (12.0s vs 9.2s); load 0.4 per CPU at peak, 0.1 at the start"

// fakeEngine installs, as the tool's engine, a script that logs each call,
// prints driftLine and a warning to stderr, and exits with code. It never
// reaches the installed engine, a home directory or a server. calls reads the
// log.
func fakeEngine(t *testing.T, tool *Tool, code string) (calls func() []engineCall) {
	t.Helper()
	dir := t.TempDir()
	log, script := filepath.Join(dir, "calls"), filepath.Join(dir, "engine")
	text := "#!/bin/sh\n" +
		"{ printf 'args=%s\\n' \"$*\"; printf 'dir=%s\\n' \"$(pwd -P)\"; cat " + lanes.Results + "/summary.md; printf '\\036\\n'; } >> '" + log + "'\n" +
		"echo '" + driftLine + "'\n" +
		"echo 'engine: warning: a test warning' >&2\n" +
		"exit " + code + "\n"
	// A script written while another test forks can fail to run with "text
	// file busy" unless the fork lock is held.
	syscall.ForkLock.RLock()
	err := os.WriteFile(script, []byte(text), 0o755)
	syscall.ForkLock.RUnlock()
	if err != nil {
		t.Fatal(err)
	}
	tool.LookPath = func(name string) (string, error) {
		if name == "engine" {
			return script, nil
		}
		return "/bin/" + name, nil
	}
	return func() []engineCall {
		data, err := os.ReadFile(log)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			t.Fatal(err)
		}
		var out []engineCall
		for _, rec := range strings.Split(strings.TrimSuffix(string(data), "\x1e\n"), "\x1e\n") {
			args, rest, _ := strings.Cut(strings.TrimPrefix(rec, "args="), "\n")
			dir, summary, _ := strings.Cut(strings.TrimPrefix(rest, "dir="), "\n")
			out = append(out, engineCall{args: args, dir: dir, summary: summary})
		}
		return out
	}
}

const recordRegistry = "env\trequired\t*.go\tgo env GOOS\nfail\textra\t*\tgo no-such-subcommand\n"

// Every test path ends with one engine gate record from the root, after the
// run's own summary is written, failed lanes included; engine's output
// reaches the person and the gate's status stands.
func TestTestRecordsEachRunThatWritesASummary(t *testing.T) {
	t.Parallel()
	tool, stdout, stderr := fakeTool(t, nil)
	writeFile(t, filepath.Join(tool.Root, lanes.Registry), recordRegistry)
	calls := fakeEngine(t, &tool, "0")
	root, err := filepath.EvalSymlinks(tool.Root)
	if err != nil {
		t.Fatal(err)
	}
	for i, tc := range []struct {
		args    []string
		code    int
		summary string
	}{
		{args: []string{"test"}, summary: "- PASS env "},
		{args: []string{"test", "env"}, summary: "- PASS env "},
		{args: []string{"test", "for", "a.go"}, summary: "- PASS env "},
		{args: []string{"test", "--except", "env"}, summary: "Overall: PASS"},
		{args: []string{"test", "fail", "env"}, code: 1, summary: "- FAIL fail "},
	} {
		stdout.Reset()
		stderr.Reset()
		want(t, tool.Main(tc.args), tc.code, stdout, driftLine)
		want(t, 0, 0, stderr, "engine: warning: a test warning")
		got := calls()
		if len(got) != i+1 {
			t.Fatalf("%v: %d calls in all, want %d", tc.args, len(got), i+1)
		}
		last := got[i]
		if last.args != "gate record" || last.dir != root || !strings.Contains(last.summary, tc.summary) {
			t.Errorf("%v: engine ran as %+v, want gate record in %s with %q in the summary", tc.args, last, root, tc.summary)
		}
		// The run is judged by engine alone: dev adds no verdict of its own.
		for _, verdict := range []string{"quiet", "contended", "timings"} {
			if strings.Contains(stdout.String(), verdict) {
				t.Errorf("%v: dev printed a local verdict %q:\n%s", tc.args, verdict, stdout)
			}
		}
	}
}

// Whatever engine does, the gate's status is the lanes'.
func TestTestRecordingNeverChangesTheStatus(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, code string
		missing    bool
		stderr     string
	}{
		{name: "missing", missing: true},
		{name: "failing", code: "3", stderr: "engine: warning: a test warning"},
		{name: "offline, keeping the record", code: "0", stderr: "engine: warning: a test warning"},
		{name: "unstartable", stderr: "dev: engine gate record: "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			for _, lanesRun := range []struct {
				args []string
				code int
			}{{[]string{"test", "env"}, 0}, {[]string{"test", "fail"}, 1}} {
				tool, stdout, stderr := fakeTool(t, nil)
				writeFile(t, filepath.Join(tool.Root, lanes.Registry), recordRegistry)
				switch {
				case tc.missing:
				case tc.code == "":
					// a file engine cannot be started from
					notExec := filepath.Join(t.TempDir(), "engine")
					writeFile(t, notExec, "not a program")
					tool.LookPath = func(string) (string, error) { return notExec, nil }
				default:
					fakeEngine(t, &tool, tc.code)
				}
				want(t, tool.Main(lanesRun.args), lanesRun.code, stdout, "Overall: ")
				if tc.stderr == "" && stderr.Len() != 0 {
					t.Errorf("%v: stderr %q, want none", lanesRun.args, stderr)
				}
				if tc.stderr != "" && !strings.Contains(stderr.String(), tc.stderr) {
					t.Errorf("%v: stderr %q lacks %q", lanesRun.args, stderr, tc.stderr)
				}
			}
		})
	}
}

// Nothing is recorded on CI, nor by a run that writes no summary of its own:
// help, the listing, a selection error, a run with no lane, or a run whose
// summary cannot be written or whose last results cannot be cleared.
func TestTestRecordsNothingWithoutAFreshSummary(t *testing.T) {
	t.Parallel()
	tool, stdout, _ := fakeTool(t, nil)
	calls := fakeEngine(t, &tool, "0")
	want(t, tool.Main([]string{"test"}), 1, stdout) // no registry yet
	writeFile(t, filepath.Join(tool.Root, lanes.Registry), recordRegistry+
		"blocker\textra\t*\tmkdir "+lanes.Results+"/summary.md\n")
	for _, args := range [][]string{
		{"help"}, {"test", "--list"}, {"test", "nope"}, {"test", "--except", "nope"},
		{"test", "for", "README.md"}, {"test", "for", "--diff", "--only"}, {"test", "blocker"},
	} {
		tool.Main(args)
	}
	ci := tool
	ci.LookupEnv = func(name string) (string, bool) { return "true", name == "CI" }
	stdout.Reset()
	want(t, ci.Main([]string{"test", "fail", "env"}), 1, stdout, "- PASS env", "- FAIL fail")
	if _, err := os.Stat(filepath.Join(tool.Root, lanes.Results, "summary.md")); err != nil {
		t.Errorf("CI keeps its results: %v", err)
	}
	if got := calls(); len(got) != 0 {
		t.Fatalf("engine ran: %+v", got)
	}

	if os.Geteuid() == 0 {
		t.Skip("root removes read-only directories' entries")
	}
	results := filepath.Join(tool.Root, lanes.Results)
	if err := os.Chmod(results, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(results, 0o755) })
	want(t, tool.Main([]string{"test", "env"}), 1, stdout)
	if got := calls(); len(got) != 0 {
		t.Errorf("engine ran on the last run's summary: %+v", got)
	}
}

// ./dev timings is gone, and a run leaves no timing files of its own.
func TestTimingsAreRetired(t *testing.T) {
	t.Parallel()
	tool, stdout, stderr := fakeTool(t, nil)
	want(t, tool.Main([]string{"timings", "drift"}), 2, stderr, `unknown verb "timings"`)
	want(t, tool.Main([]string{"help"}), 0, stdout, "engine gate record")
	if strings.Contains(stdout.String(), "  timings ") {
		t.Errorf("usage still offers timings:\n%s", stdout)
	}
	writeFile(t, filepath.Join(tool.Root, lanes.Registry), recordRegistry)
	want(t, tool.Main([]string{"test", "env"}), 0, stdout, "PASS env")
	entries, err := os.ReadDir(filepath.Join(tool.Root, lanes.Results))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if got := strings.Join(names, " "); got != "env.txt summary.md" {
		t.Errorf("results = %s, want env.txt summary.md", got)
	}
}
