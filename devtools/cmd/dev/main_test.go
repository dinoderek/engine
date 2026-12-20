package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// asDev makes this test binary run as the dev binary: a test starts it with
// the variable set, and the lanes it runs inherit it, so a lane's leading
// `dev` comes back here too.
const asDev = "DEV_TEST_AS_DEV"

func TestMain(m *testing.M) {
	if os.Getenv(asDev) == "1" {
		main()
	}
	os.Exit(m.Run())
}

// registryRow is the named lane's row in this repository's own registry, so
// the module below runs the lane as shipped.
func registryRow(t *testing.T, lane string) string {
	t.Helper()
	f, err := os.Open(filepath.Join("..", "..", "..", "scripts", "lanes.tsv"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	scan := bufio.NewScanner(f)
	for scan.Scan() {
		if strings.HasPrefix(scan.Text(), lane+"\t") {
			return scan.Text() + "\n"
		}
	}
	t.Fatalf("scripts/lanes.tsv has no %s lane (%v)", lane, scan.Err())
	return ""
}

func run(t *testing.T, dir, name string, args ...string) {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%s %s: %v\n%s", name, strings.Join(args, " "), err, out)
	}
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// devEnv is this process's environment as a host's, off CI, with no base of
// its own and a stand-in engine session, attempt a-test, in place of any
// real one: data is its XDG_DATA_HOME, where the retired timing history
// lived, and bin, holding a fake engine, leads its PATH. It runs as dev.
func devEnv(data, bin string) []string {
	var env []string
	for _, kv := range os.Environ() {
		name, value, _ := strings.Cut(kv, "=")
		switch {
		case name == "PATH":
			env = append(env, "PATH="+bin+string(os.PathListSeparator)+value)
		case name != "CI" && name != "DEV_UNIT_BASE" && name != "XDG_DATA_HOME" &&
			name != asDev && !strings.HasPrefix(name, "ENGINE_"):
			env = append(env, kv)
		}
	}
	return append(env, "XDG_DATA_HOME="+data, "ENGINE_ATTEMPT_ID=a-test", asDev+"=1")
}

// fakeEngine writes, in a new directory it returns, an engine that copies
// what it is asked for, from where, in which session, and the summary and
// reports it finds to calls/<n>, n counting its runs from 1, and prints a
// drift line.
func fakeEngine(t *testing.T) (bin, calls string) {
	t.Helper()
	bin, calls = t.TempDir(), t.TempDir()
	text := "#!/bin/sh\n" +
		"n=$(ls '" + calls + "' | wc -l | tr -d ' '); d='" + calls + "'/$((n + 1)); mkdir \"$d\"\n" +
		"echo \"$*\" > \"$d/args\"; pwd -P > \"$d/dir\"; echo \"$ENGINE_ATTEMPT_ID\" > \"$d/attempt\"; cp .test-ai-results/* \"$d\"/\n" +
		"echo 'gate run 20261220T120000Z-ab12: 3 baseline runs, no drift yet'\n"
	syscall.ForkLock.RLock() // or running it can fail with "text file busy"
	err := os.WriteFile(filepath.Join(bin, "engine"), []byte(text), 0o755)
	syscall.ForkLock.RUnlock()
	if err != nil {
		t.Fatal(err)
	}
	return bin, calls
}

// history seeds data with the retired timing history, and returns a check
// that it is unchanged and that nothing else was written under data.
func history(t *testing.T, data string) func() {
	t.Helper()
	old := filepath.Join(data, "engine", "gate-timings", "2026-12", "20261201T000000.000Z-1.jsonl")
	write(t, old, `{"kind":"run","run":"20261201T000000.000Z-1"}`+"\n")
	return func() {
		t.Helper()
		var files []string
		err := filepath.WalkDir(data, func(path string, d os.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				files = append(files, path)
			}
			return err
		})
		got, rerr := os.ReadFile(old)
		if err != nil || rerr != nil || len(files) != 1 || string(got) != `{"kind":"run","run":"20261201T000000.000Z-1"}`+"\n" {
			t.Errorf("data holds %v (%v, %v), history %q", files, err, rerr, got)
		}
	}
}

// The dev binary, run as ./dev test for --diff on a module of three packages
// with the shipped unit lane and engine.toml: a change to package a selects a
// and b, which imports it, and not c; its go statement adds the race lane on
// those same packages; and its new function, which no test runs, fails the
// unit lane's incremental coverage, which names its lines. The failed run
// still writes both reports engine.toml declares and is recorded once, from
// the root, leaving the retired timing history alone.
func TestTestForDiffEndToEnd(t *testing.T) {
	t.Parallel()
	for _, tool := range []string{"git", "go"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " not installed")
		}
	}
	root := t.TempDir()
	files := map[string]string{
		"go.mod":            "module m\n\ngo 1.22\n",
		"scripts/lanes.tsv": registryRow(t, "unit") + "race\textra\t*.go\tgo list ./...\n",
		".gitignore":        ".test-ai-results/\n",
		"a/a.go":            "package a\n\nfunc A() int { return 1 }\n",
		"a/a_test.go":       "package a\n\nimport \"testing\"\n\nfunc TestA(t *testing.T) {\n\tif A() != 1 {\n\t\tt.Fatal(A())\n\t}\n}\n",
		"b/b.go":            "package b\n\nimport \"m/a\"\n\nfunc B() int { return a.A() }\n",
		"b/b_test.go":       "package b\n\nimport \"testing\"\n\nfunc TestB(t *testing.T) { B() }\n",
		"c/c.go":            "package c\n\nfunc C() int { return 3 }\n",
		"c/c_test.go":       "package c\n\nimport \"testing\"\n\nfunc TestC(t *testing.T) { C() }\n",
		"engine.toml":       shipped(t, "engine.toml"),
	}
	for name, text := range files {
		write(t, filepath.Join(root, name), text)
	}
	run(t, root, "git", "init", "--quiet")
	run(t, root, "git", "add", "-A")
	run(t, root, "git", "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "--quiet", "-m", "base")
	write(t, filepath.Join(root, "a", "a.go"), "package a\n\nfunc A() int { return 1 }\n\n"+
		"// Spin is new, and no test runs it.\nfunc Spin(n int) int {\n\tdone := make(chan int)\n\tgo func() { done <- n }()\n\tv := <-done\n\tv += A()\n\treturn v\n}\n")

	data := t.TempDir()
	untouched := history(t, data)
	bin, calls := fakeEngine(t)
	cmd := exec.Command(os.Args[0], "test", "for", "--diff", "HEAD")
	cmd.Dir = root
	cmd.Env = devEnv(data, bin)
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 1 {
		t.Fatalf("exit %v, want 1\n%s", err, out)
	}
	for _, line := range []string{
		"selects lanes: unit, race; packages, 2 of 3: ./a ./b; race, because a/a.go holds a go statement\n",
		"FAIL unit", "PASS race", "gate run 20261220T120000Z-ab12: 3 baseline runs, no drift yet\n",
	} {
		if !strings.Contains(string(out), line) {
			t.Errorf("output lacks %q:\n%s", line, out)
		}
	}
	results := filepath.Join(root, ".test-ai-results")
	unit, err := os.ReadFile(filepath.Join(results, "unit.txt"))
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{"ok  \tm/a", "ok  \tm/b", "unit: changed lines no test ran: a/a.go:7-11\n", "unit: 0.0% of 6 changed statements since ", "unit: 1 problem(s)\n"} {
		if !strings.Contains(string(unit), line) {
			t.Errorf("unit lane lacks %q:\n%s", line, unit)
		}
	}
	if strings.Contains(string(unit), "m/c") {
		t.Errorf("unit lane ran package c:\n%s", unit)
	}
	if race, err := os.ReadFile(filepath.Join(results, "race.txt")); err != nil || !strings.HasSuffix(string(race), "\n\nm/a\nm/b\n") {
		t.Errorf("race lane ran on %q, %v; want m/a and m/b only", race, err)
	}
	recorded(t, root, calls)
	untouched()
}

// shipped is a file of this repository's.
func shipped(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "..", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// recorded checks that engine ran once, as engine gate record from root in
// the session dev ran in, when the run's summary and reports were in place: a go test -json report
// of packages a and b and their tests, and a cover profile of both.
func recorded(t *testing.T, root, calls string) {
	t.Helper()
	read := func(name string) string {
		data, err := os.ReadFile(filepath.Join(calls, "1", name))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	if entries, err := os.ReadDir(calls); err != nil || len(entries) != 1 {
		t.Fatalf("engine ran %d times, want once (%v)", len(entries), err)
	}
	real, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	if args, dir, attempt := read("args"), read("dir"), read("attempt"); args != "gate record\n" || dir != real+"\n" || attempt != "a-test\n" {
		t.Errorf("engine ran as %q in %q for attempt %q, want gate record in %s for a-test", args, dir, attempt, real)
	}
	if summary := read("summary.md"); !strings.Contains(summary, "- FAIL unit") || !strings.Contains(summary, "- PASS race") {
		t.Errorf("engine read summary:\n%s", summary)
	}
	results := map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(read("go-test.jsonl")), "\n") {
		var e struct{ Action, Package, Test string }
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			t.Fatalf("report line %q: %v", line, err)
		}
		results[strings.TrimSpace(e.Package+" "+e.Test)] = e.Action
	}
	want := map[string]string{"m/a": "pass", "m/a TestA": "pass", "m/b": "pass", "m/b TestB": "pass"}
	if len(results) != len(want) {
		t.Errorf("report results %v, want %v", results, want)
	}
	for k, v := range want {
		if results[k] != v {
			t.Errorf("report results %v, want %v", results, want)
		}
	}
	cover := read("coverage.out")
	if !strings.HasPrefix(cover, "mode: set\n") || !strings.Contains(cover, "m/a/a.go:3.16,3.26 1 1\n") || !strings.Contains(cover, "m/b/b.go:5.16,5.30 1 1\n") {
		t.Errorf("cover profile:\n%s", cover)
	}
	for _, retired := range []string{"timings.jsonl", "go-test-timings.jsonl"} {
		if _, err := os.Stat(filepath.Join(calls, "1", retired)); !os.IsNotExist(err) {
			t.Errorf("the run wrote %s: %v", retired, err)
		}
	}
}
