package gatewrite

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"path"
	"strconv"
	"strings"

	"github.com/dinoderek/engine/internal/gate"
)

// block is one merged cover profile block: its statements, and whether
// any copy of it ran.
type block struct {
	stmts   int
	covered bool
}

// tally is covered and total statements.
type tally struct{ covered, total int }

func (t *tally) add(b block) {
	t.total += b.stmts
	if b.covered {
		t.covered += b.stmts
	}
}

// readGoCover reads a go test -coverprofile file: coverage rows in
// statements for the total, each package and each file. A block listed
// more than once (once per test binary) counts once, covered when any copy
// ran. trim shortens file paths.
func readGoCover(in io.Reader, lane string, trim func(string) string) (rows, error) {
	blocks := map[string]block{}
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	moded := false
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimSpace(sc.Text())
		switch {
		case line == "":
			continue
		case strings.HasPrefix(line, "mode: "):
			moded = true
			continue
		case !moded:
			return rows{}, fmt.Errorf("line %d: a cover profile starts with its mode line", n)
		}
		key, b, err := parseBlock(line)
		if err != nil {
			return rows{}, fmt.Errorf("line %d: %w", n, err)
		}
		old := blocks[key]
		blocks[key] = block{stmts: b.stmts, covered: old.covered || b.covered}
	}
	if err := sc.Err(); err != nil {
		return rows{}, err
	}
	if len(blocks) == 0 {
		return rows{}, errEmpty
	}
	return coverageRows(lane, blocks, trim), nil
}

// parseBlock reads "file:start,end statements count"; its key is
// "file:start,end".
func parseBlock(line string) (key string, b block, err error) {
	fields := strings.Fields(line)
	if len(fields) != 3 || strings.LastIndexByte(fields[0], ':') <= 0 {
		return "", block{}, errors.New("not a cover profile block")
	}
	stmts, err1 := strconv.Atoi(fields[1])
	count, err2 := strconv.Atoi(fields[2])
	if err1 != nil || err2 != nil || stmts < 0 || count < 0 {
		return "", block{}, errors.New("not a cover profile block")
	}
	return fields[0], block{stmts: stmts, covered: count > 0}, nil
}

func coverageRows(lane string, blocks map[string]block, trim func(string) string) rows {
	byFile := map[string]tally{}
	for key, b := range blocks {
		file := trim(key[:strings.LastIndexByte(key, ':')])
		t := byFile[file]
		t.add(b)
		byFile[file] = t
	}
	return rows{coverage: scopedRows(lane, gate.UnitStatements, byFile)}
}

// scopedRows are one unit's coverage rows from its per-file tallies: the
// total, a package row per directory and a row per file.
func scopedRows(lane, unit string, byFile map[string]tally) []gate.Coverage {
	var total tally
	byPkg := map[string]tally{}
	for file, t := range byFile {
		p := byPkg[path.Dir(file)]
		p.covered, p.total = p.covered+t.covered, p.total+t.total
		byPkg[path.Dir(file)] = p
		total.covered, total.total = total.covered+t.covered, total.total+t.total
	}
	row := func(scope, name string, t tally) gate.Coverage {
		return gate.Coverage{Lane: lane, Scope: scope, Name: name, Unit: unit, Covered: t.covered, Total: t.total}
	}
	out := []gate.Coverage{row(gate.ScopeTotal, "", total)}
	for _, name := range sortedKeys(byPkg) {
		out = append(out, row(gate.ScopePackage, name, byPkg[name]))
	}
	for _, name := range sortedKeys(byFile) {
		out = append(out, row(gate.ScopeFile, name, byFile[name]))
	}
	return out
}
