package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const gateSummaryText = "# Quality gate results\n\nRun started: 2026-12-19T20:15:00Z\n\n" +
	"- PASS lint (3.1s) — .test-ai-results/lint.txt\n- PASS unit (61.5s) — .test-ai-results/unit.txt\n\nOverall: PASS\n"

const gateReports = `[[gate.report]]
lane = "unit"
kind = "tests"
format = "go-test-json"
path = ".test-ai-results/go-test.jsonl"

[[gate.report]]
lane = "unit"
kind = "coverage"
format = "go-cover"
path = ".test-ai-results/cover.out"

[[gate.report]]
lane = "race"
kind = "tests"
format = "go-test-json"
path = ".test-ai-results/race.jsonl"
`

// gateRepo is a repo root, with a .git directory, holding files by path.
func gateRepo(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	files[".git/HEAD"] = "ref: refs/heads/main\n"
	for name, text := range files {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// adoptedRepo is a repo whose last gate run wrote every report its
// engine.toml declares for the lanes that ran.
func adoptedRepo() map[string]string {
	return map[string]string{
		"go.mod":                      "module example.com/m\n",
		".test-ai-results/summary.md": gateSummaryText,
		".test-ai-results/go-test.jsonl": `{"Action":"pass","Package":"example.com/m/a","Test":"TestA","Elapsed":0.5}` + "\n" +
			`{"Action":"pass","Package":"example.com/m/a","Elapsed":0.6}` + "\n",
		".test-ai-results/cover.out": "mode: set\nexample.com/m/a/a.go:1.1,2.1 3 1\nexample.com/m/a/a.go:3.1,4.1 1 0\n",
		"engine.toml":                gateReports,
	}
}

func runGate(t *testing.T, dir string, args ...string) (int, string, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code := Run(append([]string{"gate"}, args...), Env{Out: &out, Err: &errOut, Dir: dir})
	return code, out.String(), errOut.String()
}

func TestGateCheckPasses(t *testing.T) {
	t.Parallel()
	root := gateRepo(t, adoptedRepo())
	if err := os.Mkdir(filepath.Join(root, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	code, out, errOut := runGate(t, filepath.Join(root, "sub"), "check")
	if code != 0 || errOut != "" {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	for _, want := range []string{
		".test-ai-results/go-test.jsonl (lane unit, tests, go-test-json): 1 packages, 1 tests\n",
		".test-ai-results/cover.out (lane unit, coverage, go-cover): 75.0% of 4 statements in 1 files\n",
		".test-ai-results/race.jsonl (lane race, tests, go-test-json): not read, the lane did not run in the last gate run\n",
		"engine.toml: ok\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("stdout lacks %q:\n%s", want, out)
		}
	}
}

func TestGateCheckWithoutEngineToml(t *testing.T) {
	t.Parallel()
	root := gateRepo(t, map[string]string{})
	code, out, errOut := runGate(t, root, "check")
	if code != 0 || errOut != "" || out != "no engine.toml at "+root+": this repo declares no gate reports\n" {
		t.Errorf("exit %d: %q %q", code, out, errOut)
	}
}

func TestGateCheckNamesEachProblem(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		edit  func(files map[string]string)
		wants []string
	}{
		{"not TOML", func(f map[string]string) { f["engine.toml"] = "[[gate.report]\n" }, []string{"engine gate check: engine.toml: not valid TOML"}},
		{"no report declared", func(f map[string]string) { f["engine.toml"] = "" }, []string{"engine gate check: engine.toml: declares no [[gate.report]]"}},
		{"unknown rule", func(f map[string]string) { f["engine.toml"] += "[gate.rules]\nwindow = 3\n" },
			[]string{`engine gate check: engine.toml [gate.rules]: unknown key "window"`}},
		{"bad report", func(f map[string]string) {
			f["engine.toml"] += "[[gate.report]]\nlane = \"lint\"\nkind = \"tests\"\nformat = \"tap\"\npath = \"x\"\n"
		},
			[]string{`engine gate check: engine.toml [[gate.report]] 4: format "tap" is not one of go-test-json, junit-xml for kind tests`}},
		{"missing report", func(f map[string]string) { delete(f, ".test-ai-results/cover.out") },
			[]string{"engine gate check: .test-ai-results/cover.out (lane unit, coverage, go-cover): no such file or directory"}},
		{"unreadable report", func(f map[string]string) { f[".test-ai-results/go-test.jsonl"] = "ok example.com/m/a\n" },
			[]string{"engine gate check: .test-ai-results/go-test.jsonl (lane unit, tests, go-test-json): line 1: not a go test -json event"}},
		{"empty report", func(f map[string]string) { f[".test-ai-results/cover.out"] = "mode: set\n" },
			[]string{"engine gate check: .test-ai-results/cover.out (lane unit, coverage, go-cover): empty report"}},
		{"malformed JUnit XML", func(f map[string]string) {
			f["engine.toml"] += "[[gate.report]]\nlane = \"lint\"\nkind = \"tests\"\nformat = \"junit-xml\"\npath = \"junit.xml\"\n"
			f["junit.xml"] = "<testsuite name=\"s\"><testcase name=\"c\">\n"
		}, []string{"engine gate check: junit.xml (lane lint, tests, junit-xml): not JUnit XML: XML syntax error on line 3: unexpected EOF"}},
		{"no gate run", func(f map[string]string) { delete(f, ".test-ai-results/summary.md") },
			[]string{"engine gate check: no gate run to read: .test-ai-results/summary.md: no such file or directory"}},
		{"two problems", func(f map[string]string) {
			delete(f, ".test-ai-results/cover.out")
			f["engine.toml"] += "[gate.rules]\nhistory_runs = 0\n"
		}, []string{`engine.toml [gate.rules]: "history_runs" must be above 0`, "cover.out (lane unit, coverage, go-cover): no such file", "engine gate check: 2 problem(s)"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			files := adoptedRepo()
			tt.edit(files)
			code, out, errOut := runGate(t, gateRepo(t, files), "check")
			if code != 1 || strings.Contains(out, "engine.toml: ok") {
				t.Errorf("exit %d, stdout %q", code, out)
			}
			for _, want := range tt.wants {
				if !strings.Contains(errOut, want) {
					t.Errorf("stderr lacks %q:\n%s", want, errOut)
				}
			}
		})
	}
}

func TestGateUsage(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{nil, {"record", "extra"}, {"check", "extra"}} {
		if code, _, errOut := runGate(t, t.TempDir(), args...); code != 2 || errOut != "usage: engine gate record [--capture <id>]\n       engine gate check\n       engine gate runs <repo> [--json] [--limit <n>]\n" {
			t.Errorf("%v: exit %d: %q", args, code, errOut)
		}
	}
	if code, _, errOut := runGate(t, t.TempDir(), "check"); code != 1 || !strings.Contains(errOut, "is not inside a repository") {
		t.Errorf("outside a repository: exit %d: %q", code, errOut)
	}
}
