package gatewrite

import (
	"bytes"
	"cmp"
	"encoding/json"
	"slices"

	"github.com/dinoderek/engine/internal/gate"
)

// Shrink leaves rows out of rec until it encodes to at most limit bytes,
// and returns it with how many rows it left out: test rows first, the
// fastest first, then file coverage rows, then package coverage rows. Each
// lane's level follows the rows it keeps. A record that cannot get under
// limit that way comes back with all of those rows left out.
func Shrink(rec gate.Record, limit int) (gate.Record, int) {
	size := encodedSize(rec)
	if size <= limit {
		return rec, 0
	}
	var n, cut int
	rec.Tests, n, size = dropRows(rec.Tests, size, limit, func(a, b gate.Test) int {
		return cmp.Or(cmp.Compare(a.Seconds, b.Seconds), cmp.Compare(a.Name, b.Name))
	}, func(t gate.Test) any { t.Kind = gate.KindTest; return t })
	cut += n
	for _, scope := range []string{gate.ScopeFile, gate.ScopePackage} {
		rec.Coverage, n, size = dropRows(rec.Coverage, size, limit, func(a, b gate.Coverage) int {
			return cmp.Or(rank(a.Scope, scope)-rank(b.Scope, scope), cmp.Compare(a.Name, b.Name))
		}, func(c gate.Coverage) any {
			if c.Scope != scope {
				return nil
			}
			c.Kind = gate.KindCoverage
			return c
		})
		cut += n
	}
	tests, cov := map[string]int{}, map[string]int{}
	for _, t := range rec.Tests {
		tests[t.Lane]++
	}
	for _, c := range rec.Coverage {
		cov[c.Lane]++
	}
	lanes := slices.Clone(rec.Lanes)
	for i, l := range lanes {
		lanes[i].Level = gate.LevelOf(tests[l.Name], cov[l.Name])
	}
	rec.Lanes = lanes
	return rec, cut
}

// rank orders the rows of scope before every other.
func rank(s, scope string) int {
	if s == scope {
		return 0
	}
	return 1
}

// dropRows leaves rows out, in order's order, while the record's size
// passes limit, and returns the rows kept in their own order, how many it
// left out and the new size. row is a row as encoded, or nil for one it
// must keep.
func dropRows[T any](rows []T, size, limit int, order func(a, b T) int, row func(T) any) ([]T, int, int) {
	idx := make([]int, len(rows))
	for i := range idx {
		idx[i] = i
	}
	slices.SortStableFunc(idx, func(a, b int) int { return order(rows[a], rows[b]) })
	drop := make([]bool, len(rows))
	n := 0
	for _, i := range idx {
		if size <= limit {
			break
		}
		r := row(rows[i])
		if r == nil {
			continue
		}
		size -= rowSize(r)
		drop[i] = true
		n++
	}
	kept := make([]T, 0, len(rows)-n)
	for i, r := range rows {
		if !drop[i] {
			kept = append(kept, r)
		}
	}
	return kept, n, size
}

// encodedSize is the length of rec as gate.Encode writes it.
func encodedSize(rec gate.Record) int {
	data, err := gate.Encode(rec)
	if err != nil {
		return 0
	}
	return len(data)
}

// rowSize is the length of one row as gate.Encode writes it, with its
// newline.
func rowSize(v any) int {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if enc.Encode(v) != nil {
		return 0
	}
	return buf.Len()
}
