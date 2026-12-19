package gatewrite

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/gate"
)

func ptr[T any](v T) *T { return &v }

const validConfig = `# What engine reads from this repo for gate records.
[[gate.report]]
lane = "unit"
kind = "tests"
format = "go-test-json"
path = ".test-ai-results/go-test.jsonl"

[[gate.report]]
lane = "unit"
kind = "coverage"
format = "go-cover"
path = ".test-ai-results/cover-*.out"

[gate.rules]
drift_percent = 20
history_runs = 20
load_per_cpu_ceiling = 1.5
peak_multiple = 2
lanes = ["unit", "lint"]
`

func TestParseConfig(t *testing.T) {
	t.Parallel()
	cfg, problems := ParseConfig(validConfig)
	if len(problems) > 0 {
		t.Fatalf("problems %v", problems)
	}
	want := Config{
		Reports: []Report{{"unit", KindTests, FormatGoTestJSON, ".test-ai-results/go-test.jsonl"},
			{"unit", KindCoverage, FormatGoCover, ".test-ai-results/cover-*.out"}},
		Rules: gate.Rules{DriftPercent: ptr(20.0), HistoryRuns: ptr(20), LoadPerCPUCeiling: ptr(1.5), PeakMultiple: ptr(2.0), Lanes: []string{"unit", "lint"}},
	}
	if !reflect.DeepEqual(cfg, want) {
		t.Errorf("config %+v\nwant %+v", cfg, want)
	}
	inline := "[gate]\nreport = [{lane = \"unit\", kind = \"tests\", format = \"go-test-json\", path = \"r.jsonl\"}]\n"
	if cfg, problems := ParseConfig(inline); len(problems) > 0 || !reflect.DeepEqual(cfg.Reports, []Report{{"unit", KindTests, FormatGoTestJSON, "r.jsonl"}}) {
		t.Errorf("an inline array of tables: %+v %v", cfg, problems)
	}
	if cfg, problems := ParseConfig(""); len(problems) > 0 || len(cfg.Reports) > 0 {
		t.Errorf("an empty file: %+v %v", cfg, problems)
	}
}

// report is one [[gate.report]] table with the given lines in place of
// the valid ones they name.
func report(edits ...string) string {
	fields := map[string]string{"lane": `"unit"`, "kind": `"tests"`, "format": `"go-test-json"`, "path": `"r.jsonl"`}
	extra := ""
	for _, e := range edits {
		k, v, _ := strings.Cut(e, " = ")
		if _, ok := fields[k]; ok {
			fields[k] = v
		} else {
			extra += e + "\n"
		}
	}
	out := "[[gate.report]]\n"
	for _, k := range []string{"lane", "kind", "format", "path"} {
		if fields[k] != "-" {
			out += k + " = " + fields[k] + "\n"
		}
	}
	return out + extra
}

func TestParseConfigProblems(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, src, where, what string
		ignored                bool
	}{
		{"not TOML", "[[gate.report]\n", "engine.toml", "not valid TOML", false},
		{"unknown table", "[build]\nx = 1\n", "engine.toml", `unknown key "build" (want gate)`, false},
		{"gate not a table", "gate = 1\n", "engine.toml", `"gate" must be a table`, false},
		{"unknown gate key", "[gate]\nreports = 1\n", "engine.toml [gate]", `unknown key "reports" (want report, rules)`, false},
		{"report not tables", "[gate]\nreport = 1\n", "engine.toml [gate]", `"report" must be an array of tables`, false},
		{"report a list of numbers", "[gate]\nreport = [1]\n", "engine.toml [gate]", `"report" must be an array of tables`, false},
		{"rules not a table", "[gate]\nrules = 1\n", "engine.toml [gate]", `"rules" must be a table`, false},
		{"no lane", report("lane = -"), "engine.toml [[gate.report]] 1", `"lane" must be a non-empty string`, false},
		{"empty kind", report(`kind = ""`), "engine.toml [[gate.report]] 1", `"kind" must be a non-empty string`, false},
		{"path a number", report("path = 3"), "engine.toml [[gate.report]] 1", `"path" must be a non-empty string`, false},
		{"unknown report key", report(`suite = "x"`), "engine.toml [[gate.report]] 1", `unknown key "suite"`, false},
		{"bad kind", report(`kind = "timings"`), "engine.toml [[gate.report]] 1", `kind "timings" is not one of tests, coverage`, false},
		{"bad format", report(`format = "tap"`), "engine.toml [[gate.report]] 1", `format "tap" is not one of go-test-json, junit-xml for kind tests`, false},
		{"format of the other kind", report(`format = "lcov"`), "engine.toml [[gate.report]] 1", `format "lcov" is not one of go-test-json, junit-xml`, false},
		{"absolute path", report(`path = "/tmp/r.jsonl"`), "engine.toml [[gate.report]] 1", "must be relative to the repo root", false},
		{"escaping path", report(`path = "../r.jsonl"`), "engine.toml [[gate.report]] 1", "stay inside it", false},
		{"two stars", report(`path = "r-*-*.jsonl"`), "engine.toml [[gate.report]] 1", "may hold one *, in its file name", false},
		{"star in a directory", report(`path = "out-*/r.jsonl"`), "engine.toml [[gate.report]] 1", "may hold one *, in its file name", false},
		{"glob characters", report(`path = "r?.jsonl"`), "engine.toml [[gate.report]] 1", "may not hold ?, [ or \\", false},
		{"repeated lane and kind", report() + report(`path = "s.jsonl"`), "engine.toml [[gate.report]] 2", `lane "unit" already has a tests report (report 1)`, false},
		{"unknown rule", "[gate.rules]\nstraggler_seconds = 5\n", "engine.toml [gate.rules]", `unknown key "straggler_seconds"`, true},
		{"drift a string", "[gate.rules]\ndrift_percent = \"20\"\n", "engine.toml [gate.rules]", `"drift_percent" must be a number`, false},
		{"history a fraction", "[gate.rules]\nhistory_runs = 2.5\n", "engine.toml [gate.rules]", `"history_runs" must be a whole number`, false},
		{"history zero", "[gate.rules]\nhistory_runs = 0\n", "engine.toml [gate.rules]", `"history_runs" must be above 0`, false},
		{"negative peak", "[gate.rules]\npeak_multiple = -2\n", "engine.toml [gate.rules]", `"peak_multiple" must be a finite number above 0`, false},
		{"drift not a number", "[gate.rules]\ndrift_percent = nan\n", "engine.toml [gate.rules]", `"drift_percent" must be a finite number above 0`, false},
		{"infinite peak", "[gate.rules]\npeak_multiple = inf\n", "engine.toml [gate.rules]", `"peak_multiple" must be a finite number above 0`, false},
		{"lanes a string", "[gate.rules]\nlanes = \"unit\"\n", "engine.toml [gate.rules]", `"lanes" must be a list of lane names`, false},
		{"lanes of numbers", "[gate.rules]\nlanes = [1]\n", "engine.toml [gate.rules]", `"lanes" must be a list of lane names`, false},
		{"an empty lane", "[gate.rules]\nlanes = [\"\"]\n", "engine.toml [gate.rules]", `"lanes" holds an empty lane name`, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			_, problems := ParseConfig(tt.src)
			if len(problems) != 1 {
				t.Fatalf("problems %v, want one", problems)
			}
			p := problems[0]
			if p.Where != tt.where || !strings.Contains(p.What, tt.what) || p.Ignored != tt.ignored {
				t.Errorf("got %+v, want %q: %q (ignored %v)", p, tt.where, tt.what, tt.ignored)
			}
		})
	}
}

func TestParseConfigKeepsWhatIsValid(t *testing.T) {
	t.Parallel()
	cfg, problems := ParseConfig(report(`kind = "x"`) + report(`lane = "lint"`) + "[gate.rules]\nmystery = 1\ndrift_percent = 10\n")
	if len(problems) != 2 || len(cfg.Reports) != 1 || cfg.Reports[0].Lane != "lint" || cfg.Rules.DriftPercent == nil {
		t.Errorf("config %+v, problems %v", cfg, problems)
	}
	if got := problems[1].String(); got != `engine.toml [gate.rules]: unknown key "mystery" (want drift_percent, history_runs, load_per_cpu_ceiling, peak_multiple, lanes)` {
		t.Errorf("problem %q", got)
	}
}

func TestLoadConfig(t *testing.T) {
	t.Parallel()
	if _, problems, found := LoadConfig(t.TempDir()); found || problems != nil {
		t.Errorf("no engine.toml: found %v, problems %v", found, problems)
	}
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, ConfigFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, problems, found := LoadConfig(dir); !found || len(problems) != 1 || !strings.Contains(problems[0].What, "unreadable") {
		t.Errorf("unreadable engine.toml: found %v, problems %v", found, problems)
	}
}
