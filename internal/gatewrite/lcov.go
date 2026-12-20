package gatewrite

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/dinoderek/engine/internal/gate"
)

// measure is one unit of an lcov source file: the found and hit counts
// its records state (LF and LH, or BRF and BRH), and the lines or branches
// they list, each hit when any record ran it.
type measure struct {
	stated     bool
	found, hit int
	listed     map[string]bool
}

func (m *measure) state(found, hit int) {
	m.stated = true
	m.found, m.hit = max(m.found, found), max(m.hit, hit)
}

func (m *measure) list(key string, ran bool) {
	if m.listed == nil {
		m.listed = map[string]bool{}
	}
	m.listed[key] = m.listed[key] || ran
}

// tally is the file's count in this unit. One record's stated counts are
// used as written; a file several records name is counted from the lines
// or branches they list, so that what they share counts once. ok is false
// when no record gives the unit.
func (m *measure) tally(records int) (tally, bool) {
	if len(m.listed) > 0 && (records > 1 || !m.stated) {
		var t tally
		for _, ran := range m.listed {
			t.add(block{stmts: 1, covered: ran})
		}
		return t, true
	}
	return tally{covered: m.hit, total: m.found}, m.stated
}

// lcovFile is every record of one source file.
type lcovFile struct {
	records         int
	lines, branches measure
}

// lcovRecord is the record being read: its source file and what it states.
type lcovRecord struct {
	path string
	lcovFile
}

// readLCOV reads lcov tracefiles: coverage rows in lines for the total,
// each directory (as a package) and each source file, from LF and LH, and
// the same three scopes in branches where BRF and BRH are present. A file
// named by several records, in one tracefile or several, counts each line
// and branch once, hit when any record ran it. trim shortens source paths.
func readLCOV(in io.Reader, lane string, trim func(string) string) (rows, error) {
	files := map[string]*lcovFile{}
	var cur *lcovRecord
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for n := 1; sc.Scan(); n++ {
		next, err := lcovLine(cur, strings.TrimSpace(sc.Text()), trim)
		if err != nil {
			return rows{}, fmt.Errorf("line %d: %w", n, err)
		}
		if cur != nil && next == nil {
			if err := merge(files, cur); err != nil {
				return rows{}, fmt.Errorf("line %d: %w", n, err)
			}
		}
		cur = next
	}
	if err := sc.Err(); err != nil {
		return rows{}, err
	}
	if cur != nil {
		return rows{}, fmt.Errorf("the record of %s has no end_of_record", cur.path)
	}
	out := rows{coverage: append(lcovRows(lane, gate.UnitLines, files, func(f *lcovFile) *measure { return &f.lines }),
		lcovRows(lane, gate.UnitBranches, files, func(f *lcovFile) *measure { return &f.branches })...)}
	if out.empty() {
		return rows{}, errEmpty
	}
	return out, nil
}

// lcovLine reads one line into the open record cur and returns the record
// open after it: a new one at SF, none after end_of_record.
func lcovLine(cur *lcovRecord, line string, trim func(string) string) (*lcovRecord, error) {
	if line == "" {
		return cur, nil
	}
	if line == "end_of_record" {
		if cur == nil {
			return nil, errors.New("end_of_record outside a record")
		}
		return nil, nil
	}
	key, value, ok := strings.Cut(line, ":")
	if !ok {
		return nil, errors.New("not an lcov line")
	}
	switch {
	case key == "TN" || key == "VER":
		return cur, nil
	case key == "SF" && cur != nil:
		return nil, fmt.Errorf("SF before the record of %s ends", cur.path)
	case key == "SF":
		if strings.TrimSpace(value) == "" {
			return nil, errors.New("SF names no file")
		}
		return &lcovRecord{path: lcovPath(value, trim)}, nil
	case cur == nil:
		return nil, fmt.Errorf("%s outside a record", key)
	}
	return cur, cur.add(key, value)
}

// add reads one of the record's DA, BRDA, LF, LH, BRF or BRH lines; other
// keys, such as the function counts, are not used.
func (r *lcovRecord) add(key, value string) error {
	switch key {
	case "DA":
		f := strings.Split(value, ",")
		if len(f) < 2 || !wholeNumber(f[0]) || !wholeNumber(f[1]) {
			return errors.New("DA is not <line>,<count>")
		}
		r.lines.list(f[0], ran(f[1]))
	case "BRDA":
		f := strings.Split(value, ",")
		if len(f) != 4 || !wholeNumber(f[0]) || !validBranchCount(f[3]) {
			return errors.New("BRDA is not <line>,<block>,<branch>,<taken>")
		}
		r.branches.list(strings.Join(f[:3], ","), ran(f[3]))
	case "LF", "LH", "BRF", "BRH":
		n, err := strconv.Atoi(value)
		if err != nil || n < 0 {
			return fmt.Errorf("%s is not a count", key)
		}
		r.stated(key, n)
	}
	return nil
}

// stated sets one of the record's found or hit counts.
func (r *lcovRecord) stated(key string, n int) {
	m, found := &r.lines, key == "LF"
	if key == "BRF" || key == "BRH" {
		m, found = &r.branches, key == "BRF"
	}
	m.stated = true
	if found {
		m.found = n
	} else {
		m.hit = n
	}
}

// wholeNumber reports whether s is a whole number of at least 0.
func wholeNumber(s string) bool {
	n, err := strconv.ParseInt(s, 10, 64)
	return err == nil && n >= 0
}

// validBranchCount accepts negative counts emitted by V8. They count as misses.
func validBranchCount(s string) bool {
	_, err := strconv.ParseInt(s, 10, 64)
	return s == "-" || err == nil
}

// ran reports whether an execution count, or a branch's taken count
// ("-" when its line never ran), is above 0.
func ran(s string) bool {
	n, err := strconv.ParseInt(s, 10, 64)
	return err == nil && n > 0
}

// merge adds a finished record to the file it names.
func merge(files map[string]*lcovFile, r *lcovRecord) error {
	for _, u := range []struct {
		name       string
		m          measure
		found, hit string
	}{{"lines", r.lines, "LF", "LH"}, {"branches", r.branches, "BRF", "BRH"}} {
		if u.m.hit > u.m.found {
			return fmt.Errorf("the record of %s hits more %s than it found: %s %d, %s %d", r.path, u.name, u.hit, u.m.hit, u.found, u.m.found)
		}
	}
	f := files[r.path]
	if f == nil {
		f = &lcovFile{}
		files[r.path] = f
	}
	f.records++
	for _, u := range []struct{ into, from *measure }{{&f.lines, &r.lines}, {&f.branches, &r.branches}} {
		if u.from.stated {
			u.into.state(u.from.found, u.from.hit)
		}
		for key, ran := range u.from.listed {
			u.into.list(key, ran)
		}
	}
	return nil
}

// lcovRows are one unit's rows: total, per directory and per file, from
// the files that give the unit. None when no file gives it.
func lcovRows(lane, unit string, files map[string]*lcovFile, of func(*lcovFile) *measure) []gate.Coverage {
	byFile := map[string]tally{}
	for name, f := range files {
		if t, ok := of(f).tally(f.records); ok {
			byFile[name] = t
		}
	}
	if len(byFile) == 0 {
		return nil
	}
	return scopedRows(lane, unit, byFile)
}

// lcovPath is a source path as a row names it: relative to the repo root
// when under it, cleaned, with forward slashes.
func lcovPath(p string, trim func(string) string) string {
	return path.Clean(filepath.ToSlash(trim(strings.TrimSpace(p))))
}
