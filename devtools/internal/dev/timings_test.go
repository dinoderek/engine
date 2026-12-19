package dev

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/devtools/internal/lanes"
	"github.com/dinoderek/engine/devtools/internal/repo"
	"github.com/dinoderek/engine/devtools/internal/timings"
)

type quietProbe struct{}

func (quietProbe) Load() (float64, error)    { return 0.5, nil }
func (quietProbe) Top(int) ([]string, error) { return nil, nil }

func TestTestRecordsTimings(t *testing.T) {
	tool, stdout, stderr := fakeTool(t, func(name string, args []string) (string, error) {
		switch strings.Join(args, " ") {
		case "rev-parse HEAD":
			return "abc123\n", nil
		case "rev-parse --abbrev-ref HEAD":
			return "feat/x\n", nil
		}
		return " M a.go\n", nil
	})
	dir := filepath.Join(t.TempDir(), "history")
	tool.Record = true
	tool.Timings = timings.Config{
		Dir: dir, Run: timings.Row{Host: "h", CPUs: 4}, Probe: quietProbe{},
		PID: 1, Alive: func(int) bool { return false }, Now: time.Now, Warn: stderr,
	}
	writeFile(t, filepath.Join(tool.Root, lanes.Registry), "env\trequired\t*.go\tgo env GOOS\nos\textra\t*\tgo env GOARCH\n")
	for pid, args := range [][]string{{"test"}, {"test", "os", "env"}, {"test", "for", "a.go"}} {
		tool.Timings.PID = pid + 1
		want(t, tool.Main(args), 0, stdout, "PASS env")
	}

	runs, _, err := timings.LoadRuns(dir, timings.Default)
	if err != nil {
		t.Fatal(err)
	}
	var sets []string
	for _, r := range runs {
		sets = append(sets, r.Set+":"+r.Lanes)
		if r.Commit != "abc123" || r.Branch != "feat/x" || !r.Dirty || r.Host != "h" {
			t.Errorf("run row = %+v", r.Row)
		}
	}
	if strings.Join(sets, " ") != "full:env named:env,os for:env" {
		t.Errorf("runs = %v", sets)
	}
	if _, err := os.Stat(filepath.Join(tool.Root, lanes.Results, timings.RunFile)); err != nil {
		t.Error(err)
	}
	if stderr.Len() != 0 {
		t.Errorf("warnings: %s", stderr)
	}

	stdout.Reset()
	want(t, tool.Main([]string{"timings", "runs"}), 0, stdout, "for", "quiet")
	want(t, tool.Main([]string{"timings"}), 2, stdout, "usage: ./dev timings")
	// drift judges this checkout's last run, the "for" one.
	stdout.Reset()
	want(t, tool.Main([]string{"timings", "drift"}), 0, stdout, "for ", "fewer than 5")
	writeFile(t, filepath.Join(dir, "2000-01", "20000101T000000.000Z-9.jsonl"), "nope\n")
	want(t, tool.Main([]string{"timings", "runs"}), 0, stderr, "dev: timings: skipped")
	if err := os.Mkdir(filepath.Join(dir, "2000-01", "20000102T000000.000Z-9.jsonl"), 0o755); err != nil {
		t.Fatal(err)
	}
	want(t, tool.Main([]string{"timings", "runs"}), 1, stderr, "dev: timings:")
	if err := os.WriteFile(filepath.Join(tool.Root, lanes.Results, timings.RunFile), []byte("nope"), 0o644); err != nil {
		t.Fatal(err)
	}
	if tool.localRun() != "" {
		t.Error("a corrupt run file named a run")
	}
	tool.Timings.Dir = ""
	stderr.Reset()
	want(t, tool.Main([]string{"timings", "runs"}), 1, stderr, "neither XDG_DATA_HOME nor HOME")
}

func TestHostTimings(t *testing.T) {
	vars := map[string]string{"HOME": "/home/me"}
	getenv := func(k string) string { return vars[k] }
	cfg, record := hostTimings(getenv)
	if !record || cfg.Dir != filepath.Join("/home/me", ".local", "share", "engine", "gate-timings") || cfg.Run.CPUs == 0 {
		t.Errorf("host: %+v, record %v", cfg, record)
	}
	vars["CI"] = "true"
	if _, record := hostTimings(getenv); record {
		t.Error("CI records timings")
	}
	delete(vars, "CI")
	delete(vars, "HOME")
	if _, record := hostTimings(getenv); record {
		t.Error("no HOME records timings")
	}
}

// The unit lane must leave its rows where the recorder looks for them.
func TestTheUnitLaneWritesWhereTheRecorderReads(t *testing.T) {
	root, err := repo.Root(".")
	if err != nil {
		t.Fatal(err)
	}
	registry, err := lanes.Load(root)
	if err != nil {
		t.Fatal(err)
	}
	unit, err := lanes.Select(registry, []string{"unit"})
	if err != nil {
		t.Fatal(err)
	}
	command := strings.Join(unit[0].Command, " ")
	if want := "-timings " + lanes.Results + "/" + timings.TestsFile; !strings.Contains(command, want) {
		t.Errorf("unit lane %q lacks %q", command, want)
	}
}
