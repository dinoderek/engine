// Package gatewrite builds gate records on a host: it reads a repo's
// engine.toml, the reports its test tools write, and the gate run's
// summary.md, and turns them into a record.
package gatewrite

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/dinoderek/engine/internal/gate"
)

// ConfigFile is the file at a repo's root that declares its reports.
const ConfigFile = "engine.toml"

// Report kinds and formats engine.toml may declare.
const (
	KindTests    = "tests"
	KindCoverage = "coverage"

	FormatGoTestJSON = "go-test-json"
	FormatJUnitXML   = "junit-xml"
	FormatGoCover    = "go-cover"
	FormatLCOV       = "lcov"
)

// formatsOf are the formats each kind of report may have.
var formatsOf = map[string][]string{
	KindTests:    {FormatGoTestJSON, FormatJUnitXML},
	KindCoverage: {FormatGoCover, FormatLCOV},
}

// Config is what a repo's engine.toml declares: its reports, and the
// judging rules it overrides.
type Config struct {
	Reports []Report
	Rules   gate.Rules
}

// Report is one declared report: the lane that writes it, its kind and
// format, and its path from the repo root, with at most one * in its file
// name.
type Report struct {
	Lane, Kind, Format, Path string
}

// Problem is one thing wrong with engine.toml: where, and what. Ignored
// marks a problem recording can pass over with a warning: an unknown rule,
// whose value is dropped.
type Problem struct {
	Where, What string
	Ignored     bool
}

func (p Problem) String() string { return p.Where + ": " + p.What }

// LoadConfig reads root's engine.toml. found is false when there is none;
// every problem is listed, and the config holds what was valid.
func LoadConfig(root string) (cfg Config, problems []Problem, found bool) {
	data, err := os.ReadFile(filepath.Join(root, ConfigFile))
	if errors.Is(err, fs.ErrNotExist) {
		return Config{}, nil, false
	}
	if err != nil {
		return Config{}, []Problem{{Where: ConfigFile, What: "unreadable: " + err.Error()}}, true
	}
	cfg, problems = ParseConfig(string(data))
	return cfg, problems, true
}

// ParseConfig parses engine.toml's text. It lists every problem; the config
// holds the reports and rules that were valid.
func ParseConfig(src string) (Config, []Problem) {
	var raw map[string]any
	if _, err := toml.Decode(src, &raw); err != nil {
		return Config{}, []Problem{{Where: ConfigFile, What: "not valid TOML: " + err.Error()}}
	}
	p := &parser{}
	p.unknown(ConfigFile, raw, false, "gate")
	gateTable, ok := p.table(ConfigFile, raw, "gate")
	if !ok {
		return Config{}, p.problems
	}
	p.unknown(ConfigFile+" [gate]", gateTable, false, "report", "rules")
	var cfg Config
	cfg.Reports = p.reports(gateTable["report"])
	if rules, ok := p.table(ConfigFile+" [gate]", gateTable, "rules"); ok {
		cfg.Rules = p.rules(rules)
	}
	return cfg, p.problems
}

// parser collects problems while it walks the decoded file.
type parser struct{ problems []Problem }

func (p *parser) add(where, what string, ignored bool) {
	p.problems = append(p.problems, Problem{Where: where, What: what, Ignored: ignored})
}

// unknown adds a problem for each key of t outside known.
func (p *parser) unknown(where string, t map[string]any, ignored bool, known ...string) {
	keys := make([]string, 0, len(t))
	for k := range t {
		if !slices.Contains(known, k) {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		p.add(where, fmt.Sprintf("unknown key %q (want %s)", k, strings.Join(known, ", ")), ignored)
	}
}

// table is t[key] as a table: absent is not a problem, another type is.
func (p *parser) table(where string, t map[string]any, key string) (map[string]any, bool) {
	v, ok := t[key]
	if !ok {
		return nil, false
	}
	m, ok := v.(map[string]any)
	if !ok {
		p.add(where, fmt.Sprintf("%q must be a table", key), false)
	}
	return m, ok
}

func (p *parser) reports(v any) []Report {
	if v == nil {
		return nil
	}
	tables, ok := reportTables(v)
	if !ok {
		p.add(ConfigFile+" [gate]", `"report" must be an array of tables: [[gate.report]]`, false)
		return nil
	}
	var out []Report
	seen := map[[2]string]int{}
	for i, t := range tables {
		where := fmt.Sprintf("%s [[gate.report]] %d", ConfigFile, i+1)
		r, ok := p.report(where, t)
		if !ok {
			continue
		}
		key := [2]string{r.Lane, r.Kind}
		if first, dup := seen[key]; dup {
			p.add(where, fmt.Sprintf("lane %q already has a %s report (report %d)", r.Lane, r.Kind, first), false)
			continue
		}
		seen[key] = i + 1
		out = append(out, r)
	}
	return out
}

// reportTables is v as a list of tables: [[gate.report]] decodes to one,
// and an inline array of inline tables to a list of values.
func reportTables(v any) ([]map[string]any, bool) {
	switch v := v.(type) {
	case []map[string]any:
		return v, true
	case []any:
		out := make([]map[string]any, 0, len(v))
		for _, it := range v {
			t, ok := it.(map[string]any)
			if !ok {
				return nil, false
			}
			out = append(out, t)
		}
		return out, true
	default:
		return nil, false
	}
}

func (p *parser) report(where string, t map[string]any) (Report, bool) {
	p.unknown(where, t, false, "lane", "kind", "format", "path")
	var r Report
	fields := []struct {
		key string
		v   *string
	}{{"lane", &r.Lane}, {"kind", &r.Kind}, {"format", &r.Format}, {"path", &r.Path}}
	ok := true
	for _, f := range fields {
		s, isString := t[f.key].(string)
		if !isString || strings.TrimSpace(s) == "" {
			p.add(where, fmt.Sprintf("%q must be a non-empty string", f.key), false)
			ok = false
			continue
		}
		*f.v = s
	}
	if !ok {
		return Report{}, false
	}
	if why := r.problem(); why != "" {
		p.add(where, why, false)
		return Report{}, false
	}
	return r, true
}

// problem is what is wrong with a report's kind, format or path, or "".
func (r Report) problem() string {
	formats, ok := formatsOf[r.Kind]
	if !ok {
		return fmt.Sprintf("kind %q is not one of %s, %s", r.Kind, KindTests, KindCoverage)
	}
	if !slices.Contains(formats, r.Format) {
		return fmt.Sprintf("format %q is not one of %s for kind %s", r.Format, strings.Join(formats, ", "), r.Kind)
	}
	return pathProblem(r.Path)
}

// pathProblem is what is wrong with a report path, or "": it must stay
// inside the repo, and only its file name may hold a *, at most once.
func pathProblem(path string) string {
	if filepath.IsAbs(path) || !filepath.IsLocal(path) {
		return fmt.Sprintf("path %q must be relative to the repo root and stay inside it", path)
	}
	if strings.ContainsAny(path, `?[\`) {
		return fmt.Sprintf("path %q may not hold ?, [ or \\", path)
	}
	if n := strings.Count(path, "*"); n > 1 || n == 1 && strings.Contains(filepath.Dir(path), "*") {
		return fmt.Sprintf("path %q may hold one *, in its file name", path)
	}
	return ""
}

func (p *parser) rules(t map[string]any) gate.Rules {
	where := ConfigFile + " [gate.rules]"
	p.unknown(where, t, true, "drift_percent", "history_runs", "load_per_cpu_ceiling", "peak_multiple", "lanes")
	var r gate.Rules
	for _, n := range []struct {
		key string
		dst **float64
	}{{"drift_percent", &r.DriftPercent}, {"load_per_cpu_ceiling", &r.LoadPerCPUCeiling}, {"peak_multiple", &r.PeakMultiple}} {
		key, dst := n.key, n.dst
		switch v := t[key].(type) {
		case nil:
		case int64:
			f := float64(v)
			*dst = &f
		case float64:
			*dst = &v
		default:
			p.add(where, fmt.Sprintf("%q must be a number", key), false)
		}
	}
	switch v := t["history_runs"].(type) {
	case nil:
	case int64:
		n := int(v)
		r.HistoryRuns = &n
	default:
		p.add(where, `"history_runs" must be a whole number`, false)
	}
	if v, ok := t["lanes"]; ok {
		r.Lanes = p.laneList(where, v)
	}
	if key, why := r.Problem(); why != "" {
		p.add(where, fmt.Sprintf("%q %s", key, why), false)
		return gate.Rules{}
	}
	return r
}

func (p *parser) laneList(where string, v any) []string {
	items, ok := v.([]any)
	if !ok {
		p.add(where, `"lanes" must be a list of lane names`, false)
		return nil
	}
	out := make([]string, 0, len(items))
	for _, it := range items {
		s, ok := it.(string)
		if !ok {
			p.add(where, `"lanes" must be a list of lane names`, false)
			return nil
		}
		out = append(out, s)
	}
	return out
}
