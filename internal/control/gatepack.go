package control

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/dinoderek/engine/internal/gate"
)

const (
	// gatePackPause is the wait between two runs' conversions, which leaves
	// the writer to everything else most of the time.
	gatePackPause = time.Second
	// gatePackRetry is the wait before trying again the runs whose
	// conversion the database failed.
	gatePackRetry = time.Hour
)

// gateRunKey places a run in the order the conversion takes them: by
// repository, then oldest first.
type gateRunKey struct{ repo, started, run string }

// RunGatePacking converts the runs stored as rows alone into blocks, one run
// a transaction, and returns when none is left or ctx ends. A run is
// converted whole or not at all, so a restart carries on where it stopped.
func (s Service) RunGatePacking(ctx context.Context) {
	(&gatePacker{s: s, pause: gatePackPause, retry: gatePackRetry, kept: map[gateRunKey]bool{}}).run(ctx)
}

type gatePacker struct {
	s            Service
	pause, retry time.Duration
	// kept are the runs whose rows did not read back equal. They keep them.
	kept map[gateRunKey]bool
	said string // the last failure logged
}

func (p *gatePacker) run(ctx context.Context) {
	for p.pass(ctx) && pauseFor(ctx, p.retry) {
	}
}

// pass converts every run it can, and reports whether the database failed
// any, so that another pass is due.
func (p *gatePacker) pass(ctx context.Context) (again bool) {
	for at := (gateRunKey{}); ; {
		var found bool
		err := p.s.Store.Read(ctx, func(tx *Tx) error {
			at, found = tx.nextUnpackedGateRun(at)
			return tx.Err()
		})
		if ctx.Err() != nil {
			return false
		}
		if err != nil {
			p.failed(err)
			return true
		}
		if !found {
			return again
		}
		if p.kept[at] {
			continue
		}
		err = p.s.Store.Write(ctx, func(tx *Tx) error { return tx.packGateRun(at.repo, at.run) })
		switch {
		case err == nil:
		case ctx.Err() != nil:
			return false
		case errors.Is(err, errGateBlock):
			p.kept[at] = true
			p.s.logf("gate run %s of %s stays unpacked: %v", at.run, at.repo, err)
		default:
			again = true
			p.failed(err)
		}
		if !pauseFor(ctx, p.pause) {
			return false
		}
	}
}

// failed logs a failure once, until it changes.
func (p *gatePacker) failed(err error) {
	if said := err.Error(); said != p.said {
		p.said = said
		p.s.logf("pack stored gate runs: %s", said)
	}
}

// pauseFor waits for d, and reports false when ctx ends first.
func pauseFor(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

// nextUnpackedGateRun is the first run after after with rows a block should
// hold. A run with any block was converted, or stored with them, so passing
// over it reads two indexes and none of its rows.
func (t *Tx) nextUnpackedGateRun(after gateRunKey) (next gateRunKey, found bool) {
	t.rows(func(rows *sql.Rows) error {
		found = true
		return rows.Scan(&next.repo, &next.started, &next.run)
	}, `SELECT repo, started, run FROM gate_runs INDEXED BY gate_runs_started WHERE (repo,started,run)>(?,?,?)
 AND NOT EXISTS(SELECT 1 FROM gate_blocks b WHERE b.repo=gate_runs.repo AND b.run=gate_runs.run)
 AND EXISTS(SELECT 1 FROM gate_rows r INDEXED BY gate_rows_run WHERE r.repo=gate_runs.repo AND r.run=gate_runs.run AND `+packable+`)
 ORDER BY repo, started, run LIMIT 1`, after.repo, after.started, after.run)
	return next, found
}

// packGateRun moves the run's package, test and file coverage rows into
// blocks. It deletes them only once the blocks, read back, give the same
// rows, and otherwise fails with errGateBlock, which rolls the blocks back.
func (t *Tx) packGateRun(repo, run string) error {
	t.mustWrite()
	blocks := t.unpackedGateRows(repo, run)
	want := map[string]*gateBlock{}
	for _, b := range blocks {
		t.putGateBlock(b)
		if b.count > 0 {
			want[b.kind] = b
		}
	}
	if t.err != nil {
		return t.err
	}
	t.gateBlocks(repo, []string{run}, "TRUE", func(got *gateBlock) error {
		if b := want[got.kind]; b == nil || !got.same(b) {
			return errors.New("they differ from the rows packed")
		}
		delete(want, got.kind)
		return nil
	})
	if t.err != nil {
		return t.err
	}
	if len(want) > 0 {
		return fmt.Errorf("%w: a block is missing", errGateBlock)
	}
	t.exec("DELETE FROM gate_rows WHERE repo=? AND run=? AND "+packable, repo, run)
	return t.err
}

// unpackedGateRows are the run's rows in gate_rows as the blocks to hold them.
func (t *Tx) unpackedGateRows(repo, run string) []*gateBlock {
	packages, tests, files := newGateBlocks(repo, run)
	t.rows(func(rows *sql.Rows) error {
		var kind, scope, expires, data string
		if err := rows.Scan(&kind, &scope, &expires, &data); err != nil {
			return err
		}
		var b *gateBlock
		switch {
		case scope == gate.ScopeFile:
			b = files
		case kind == gate.KindPackage:
			b = packages
		case kind == gate.KindTest:
			b = tests
		case kind == gate.KindCoverage:
			files.skip()
			return nil
		default:
			return nil
		}
		if b.count > 0 && b.expires != expires {
			return fmt.Errorf("%w: its %s rows expire at different times", errGateBlock, kind)
		}
		b.expires = expires
		b.add(data)
		return nil
	}, "SELECT kind, scope, COALESCE(expires,''), data FROM gate_rows WHERE repo=? AND run=? ORDER BY rowid", repo, run)
	return []*gateBlock{packages, tests, files}
}

// same reports whether b holds o's rows, byte for byte and in o's places.
func (b *gateBlock) same(o *gateBlock) bool {
	if b.scope != o.scope || b.expires != o.expires || b.count != o.count || len(b.lines) != len(o.lines) {
		return false
	}
	for i := range b.lines {
		if !bytes.Equal(b.lines[i], o.lines[i]) {
			return false
		}
	}
	return true
}
