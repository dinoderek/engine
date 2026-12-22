package gatewrite

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/dinoderek/engine/internal/gate"
)

// Built is a record built from a worktree, with what was wrong with its
// engine.toml. Configured is false when the worktree has no engine.toml.
type Built struct {
	Record     gate.Record
	Problems   []Problem
	Configured bool
}

// Build builds the record of the last gate run in the worktree at root:
// the run's start, lanes, seconds and result from its summary.md, as
// gate.Summary.Resolve settles them, and the rows of the
// reports engine.toml declares for those lanes. facts gives what the
// caller knows of the run (its ID, repo, host, commit, load, writer); Build
// sets the rest. A lane with no report, or whose report is missing or
// unreadable, stays at level lane, and the run row says which report and
// why. It fails only when there is no summary to build from.
func Build(root string, facts gate.Run) (Built, error) {
	summary, err := ReadSummary(root)
	if err != nil {
		return Built{}, err
	}
	return build(root, facts, summary, nil)
}

func build(root string, facts gate.Run, summary gate.Summary, capture *Capture) (Built, error) {
	// ReadSummary refuses every summary Resolve refuses.
	resolved, _ := summary.Resolve()
	cfg, problems, configured := LoadConfig(root)
	trim := trimmer(modulePath(root))
	run := facts
	run.Started, run.Seconds, run.Result, run.Rules, run.Unread = summary.Started, resolved.Seconds, resolved.Result, cfg.Rules, nil
	capture.expect(run.Run, resolved.Lanes, cfg, problems)
	rec := gate.Record{}
	names := make([]string, 0, len(resolved.Lanes))
	for _, l := range resolved.Lanes {
		lane := gate.Lane{Name: l.Lane, Seconds: l.Seconds, Result: gate.Pass}
		if !l.Passed {
			lane.Result = gate.Fail
		}
		var tests, coverage int
		for _, r := range cfg.Reports {
			if r.Lane != l.Lane {
				continue
			}
			got, err := capture.readReport(root, r, trim)
			if err != nil {
				run.Unread = append(run.Unread, gate.Unread{Lane: r.Lane, Path: r.Path, Reason: err.Error()})
				continue
			}
			rec.Packages, rec.Tests, rec.Coverage = append(rec.Packages, got.packages...), append(rec.Tests, got.tests...), append(rec.Coverage, got.coverage...)
			tests, coverage = tests+len(got.tests), coverage+len(got.coverage)
		}
		lane.Level = gate.LevelOf(tests, coverage)
		rec.Lanes = append(rec.Lanes, lane)
		names = append(names, l.Lane)
	}
	run.Lanes = gate.LaneSet(names)
	rec.Run = run
	if err := gate.Validate(rec); err != nil {
		return Built{}, fmt.Errorf("the built record is invalid: %w", err)
	}
	return Built{Record: rec, Problems: problems, Configured: configured}, nil
}

// ReadSummary reads and parses the worktree's last gate run summary.
func ReadSummary(root string) (gate.Summary, error) {
	rel := filepath.Join(gate.ResultsDir, gate.SummaryFile)
	data, err := os.ReadFile(filepath.Join(root, rel))
	if err != nil {
		return gate.Summary{}, fmt.Errorf("no gate run to read: %s: %w", rel, unwrapPath(err))
	}
	s, err := gate.ParseSummary(string(data))
	if err != nil {
		return gate.Summary{}, fmt.Errorf("%s: %w", rel, err)
	}
	return s, nil
}

// readReport reads the declared report r under root, every file its path
// matches as one report, and returns its rows. The error says why it gave
// none: no file, unreadable, malformed, or empty. trim shortens Go import
// paths; an lcov source path is made relative to root instead.
func readReport(root string, r Report, trim func(string) string) (rows, error) {
	return (*Capture)(nil).readReport(root, r, trim)
}

func (c *Capture) readReport(root string, r Report, trim func(string) string) (rows, error) {
	read, ok := map[string]func(io.Reader, string, func(string) string) (rows, error){
		FormatGoTestJSON: readGoTestJSON, FormatGoCover: readGoCover,
		FormatJUnitXML: readJUnitXML, FormatLCOV: readLCOV}[r.Format]
	if !ok {
		return rows{}, fmt.Errorf("format %q is not read", r.Format)
	}
	if r.Format == FormatLCOV {
		trim = underRoot(root)
	}
	dir, err := os.OpenRoot(root)
	if err != nil {
		return rows{}, unwrapPath(err)
	}
	defer func() { _ = dir.Close() }()
	paths, err := matches(dir, r.Path)
	if err != nil {
		return rows{}, err
	}
	if c != nil {
		c.matches[r.Path] = paths
	}
	readers := make([]io.Reader, 0, 2*len(paths))
	for _, p := range paths {
		// A file a wildcard matched is named; the report's own path is
		// named already.
		named := func(err error) error {
			if p == r.Path {
				return err
			}
			return fmt.Errorf("%s: %w", p, err)
		}
		if c != nil {
			if err := c.watch(dir, p); err != nil {
				return rows{}, err
			}
		}
		f, err := dir.Open(p)
		if err != nil {
			return rows{}, named(unwrapPath(err))
		}
		defer func() { _ = f.Close() }()
		info, err := f.Stat()
		if err != nil || !info.Mode().IsRegular() || (c != nil && !sameInput(info, c.files[p])) {
			return rows{}, named(errors.New("not a regular file"))
		}
		readers = append(readers, f, strings.NewReader("\n"))
	}
	in := io.MultiReader(readers...)
	if r.Format == FormatJUnitXML {
		return readJUnit(in, r.Lane, c.report(dir, r.Lane, paths))
	}
	return read(in, r.Lane, trim)
}

// matches are the files the report path names, inside root: the path
// itself, or with a * in its file name every matching file, sorted.
func matches(root *os.Root, path string) ([]string, error) {
	if !strings.Contains(path, "*") {
		return []string{path}, nil
	}
	dir, pattern := filepath.Split(path)
	d, err := root.Open(filepath.Clean("./" + dir))
	if err != nil {
		return nil, fmt.Errorf("no file matches: %w", unwrapPath(err))
	}
	defer func() { _ = d.Close() }()
	entries, err := d.ReadDir(-1)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", dir, unwrapPath(err))
	}
	prefix, suffix, _ := strings.Cut(pattern, "*")
	var out []string
	for _, e := range entries {
		if name := e.Name(); strings.HasPrefix(name, prefix) && strings.HasSuffix(name[len(prefix):], suffix) {
			out = append(out, filepath.Join(dir, name))
		}
	}
	if len(out) == 0 {
		return nil, errors.New("no file matches")
	}
	slices.Sort(out)
	return out, nil
}

// unwrapPath drops a path error's operation and path, which the caller
// names already.
func unwrapPath(err error) error {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return pe.Err
	}
	return err
}

// underRoot shortens an absolute path under root, as written or with its
// symlinks resolved, to the part below root.
func underRoot(root string) func(string) string {
	roots := []string{filepath.Clean(root)}
	if real, err := filepath.EvalSymlinks(root); err == nil && real != roots[0] {
		roots = append(roots, real)
	}
	return func(p string) string {
		for _, r := range roots {
			if rest, ok := strings.CutPrefix(p, r+string(filepath.Separator)); ok {
				return rest
			}
		}
		return p
	}
}

var moduleLine = regexp.MustCompile(`(?m)^module\s+(\S+)`)

// modulePath is the module go.mod at root declares, or "" with none.
func modulePath(root string) string {
	data, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		return ""
	}
	if m := moduleLine.FindSubmatch(data); m != nil {
		return strings.Trim(string(m[1]), `"`)
	}
	return ""
}
