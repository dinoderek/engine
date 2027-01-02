package control

import (
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
)

// Of those who settle one thing at a time one does, and nothing of the others
// is kept.
func TestOneOfSeveralCuratorsSettles(t *testing.T) {
	t.Parallel()
	c := newCurationCase(t, "a.md", "b.md", "c.md", "d.md")
	compete := func(what string, request func(i int) Request) {
		t.Helper()
		var wg sync.WaitGroup
		errs := make([]error, 4)
		for i := range errs {
			r := request(i)
			r.Key = Secret()
			wg.Go(func() { _, errs[i] = c.s.Execute(op, r) })
		}
		wg.Wait()
		won := 0
		for _, err := range errs {
			if p := (*Problem)(nil); err == nil {
				won++
			} else if !errors.As(err, &p) || p.Status != 409 {
				t.Errorf("%s: %v", what, err)
			}
		}
		if won != 1 {
			t.Errorf("%s: %d of %d settled it", what, won, len(errs))
		}
	}
	id := c.finding("It is slow")
	compete("a finding", func(i int) Request {
		return Request{Op: OpFindingClose, ID: c.in.ID, After: id, Resolution: &Resolution{Why: fmt.Sprint("Reason ", i)}}
	})
	compete("a mark", func(i int) Request { return c.marking("a.md", 1, []string{"b.md", "c.md", "d.md", "b.md"}[i], 1) })
	compete("a ring", func(i int) Request {
		ring := []string{"b.md", "c.md"}
		return c.marking(ring[i%2], 1, ring[1-i%2], 1)
	})
	compete("an undo", func(int) Request { return c.undoing("a.md", 1) })
	if n := len(c.states()); n != 2 || strings.Count(c.updates(), "finding-closed") != 1 || strings.Count(c.updates(), " marked: ") != 2 || strings.Count(c.updates(), " undone: ") != 1 {
		t.Errorf("%d marks and these updates:\n%s", n, c.updates())
	}
}

// While marks come and go beside the index's worker, a page is of one moment.
func TestASearchBesideCurationIsOfOneMoment(t *testing.T) {
	t.Parallel()
	c := newCurationCase(t, "a.md", "b.md")
	curate := func(mark int) error {
		for _, r := range []Request{c.marking("a.md", 1, "b.md", 1), c.undoing("a.md", mark)} {
			r.Key = Secret()
			if _, err := c.s.Execute(op, r); err != nil {
				return err
			}
			if _, err := c.s.Store.indexBatch(t.Context(), c.in.ID); err != nil {
				return err
			}
		}
		return nil
	}
	done := make(chan error, 1)
	go func() {
		var err error
		for mark := 1; mark <= 20 && err == nil; mark++ {
			err = curate(mark)
		}
		done <- err
	}()
	for {
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
			return
		default:
			c.ofOneMoment()
		}
	}
}

// ofOneMoment checks that a search leaves a.md out just when it says so, and
// that one of all labels no other file.
func (c curationCase) ofOneMoment() {
	c.t.Helper()
	ordinary := c.search(SearchRequest{Query: "evidence"})
	if got := hitNames(ordinary); ordinary.Omits == slices.Contains(got, "document a.md") || !slices.Contains(got, "document b.md") {
		c.t.Errorf("an ordinary search: %+v", ordinary)
	}
	for _, h := range c.search(SearchRequest{Query: "evidence", Superseded: true}).Hits {
		if (h.Status == "superseded") != (h.Superseded != nil) || h.ID == "b.md" && h.Superseded != nil {
			c.t.Errorf("a hit: %+v", h)
		}
	}
}

func TestAnInterruptedCurationIsWholeOrNothing(t *testing.T) {
	t.Parallel()
	c := newCurationCase(t, "a.md", "b.md")
	id := c.finding("It is slow")
	for _, r := range []Request{
		{Op: OpFindingClose, ID: c.in.ID, After: id, Resolution: &Resolution{Why: "Done", Evidence: &SourceRef{Kind: SourceDocument, Name: "a.md", Version: 1}}},
		c.marking("a.md", 1, "b.md", 1),
		c.undoing("a.md", 1),
	} {
		r.Key = "the same key of " + r.Op
		before := c.updates() + Encode(c.states())
		c.s.Store.commit = func(*sql.Tx) error { return errors.New("disk full") }
		if _, err := c.s.Execute(op, r); err == nil {
			t.Fatalf("%s: a failed commit succeeded", r.Op)
		}
		c.s.Store.commit = (*sql.Tx).Commit
		if after := c.updates() + Encode(c.states()); after != before {
			t.Errorf("%s left a part:\n%s", r.Op, after)
		}
		// The reply to one that took is lost: the same key settles once.
		c.s.Store.commit = func(tx *sql.Tx) error { return errors.Join(tx.Commit(), errors.New("reply lost")) }
		if _, err := c.s.Execute(op, r); err == nil {
			t.Fatalf("%s: a lost reply succeeded", r.Op)
		}
		c.s.Store.commit = (*sql.Tx).Commit
		took := c.updates() + Encode(c.states())
		call(t, c.s, op, r)
		if after := c.updates() + Encode(c.states()); after != took || took == before {
			t.Errorf("%s applied other than once:\n%s", r.Op, after)
		}
	}
}

func TestMarksAreReadFromAnIndexInPages(t *testing.T) {
	t.Parallel()
	c := newCurationCase(t, "a.md", "b.md")
	storeWrite(t, c.s, func(tx *Tx) {
		for i := range recordBatch + 1 {
			m := tx.addMark(c.in.ID, Supersession{Name: "a.md", Version: 1, With: "b.md", WithVersion: 1, Why: fmt.Sprint(i)})
			m.Undone = &Undoing{Why: "No"}
			tx.undoMark(m)
		}
	})
	first := call(t, c.s, op, Request{Op: OpFileSuperseded, ID: c.in.ID})
	if len(first.Supersessions) != recordBatch || first.RecordNext == nil {
		t.Fatalf("a first page of %d, then %v", len(first.Supersessions), first.RecordNext)
	}
	last := call(t, c.s, op, Request{Op: OpFileSuperseded, ID: c.in.ID, RecordAfter: first.RecordNext})
	if len(last.Supersessions) != 1 || last.Supersessions[0].ID != recordBatch+1 || last.RecordNext != nil {
		t.Errorf("a last page: %+v", last)
	}
	e := explaining{t: t, db: c.s.Store.readers}
	tx := &Tx{ctx: t.Context(), q: &e}
	tx.marks(c.in.ID)
	tx.supersessions(c.in.ID, RecordCursor{})
	if tx.err != nil {
		t.Fatal(tx.err)
	}
	plans := strings.Join(e.plans, "; ")
	if strings.Contains(plans, "SCAN ") || strings.Contains(plans, "TEMP B-TREE") || !strings.Contains(plans, "initiative_supersessions_standing") || !strings.Contains(plans, "initiative_supersessions_of") {
		t.Errorf("the marks are not read by index: %s", plans)
	}
}

// Every session curates the initiatives of its repository, under its own name,
// and learns nothing of another's.
func TestEverySessionCuratesTheInitiativesOfItsRepository(t *testing.T) {
	t.Parallel()
	w, l := auditedWorld(t)
	for _, in := range []Item{w.other, w.far} {
		for _, name := range []string{"a.md", "b.md"} {
			call(t, w.s, op, putFileRequest(in.ID, name, []byte("classified")))
		}
	}
	c := curationCase{&searchCase{t: t, s: w.s, in: w.other}}
	far := curationCase{&searchCase{t: t, s: w.s, in: w.far}}
	farMark := far.mark("a.md", 1, "b.md", 1)
	for kind, a := range w.sessions() {
		id := c.finding("It is slow")
		closed := call(t, w.s, a, Request{Op: OpFindingClose, ID: c.in.ID, After: id, Resolution: &Resolution{Evidence: &SourceRef{Kind: SourceDocument, Name: "a.md", Version: 1}}}).Initiative.Findings[0]
		if r := closed.Resolution; r.By != a.Name || r.Item == "" {
			t.Errorf("closed by the %s session: %+v", kind, r)
		}
		var m Supersession
		line := l.one(t, func() { m = call(t, w.s, a, c.marking("a.md", 1, "b.md", 1)).Supersessions[0] })
		if m.By != a.Name || m.Item == "" || line.Op != OpFileSupersede || line.Access != accessWork || line.Result != accessCommitted || strings.Contains(Encode(line), ".md") {
			t.Errorf("marked by the %s session: %+v, logged %+v", kind, m, line)
		}
		if got := call(t, w.s, a, Request{Op: OpFileSuperseded, ID: c.in.ID}).Supersessions; len(got) == 0 || got[len(got)-1].ID != m.ID {
			t.Errorf("the %s session reads %+v", kind, got)
		}
		if u := call(t, w.s, a, c.undoing("a.md", m.ID)).Supersessions[0].Undone; u.By != a.Name || u.Item != m.Item {
			t.Errorf("undone by the %s session: %+v", kind, u)
		}
		for _, r := range []Request{far.marking("b.md", 1, "a.md", 1), far.undoing("a.md", farMark.ID), {Op: OpFileSuperseded, ID: w.far.ID}} {
			if got := refusedWith(t, w.s, a, r); got != 403 {
				t.Errorf("the %s session has %s in another repository: HTTP %d", kind, r.Op, got)
			}
		}
	}
	c.same("the other repository's marks", far.states(), []string{fmt.Sprint(farMark.ID, " a.md@1 b.md@1 current")})
}
