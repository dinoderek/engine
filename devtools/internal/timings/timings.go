// Package timings records how long each ./dev test run took, lane by lane and
// test by test, with the host's load alongside, and analyses that history:
// which runs were contended, which measurements straggled, and what drifted
// from the host's baseline.
package timings

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Row kinds. Every row carries its run's id.
const (
	KindRun     = "run"     // one ./dev test invocation
	KindLane    = "lane"    // one lane of it
	KindPackage = "package" // one Go test package
	KindTest    = "test"    // one Go test or subtest
	KindSample  = "sample"  // one load sample taken during the run
)

// TestsFile is the file, in the results directory, where a lane that runs the
// Go tests leaves its package and test rows for the run to pick up.
const TestsFile = "go-test-timings.jsonl"

// RunFile is the file, in the results directory, holding the last run's rows.
const RunFile = "timings.jsonl"

// Row is one JSON line. Fields a kind does not use stay empty.
type Row struct {
	Kind string    `json:"kind"`
	Run  string    `json:"run"`
	Time time.Time `json:"time"`

	// lane, package and test rows; the run row's Seconds is its wall time
	Name       string  `json:"name,omitempty"` // lane, package, or "package Test/sub"
	Seconds    float64 `json:"seconds,omitempty"`
	CPUSeconds float64 `json:"cpu_seconds,omitempty"`
	Result     string  `json:"result,omitempty"` // pass, fail or skip

	// run rows
	Host   string `json:"host,omitempty"`
	OS     string `json:"os,omitempty"`
	CPUs   int    `json:"cpus,omitempty"`
	Commit string `json:"commit,omitempty"`
	Branch string `json:"branch,omitempty"`
	Dirty  bool   `json:"dirty,omitempty"`
	Set    string `json:"set,omitempty"`   // full, named, for or diff
	Lanes  string `json:"lanes,omitempty"` // the lanes run, sorted, comma-separated
	// Packages are the packages a narrowed run tested, space-separated;
	// empty when its lanes ran every package.
	Packages string `json:"packages,omitempty"`

	// sample rows
	Baseline  bool     `json:"baseline,omitempty"` // taken before the first lane started
	Load1     float64  `json:"load1,omitempty"`
	OtherRuns int      `json:"other_runs,omitempty"`
	Top       []string `json:"top,omitempty"` // busiest processes, when load was high
}

// DefaultDir is where a host keeps its history: under $XDG_DATA_HOME, else
// ~/.local/share.
func DefaultDir(getenv func(string) string) (string, error) {
	if d := getenv("XDG_DATA_HOME"); d != "" {
		return filepath.Join(d, "engine", "gate-timings"), nil
	}
	home := getenv("HOME")
	if home == "" {
		return "", fmt.Errorf("neither XDG_DATA_HOME nor HOME is set")
	}
	return filepath.Join(home, ".local", "share", "engine", "gate-timings"), nil
}

// Encode renders rows as JSON lines.
func Encode(rows []Row) []byte {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	for _, r := range rows {
		_ = enc.Encode(r) // a Row always encodes
	}
	return b.Bytes()
}

// Decode parses JSON lines, skipping blank ones.
func Decode(data []byte, source string) ([]Row, error) {
	var rows []Row
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var r Row
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			return nil, fmt.Errorf("%s:%d: %w", source, n, err)
		}
		rows = append(rows, r)
	}
	return rows, sc.Err()
}

// MaxRuns is how many of the newest runs LoadRuns reads: far more than any
// baseline needs, and a bound on what a report reads however history grows.
const MaxRuns = 300

// Write stores one run's rows as their own file, <yyyy-mm>/<run id>.jsonl
// under dir, written whole and then renamed into place.
func Write(dir string, rows []Row) error {
	if len(rows) == 0 {
		return nil
	}
	if rows[0].Run == "" {
		return errors.New("rows have no run id")
	}
	month := filepath.Join(dir, rows[0].Time.UTC().Format("2006-01"))
	if err := os.MkdirAll(month, 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(month, ".run-*")
	if err != nil {
		return err
	}
	_, werr := f.Write(Encode(rows))
	if err := errors.Join(werr, f.Chmod(0o644), f.Close()); err != nil {
		_ = os.Remove(f.Name())
		return err
	}
	return os.Rename(f.Name(), filepath.Join(month, rows[0].Run+".jsonl"))
}

// runFiles lists dir's run files, oldest first: run ids start with their
// UTC start time.
func runFiles(dir string) ([]string, error) {
	files, err := filepath.Glob(filepath.Join(dir, "*", "*.jsonl"))
	sort.Slice(files, func(i, j int) bool { return filepath.Base(files[i]) < filepath.Base(files[j]) })
	return files, err
}

// LoadRuns reads the newest MaxRuns runs in dir, a line at a time, and
// classifies them. A missing dir is empty history. A line that does not
// parse is skipped and named in the returned warnings.
func LoadRuns(dir string, rules Rules) ([]*Run, []string, error) {
	files, err := runFiles(dir)
	if err != nil {
		return nil, nil, err
	}
	var runs []*Run
	var warnings []string
	for _, f := range files[max(0, len(files)-MaxRuns):] {
		rows, w, err := loadFile(f)
		if err != nil {
			return nil, nil, err
		}
		warnings = append(warnings, w...)
		runs = append(runs, group(rows)...)
	}
	return classify(runs, rules), warnings, nil
}

func loadFile(name string) ([]Row, []string, error) {
	f, err := os.Open(name)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = f.Close() }()
	var rows []Row
	var warnings []string
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for n := 1; sc.Scan(); n++ {
		r, err := Decode(sc.Bytes(), fmt.Sprintf("%s:%d", name, n))
		if err != nil {
			warnings = append(warnings, "skipped "+err.Error())
		}
		rows = append(rows, r...)
	}
	return rows, warnings, sc.Err()
}
