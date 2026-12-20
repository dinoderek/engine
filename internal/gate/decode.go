package gate

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// ErrUnknownFormat marks a record whose format this engine does not read.
var ErrUnknownFormat = errors.New("unknown record format")

// Error is an invalid record: the line (from 1) and the field it is in, and
// what is wrong. Field is empty when the problem is the row as a whole.
type Error struct {
	Line    int
	Field   string
	Problem string
	err     error
}

func (e *Error) Error() string {
	if e.Field == "" {
		return fmt.Sprintf("line %d: %s", e.Line, e.Problem)
	}
	return fmt.Sprintf("line %d: field %q: %s", e.Line, e.Field, e.Problem)
}

func (e *Error) Unwrap() error { return e.err }

// Decode reads and validates a record written by Encode. The first row must
// be the run row, of a format this engine reads; every invalid row is
// refused with its line and field.
func Decode(data []byte) (Record, error) {
	lines := bytes.Split(data, []byte("\n"))
	if n := len(lines); n > 0 && len(bytes.TrimSpace(lines[n-1])) == 0 {
		lines = lines[:n-1]
	}
	if len(lines) == 0 {
		return Record{}, &Error{Line: 1, Problem: "empty record: want a run row"}
	}
	d := decoder{lanes: map[string]int{}, seen: map[string]int{}}
	if err := d.head(lines[0]); err != nil {
		return Record{}, err
	}
	for i, line := range lines[1:] {
		if err := d.row(i+2, line); err != nil {
			return Record{}, err
		}
	}
	if err := d.cross(); err != nil {
		return Record{}, err
	}
	return d.rec, nil
}

// Validate checks a record as Decode would read it once encoded: a line
// number counts the encoded rows from the run row as 1.
func Validate(r Record) error {
	data, err := Encode(r)
	if err != nil {
		return err
	}
	_, err = Decode(data)
	return err
}

// decoder holds the rows read so far and the line of each, for the checks
// that span rows.
type decoder struct {
	rec   Record
	lanes map[string]int
	lines struct{ pkg, test, cov []int }
	seen  map[string]int
}

func (d *decoder) head(line []byte) error {
	var head struct {
		Kind   string `json:"kind"`
		Format *int   `json:"format"`
	}
	if err := json.Unmarshal(line, &head); err != nil {
		return jsonError(1, err)
	}
	switch {
	case head.Kind != KindRun:
		return &Error{Line: 1, Field: "kind", Problem: fmt.Sprintf("the first row is %q, want the run row", head.Kind)}
	case head.Format == nil:
		return &Error{Line: 1, Field: "format", Problem: "missing"}
	case *head.Format != Format:
		return &Error{Line: 1, Field: "format", Problem: fmt.Sprintf("format %d is not one this engine reads (%d)", *head.Format, Format), err: ErrUnknownFormat}
	}
	if err := strict(line, &d.rec.Run); err != nil {
		return jsonError(1, err)
	}
	return rowError(1, d.rec.Run.check())
}

func (d *decoder) row(n int, line []byte) error {
	var head struct {
		Kind string `json:"kind"`
	}
	if err := json.Unmarshal(line, &head); err != nil {
		return jsonError(n, err)
	}
	switch head.Kind {
	case KindLane:
		return d.lane(n, line)
	case KindPackage:
		return addRow(d, n, line, &d.rec.Packages, &d.lines.pkg)
	case KindTest:
		return addRow(d, n, line, &d.rec.Tests, &d.lines.test)
	case KindCoverage:
		return addRow(d, n, line, &d.rec.Coverage, &d.lines.cov)
	case KindRun:
		return &Error{Line: n, Field: "kind", Problem: "a second run row"}
	default:
		return &Error{Line: n, Field: "kind", Problem: fmt.Sprintf("%q is not a row kind", head.Kind)}
	}
}

// row is a package, test or coverage row: it checks itself, and its key
// is unique among the record's rows.
type row interface {
	check() problem
	key() string
}

// addRow decodes one package, test or coverage row strictly, checks it,
// refuses a repeat of an earlier row's key, and keeps it with its line.
func addRow[T row](d *decoder, n int, line []byte, rows *[]T, lines *[]int) error {
	var v T
	if err := strict(line, &v); err != nil {
		return jsonError(n, err)
	}
	if err := rowError(n, v.check()); err != nil {
		return err
	}
	if first, dup := d.seen[v.key()]; dup {
		return &Error{Line: n, Field: "name", Problem: fmt.Sprintf("the row repeats line %d", first)}
	}
	d.seen[v.key()] = n
	*rows, *lines = append(*rows, v), append(*lines, n)
	return nil
}

func (d *decoder) lane(n int, line []byte) error {
	var l Lane
	if err := strict(line, &l); err != nil {
		return jsonError(n, err)
	}
	if err := rowError(n, l.check()); err != nil {
		return err
	}
	if first, dup := d.lanes[l.Name]; dup {
		return &Error{Line: n, Field: "name", Problem: fmt.Sprintf("lane %q repeats line %d", l.Name, first)}
	}
	d.lanes[l.Name] = n
	d.rec.Lanes = append(d.rec.Lanes, l)
	return nil
}

// cross checks what spans rows: each row names a lane row, each lane's
// level matches its rows, the run's lane set names its lane rows, and the
// run lasts as long as each lane and fails when one does.
func (d *decoder) cross() error {
	tests, cov := map[string]int{}, map[string]int{}
	refs := []struct {
		lanes []string
		lines []int
		count map[string]int
	}{{lanesOf(d.rec.Packages, func(p Package) string { return p.Lane }), d.lines.pkg, nil},
		{lanesOf(d.rec.Tests, func(t Test) string { return t.Lane }), d.lines.test, tests},
		{lanesOf(d.rec.Coverage, func(c Coverage) string { return c.Lane }), d.lines.cov, cov}}
	for _, ref := range refs {
		for i, lane := range ref.lanes {
			if _, ok := d.lanes[lane]; !ok {
				return &Error{Line: ref.lines[i], Field: "lane", Problem: fmt.Sprintf("no lane row is named %q", lane)}
			}
			if ref.count != nil {
				ref.count[lane]++
			}
		}
	}
	names := make([]string, 0, len(d.rec.Lanes))
	for _, l := range d.rec.Lanes {
		if want := LevelOf(tests[l.Name], cov[l.Name]); l.Level != want {
			return &Error{Line: d.lanes[l.Name], Field: "level", Problem: fmt.Sprintf("%q, but the lane's rows make it %q", l.Level, want)}
		}
		names = append(names, l.Name)
	}
	if want := LaneSet(names); d.rec.Run.Lanes != want {
		return &Error{Line: 1, Field: "lanes", Problem: fmt.Sprintf("%q, but the lane rows are %q", d.rec.Run.Lanes, want)}
	}
	return d.outcome()
}

// outcome refuses a run shorter than one of its lanes, or passing with a
// failed lane.
func (d *decoder) outcome() error {
	for _, l := range d.rec.Lanes {
		switch {
		case l.Seconds > d.rec.Run.Seconds:
			return &Error{Line: 1, Field: "seconds", Problem: fmt.Sprintf("%g, shorter than lane %q's %g", d.rec.Run.Seconds, l.Name, l.Seconds)}
		case l.Result == Fail && d.rec.Run.Result == Pass:
			return &Error{Line: 1, Field: "result", Problem: fmt.Sprintf("pass, but lane %q failed", l.Name)}
		}
	}
	return nil
}

func lanesOf[T any](rows []T, lane func(T) string) []string {
	out := make([]string, len(rows))
	for i, r := range rows {
		out[i] = lane(r)
	}
	return out
}

// strict decodes one row, refusing a field the row type does not have.
func strict(line []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(line))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if dec.More() {
		return errors.New("more than one JSON value on the line")
	}
	return nil
}

// jsonError names the field a JSON decoding error is about, when it says.
func jsonError(n int, err error) error {
	var typeErr *json.UnmarshalTypeError
	if errors.As(err, &typeErr) {
		return &Error{Line: n, Field: typeErr.Field, Problem: fmt.Sprintf("want a JSON %s, not %s", typeErr.Type, typeErr.Value)}
	}
	if field, ok := strings.CutPrefix(err.Error(), "json: unknown field "); ok {
		return &Error{Line: n, Field: strings.Trim(field, `"`), Problem: "not a field of this row"}
	}
	if strings.Contains(err.Error(), "parsing time") {
		return &Error{Line: n, Field: "started", Problem: "not an RFC 3339 time"}
	}
	return &Error{Line: n, Problem: "not a JSON object: " + err.Error()}
}
