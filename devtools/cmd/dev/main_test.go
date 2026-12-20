package main

import (
	"bufio"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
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

// devEnv is this process's environment as a host's, off CI and with no base
// of its own, recording its timings under dataHome; it runs as dev.
func devEnv(dataHome string) []string {
	var env []string
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if name != "CI" && name != "DEV_UNIT_BASE" && name != "XDG_DATA_HOME" && name != asDev {
			env = append(env, kv)
		}
	}
	return append(env, "XDG_DATA_HOME="+dataHome, asDev+"=1")
}

// The dev binary, run as ./dev test for --diff on a module of three packages
// with the shipped unit lane: a change to package a selects a and b, which
// imports it, and not c; its go statement adds the race lane on those same
// packages; and its new function, which no test runs, fails the unit lane's
// incremental coverage, which names its lines.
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
	}
	for name, text := range files {
		write(t, filepath.Join(root, name), text)
	}
	run(t, root, "git", "init", "--quiet")
	run(t, root, "git", "add", "-A")
	run(t, root, "git", "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "--quiet", "-m", "base")
	write(t, filepath.Join(root, "a", "a.go"), "package a\n\nfunc A() int { return 1 }\n\n"+
		"// Spin is new, and no test runs it.\nfunc Spin(n int) int {\n\tdone := make(chan int)\n\tgo func() { done <- n }()\n\tv := <-done\n\tv += A()\n\treturn v\n}\n")

	cmd := exec.Command(os.Args[0], "test", "for", "--diff", "HEAD")
	cmd.Dir = root
	cmd.Env = devEnv(t.TempDir())
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 1 {
		t.Fatalf("exit %v, want 1\n%s", err, out)
	}
	for _, line := range []string{
		"selects lanes: unit, race; packages, 2 of 3: ./a ./b; race, because a/a.go holds a go statement\n",
		"FAIL unit", "PASS race",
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
}
