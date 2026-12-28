package control

import (
	"bytes"
	"compress/gzip"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"

	"github.com/dinoderek/engine/internal/gate"
)

// gateBlockSchema creates, when absent, the table of a gate run's packed
// rows: a block for its test rows, one for its package rows and one for its
// file coverage rows. A block expires when its rows would have. An older
// server of version 7 ignores the table.
const gateBlockSchema = `CREATE TABLE IF NOT EXISTS gate_blocks (
 repo TEXT NOT NULL, run TEXT NOT NULL, kind TEXT NOT NULL, scope TEXT NOT NULL,
 count INTEGER NOT NULL, expires TEXT, data BLOB NOT NULL, PRIMARY KEY(repo, run, kind, scope));
CREATE INDEX IF NOT EXISTS gate_blocks_expires ON gate_blocks(expires) WHERE expires IS NOT NULL;
`

// packable selects the gate_rows a block holds instead. Lane rows, total
// coverage and package coverage stay rows: SQL reads into them.
const packable = "(kind IN ('package','test') OR scope='file')"

// errGateBlock is a block that does not give back the rows it should hold.
var errGateBlock = errors.New("a block of gate rows cannot be read")

// gateBlock is the rows of one kind and scope of a run, in its record's
// order: their JSON, a line each, gzipped when stored. In the file coverage
// block an empty line stands for each coverage row kept in gate_rows, so
// the two merge back into the record's order.
type gateBlock struct {
	repo, run, kind, scope string
	expires                string // empty when it never does
	count                  int    // its rows, empty lines left out
	lines                  [][]byte
}

// newGateBlocks are the run's three blocks, empty.
func newGateBlocks(repo, run string) (packages, tests, files *gateBlock) {
	return &gateBlock{repo: repo, run: run, kind: gate.KindPackage}, &gateBlock{repo: repo, run: run, kind: gate.KindTest},
		&gateBlock{repo: repo, run: run, kind: gate.KindCoverage, scope: gate.ScopeFile}
}

func (b *gateBlock) add(row string) {
	b.lines = append(b.lines, []byte(row))
	b.count++
}

// skip notes a coverage row kept in gate_rows.
func (b *gateBlock) skip() { b.lines = append(b.lines, nil) }

// putGateBlock stores b, unless it has no row.
func (t *Tx) putGateBlock(b *gateBlock) {
	if b.count == 0 || t.err != nil {
		return
	}
	var data bytes.Buffer
	zw := gzip.NewWriter(&data)
	for _, line := range b.lines {
		// The gzip writer keeps its first error, which Close returns.
		_, _ = zw.Write(line)
		_, _ = zw.Write([]byte{'\n'})
	}
	if err := zw.Close(); err != nil {
		t.fail(err)
		return
	}
	var expires any
	if b.expires != "" {
		expires = b.expires
	}
	t.exec("INSERT INTO gate_blocks(repo,run,kind,scope,count,expires,data) VALUES(?,?,?,?,?,?,?)", b.repo, b.run, b.kind, b.scope, b.count, expires, data.Bytes())
}

// unpack reads b's lines from data. It fails when data is damaged or does
// not hold b.count rows.
func (b *gateBlock) unpack(data []byte) error {
	zr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return err
	}
	text, err := io.ReadAll(zr)
	if err != nil {
		return err
	}
	b.lines = bytes.Split(bytes.TrimSuffix(text, []byte{'\n'}), []byte{'\n'})
	rows := 0
	for _, line := range b.lines {
		if len(line) > 0 {
			rows++
		}
	}
	if rows != b.count {
		return fmt.Errorf("it holds %d rows, not %d", rows, b.count)
	}
	return nil
}

// gateBlocks runs add on each block of the repository's runs that where, a
// constant condition, keeps. A block that cannot be read, or that add
// refuses, fails the transaction with an error naming its run.
func (t *Tx) gateBlocks(repo string, runs []string, where string, add func(*gateBlock) error) {
	t.rows(func(rows *sql.Rows) error {
		b := &gateBlock{repo: repo}
		var data []byte
		if err := rows.Scan(&b.run, &b.kind, &b.scope, &b.count, &b.expires, &data); err != nil {
			return err
		}
		err := b.unpack(data)
		if err == nil {
			err = add(b)
		}
		if err != nil {
			return fmt.Errorf("control: %w: the %s rows of run %s of %s: %w", errGateBlock, b.kind, b.run, repo, err)
		}
		return nil
	}, "SELECT run, kind, scope, count, COALESCE(expires,''), data FROM gate_blocks WHERE repo=? AND run IN (SELECT value FROM json_each(?)) AND ("+where+")",
		repo, idList(runs))
}

// addTo decodes b's rows into rec, whose rows from gate_rows are already
// there: file coverage rows take the places the empty lines leave them.
func (b *gateBlock) addTo(rec *gate.Record) error {
	switch b.kind {
	case gate.KindPackage:
		return appendRows(&rec.Packages, b.lines)
	case gate.KindTest:
		return appendRows(&rec.Tests, b.lines)
	case gate.KindCoverage:
		kept, all := rec.Coverage, make([]gate.Coverage, 0, len(b.lines))
		for _, line := range b.lines {
			if len(line) > 0 {
				if err := appendRow(&all, line); err != nil {
					return err
				}
				continue
			}
			if len(kept) == 0 {
				return errors.New("a coverage row beside it is missing")
			}
			all, kept = append(all, kept[0]), kept[1:]
		}
		rec.Coverage = append(all, kept...)
		return nil
	}
	return fmt.Errorf("a block of kind %q", b.kind)
}

func appendRows[T any](rows *[]T, lines [][]byte) error {
	*rows = slices.Grow(*rows, len(lines))
	for _, line := range lines {
		if err := appendRow(rows, line); err != nil {
			return err
		}
	}
	return nil
}

// named keeps b's rows that measure name in lane.
func (b *gateBlock) named(lane, name string) error {
	// Most rows can be passed over undecoded, unless the name is one that
	// JSON may write in more than one way.
	quoted, err := json.Marshal(name)
	if err != nil {
		return err
	}
	plain := !bytes.Contains(quoted, []byte{'\\'})
	var kept [][]byte
	for _, line := range b.lines {
		if plain && !bytes.Contains(line, quoted) {
			continue
		}
		var row struct{ Lane, Name string }
		if err := json.Unmarshal(line, &row); err != nil {
			return err
		}
		if row.Lane == lane && row.Name == name {
			kept = append(kept, line)
		}
	}
	b.lines = kept
	return nil
}
