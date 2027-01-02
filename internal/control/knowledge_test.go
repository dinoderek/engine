package control

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func drainKnowledge(t *testing.T, s *Store) {
	t.Helper()
	w := knowledgeWorker{store: s}
	for range 500 {
		more, err := w.step(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if !more {
			return
		}
	}
	t.Fatal("worker did not settle")
}

func matches(t *testing.T, s *Store, id string, terms ...string) knowledgePage {
	t.Helper()
	var p knowledgePage
	if err := s.Read(t.Context(), func(tx *Tx) error {
		var err error
		p, err = tx.knowledgeMatches(tx.item(id), knowledgeSearch{Terms: terms, Limit: MaxSearchLimit, Text: searchTextMax})
		if errors.Is(err, errKnowledgeOffline) {
			return nil
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestKnowledgeExistingArchive(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, _ := repoPlan(t, s)
	in := newInitiative(t, s, repo.ID)
	// First read ends inside a multi-byte rune. The other term is over
	// a megabyte away. No About line is needed for deliberate search.
	data := strings.Repeat(" ", knowledgeChunk-1) + "ÉCLAIR " + strings.Repeat("archive evidence ", 1<<16) + "terminus"
	f := InitiativeFile{Name: "raw.md", Hash: digest([]byte(data)), Size: int64(len(data)), Version: 1}
	storeWrite(t, s, func(tx *Tx) {
		tx.addInitiativeFile(in.ID, f)
		tx.exec("DELETE FROM knowledge_revision")
	})
	saveKnowledgeBlob(t, s.Store, f, data)
	if p := matches(t, s.Store, in.ID, "goal"); p.Complete {
		t.Fatal(p)
	}
	w := knowledgeWorker{store: s.Store}
	for range 3 {
		if _, err := w.step(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := w.step(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	path := s.Store.path
	if err := s.Store.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	start := time.Now()
	drainKnowledge(t, db)
	t.Logf("indexed %d bytes in %s", len(data), time.Since(start))
	if p := matches(t, db, in.ID, "éclair", "terminus"); !p.Complete || len(p.Hits) != 1 || p.Hits[0].Name != f.Name {
		t.Fatal(p)
	}
	if err := db.Read(t.Context(), func(tx *Tx) error {
		if got := tx.item(in.ID); got.Version != in.Version || got.Body != in.Body {
			t.Error(got)
		}
		return tx.Err()
	}); err != nil {
		t.Fatal(err)
	}
	// A restored database has no derived file. Its archive suffices.
	backup := filepath.Join(t.TempDir(), "saved")
	if err := db.Backup(t.Context(), backup); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(BackupArchive(backup), filepath.Join(filepath.Dir(backup), ArchiveDirName)); err != nil {
		t.Fatal(err)
	}
	restored, err := Open(backup)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = restored.Close() }()
	drainKnowledge(t, restored)
	if p := matches(t, restored, in.ID, "terminus"); !p.Complete || len(p.Hits) != 1 {
		t.Fatal(p)
	}
	if err := os.Remove(blobPath(db.ArchiveDir(), f.Hash)); err != nil {
		t.Fatal(err)
	}
	drainKnowledge(t, db)
	if p := matches(t, db, in.ID, "terminus"); !p.Complete || len(p.Hits) != 1 {
		t.Fatal(p)
	}
}

func TestKnowledgeReplacement(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, _ := repoPlan(t, s)
	id := newInitiative(t, s, repo.ID).ID
	put := putFileRequest(id, "report.txt", []byte("earlier"))
	call(t, s, op, put)
	drainKnowledge(t, s.Store)
	var old knowledgeSource
	if err := s.Store.Read(t.Context(), func(tx *Tx) error {
		old = tx.knowledgeSource(tx.item(id), "document", put.File.Name)
		return tx.Err()
	}); err != nil {
		t.Fatal(err)
	}
	call(t, s, op, saveOver(putFileRequest(id, put.File.Name, []byte("later")), 1))
	if p := matches(t, s.Store, id, "earlier"); p.Complete || len(p.Hits) != 0 {
		t.Fatal(p)
	}
	if err := s.Store.publishKnowledge(t.Context(), id, knowledgeProgress{Pass: "stale"}, []knowledgeSource{old}); !errors.Is(err, errKnowledgeChanged) {
		t.Fatal(err)
	}
	drainKnowledge(t, s.Store)
	if p := matches(t, s.Store, id, "later"); !p.Complete || len(p.Hits) != 1 || p.Hits[0].Version != 2 {
		t.Fatal(p)
	}
	hide := Request{Op: OpFileRemove, ID: id, File: &InitiativeFileRequest{Name: put.File.Name}}
	call(t, s, op, hide)
	if p := matches(t, s.Store, id, "later"); p.Complete || len(p.Hits) != 0 {
		t.Fatal(p)
	}
	drainKnowledge(t, s.Store)
	hide.Op = OpFileRestore
	call(t, s, op, hide)
	drainKnowledge(t, s.Store)
	if p := matches(t, s.Store, id, "later"); !p.Complete || len(p.Hits) != 1 {
		t.Fatal(p)
	}
}

func TestKnowledgeIncomplete(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, _ := repoPlan(t, s)
	id := newInitiative(t, s, repo.ID).ID
	binary := putFileRequest(id, "binary.data", []byte("unreadable\x00text"))
	binary.File.About = "photograph"
	call(t, s, op, binary)
	good := call(t, s, op, putFileRequest(id, "good", []byte("healthy"))).Files[0]
	damaged := call(t, s, op, putFileRequest(id, "damaged", []byte("lost"))).Files[0]
	absent := call(t, s, op, putFileRequest(id, "absent", []byte("missing"))).Files[0]
	if err := os.Remove(blobPath(s.Store.ArchiveDir(), absent.Hash)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(blobPath(s.Store.ArchiveDir(), damaged.Hash), []byte("broken gzip"), 0600); err != nil {
		t.Fatal(err)
	}
	drainKnowledge(t, s.Store)
	for term, want := range map[string]int{"healthy": 1, "photograph": 1, "binary": 1, "unreadable": 0, "lost": 0, "missing": 0} {
		if p := matches(t, s.Store, id, term); p.Complete || len(p.Hits) != want {
			t.Error(term, p)
		}
	}
	saveKnowledgeBlob(t, s.Store, absent, "missing")
	saveKnowledgeBlob(t, s.Store, damaged, "lost")
	if err := os.Remove(blobPath(s.Store.ArchiveDir(), good.Hash)); err != nil {
		t.Fatal(err)
	}
	call(t, s, op, Request{Op: OpFinding, ID: id, Body: "New evidence"})
	drainKnowledge(t, s.Store)
	for _, term := range []string{"lost", "missing", "healthy"} {
		if p := matches(t, s.Store, id, term); !p.Complete || len(p.Hits) != 1 {
			t.Error(term, p)
		}
	}
}

// The index tries an unreadable file again and again. A pass that finds
// nothing new ends no cursor.
func TestKnowledgeRetryKeepsACursor(t *testing.T) {
	t.Parallel()
	c := newSearchCase(t)
	c.put("a", "evidence", "", 0)
	c.put("b", "evidence", "", 0)
	lost := call(t, c.s, op, putFileRequest(c.in.ID, "lost", []byte("lost"))).Files[0]
	if err := os.Remove(blobPath(c.s.Store.ArchiveDir(), lost.Hash)); err != nil {
		t.Fatal(err)
	}
	drainKnowledge(t, c.s.Store)
	first := c.search(SearchRequest{Query: "evidence", Limit: 1})
	before := savedKnowledge(t, c.s.Store, c.in.ID)
	due := before
	due.Retry = 0
	if err := c.s.Store.knowledge.run(t.Context(), true, func(tx *Tx) error {
		tx.exec("UPDATE progress SET data=? WHERE initiative=?", tx.encode(due), c.in.ID)
		return tx.Err()
	}); err != nil {
		t.Fatal(err)
	}
	drainKnowledge(t, c.s.Store)
	if after := savedKnowledge(t, c.s.Store, c.in.ID); after.Pass == before.Pass || !after.Missing {
		t.Fatalf("no second pass: %+v", after)
	}
	if got := c.search(SearchRequest{Query: "evidence", Limit: 1, After: first.Next}); !slices.Equal(hitNames(got), []string{"document b"}) {
		t.Errorf("after %+v: %+v", first, got)
	}
}

func saveKnowledgeBlob(t *testing.T, s *Store, f InitiativeFile, data string) {
	t.Helper()
	path := blobPath(s.ArchiveDir(), f.Hash)
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if err := (Service{Store: s}).storeInitiativeBlob(&InitiativeFileRequest{Size: f.Size, Hash: f.Hash}, []byte(data)); err != nil {
		t.Fatal(err)
	}
}

func TestKnowledgeOutcomes(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, _ := repoPlan(t, s)
	in := newInitiative(t, s, repo.ID)
	other := newInitiative(t, s, repo.ID)
	plan := newPlanIn(t, s, op, in, false)
	task := newTask(t, s, repo.ID, plan.ID)
	var finding InitiativeFinding
	storeWrite(t, s, func(tx *Tx) {
		finding = tx.AddInitiativeFinding(InitiativeFinding{Initiative: in.ID, Text: "insight"})
		plan.State, plan.Initiative.Result, plan.Initiative.Lesson = "done", "measured", "practice"
		plan.Body = "privatecard"
		tx.PutItem(plan)
		task.State, task.Result = "done", "unchanged"
		tx.PutItem(task)
	})
	drainKnowledge(t, s.Store)
	for _, term := range []string{"goal", "measured", "practice", "insight", "unchanged"} {
		if p := matches(t, s.Store, in.ID, term); !p.Complete || len(p.Hits) != 1 {
			t.Error(term, p)
		}
		if p := matches(t, s.Store, other.ID, term); term != "goal" && len(p.Hits) != 0 {
			t.Error(term, p)
		}
	}
	if p := matches(t, s.Store, in.ID, "privatecard"); len(p.Hits) != 0 {
		t.Fatal(p)
	}
	storeWrite(t, s, func(tx *Tx) {
		finding.Closed = s.now()
		tx.PutInitiativeFinding(finding)
		plan.Initiative.Result = "amended"
		tx.PutItem(plan)
	})
	if p := matches(t, s.Store, in.ID, "measured"); p.Complete || len(p.Hits) != 0 {
		t.Fatal(p)
	}
	drainKnowledge(t, s.Store)
	if p := matches(t, s.Store, in.ID, "insight"); !p.Complete || len(p.Hits) != 1 || p.Hits[0].Status != "closed" {
		t.Fatal(p)
	}
	storeWrite(t, s, func(tx *Tx) {
		plan.Initiative.ID = other.ID
		tx.PutItem(plan)
	})
	for _, id := range []string{in.ID, other.ID} {
		if p := matches(t, s.Store, id, "unchanged"); p.Complete || len(p.Hits) != 0 {
			t.Fatal(id, p)
		}
	}
	drainKnowledge(t, s.Store)
	if p := matches(t, s.Store, other.ID, "unchanged"); !p.Complete || len(p.Hits) != 1 {
		t.Fatal(p)
	}
	storeWrite(t, s, func(tx *Tx) {
		task.State = "todo"
		tx.PutItem(task)
	})
	if p := matches(t, s.Store, other.ID, "unchanged"); p.Complete || len(p.Hits) != 0 {
		t.Fatal(p)
	}
	storeWrite(t, s, func(tx *Tx) {
		other.Deleted = &Deletion{}
		tx.PutItem(other)
	})
	if p := matches(t, s.Store, other.ID, "amended"); len(p.Hits) != 0 {
		t.Fatal(p)
	}
	drainKnowledge(t, s.Store)
	storeWrite(t, s, func(tx *Tx) { other.Deleted = nil; tx.PutItem(other) })
	drainKnowledge(t, s.Store)
	if p := matches(t, s.Store, other.ID, "amended"); !p.Complete || len(p.Hits) != 1 {
		t.Fatal(p)
	}
}

// Hold the final validation snapshot while a competing write commits.
// Even a sidecar commit *after* that replacement cannot publish old text
// to a new reader. No control writer is held by the index transaction.
func TestKnowledgeConcurrentPublication(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, _ := repoPlan(t, s)
	id := newInitiative(t, s, repo.ID).ID
	f := call(t, s, op, putFileRequest(id, "memo", []byte("vanished"))).Files[0]
	if err := s.Store.knowledge.open(s.Store.path); err != nil {
		t.Fatal(err)
	}
	var src knowledgeSource
	if err := s.Store.Read(t.Context(), func(tx *Tx) error {
		src = tx.knowledgeSource(tx.item(id), "document", f.Name)
		return tx.Err()
	}); err != nil {
		t.Fatal(err)
	}
	ready, release := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	s.Store.Trace(func(q string, _ []any) {
		if strings.HasPrefix(q, "SELECT data,hidden FROM initiative_files") {
			close(ready)
			<-release
		}
	})
	go func() {
		done <- s.Store.publishKnowledge(t.Context(), id, knowledgeProgress{Pass: "running"}, []knowledgeSource{src})
	}()
	select {
	case err := <-done:
		t.Fatalf("did not validate: %v", err)
	case <-ready:
	}
	s.Store.Trace(nil)
	err := s.Store.Write(t.Context(), func(tx *Tx) error { tx.hideInitiativeFile(id, f.Name, true); return tx.Err() })
	close(release)
	if e := <-done; err != nil || e != nil {
		t.Fatal(err, e)
	}
	if p := matches(t, s.Store, id, "vanished"); p.Complete || len(p.Hits) != 0 {
		t.Fatal(p)
	}
	drainKnowledge(t, s.Store)
	if p := matches(t, s.Store, id, "vanished"); !p.Complete || len(p.Hits) != 0 {
		t.Fatal(p)
	}
}

func TestKnowledgeOfAnotherLayoutIsRemoved(t *testing.T) {
	t.Parallel()
	s := service(t)
	old := s.Store.path + ".knowledge-v1"
	for _, path := range []string{old, old + "-wal"} {
		if err := os.WriteFile(path, []byte("a copy"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	drainKnowledge(t, s.Store)
	if left, err := filepath.Glob(old + "*"); err != nil || len(left) != 0 {
		t.Errorf("left %v, %v", left, err)
	}
}

func TestKnowledgeRanksFromTheIndex(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, _ := repoPlan(t, s)
	in := newInitiative(t, s, repo.ID)
	storeWrite(t, s, func(tx *Tx) {
		for range knowledgeBatch + 1 {
			tx.AddInitiativeFinding(InitiativeFinding{Initiative: in.ID, Text: "further evidence"})
		}
	})
	drainKnowledge(t, s.Store)
	query, args := knowledgeQuery(in.ID, knowledgeSearch{Terms: []string{"further", "evidence"}, Limit: knowledgeBatch}, "[]")
	e := explaining{t: t, db: s.Store.knowledge.readers}
	e.explain(t.Context(), query, args...)
	plan := strings.Join(e.plans, "\n")
	if strings.Contains(plan, "SCAN s") || !strings.Contains(plan, "SEARCH s USING INTEGER PRIMARY KEY") {
		t.Fatal(plan)
	}
	for _, line := range strings.Split(plan, "\n") {
		if strings.Contains(line, "SCAN w") && !strings.Contains(line, "VIRTUAL TABLE INDEX") {
			t.Error(line)
		}
	}
	if p := matches(t, s.Store, in.ID, "further", "evidence"); !p.Complete || len(p.Hits) != knowledgeBatch+1 || p.Next != 0 {
		t.Fatal(p)
	}
}

func savedKnowledge(t *testing.T, s *Store, id string) knowledgeProgress {
	t.Helper()
	var p knowledgeProgress
	if err := s.knowledge.run(t.Context(), false, func(tx *Tx) error {
		p = tx.knowledgeProgress(id)
		return tx.Err()
	}); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestKnowledgeResumesCancelledBatch(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, _ := repoPlan(t, s)
	id := newInitiative(t, s, repo.ID).ID
	call(t, s, op, putFileRequest(id, "a", []byte("persisted")))
	call(t, s, op, putFileRequest(id, "b", []byte("interrupted")))
	if err := s.Store.knowledge.open(s.Store.path); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if _, err := s.Store.indexBatch(t.Context(), id); err != nil {
			t.Fatal(err)
		}
	}
	before := savedKnowledge(t, s.Store, id)
	if before.Pass == "" || before.File != "a" {
		t.Fatal(before)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	reads := 0
	s.Store.Trace(func(q string, _ []any) {
		// The second lookup validates the staged FTS row immediately before commit.
		if strings.HasPrefix(q, "SELECT data,hidden FROM initiative_files") {
			reads++
			if reads == 2 {
				cancel()
			}
		}
	})
	if _, err := s.Store.indexBatch(ctx, id); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := s.Store.Close(); err != nil {
		t.Fatal(err)
	}
	db := openAt(t, s.Store.path)
	if err := db.knowledge.open(db.path); err != nil {
		t.Fatal(err)
	}
	if got := savedKnowledge(t, db, id); got != before {
		t.Fatalf("checkpoint changed: %+v -> %+v", before, got)
	}
	if p := matches(t, db, id, "persisted"); p.Complete || len(p.Hits) != 1 {
		t.Fatal(p)
	}
	if p := matches(t, db, id, "interrupted"); p.Complete || len(p.Hits) != 0 {
		t.Fatal(p)
	}
	if _, err := db.indexBatch(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	if got := savedKnowledge(t, db, id); got.Pass != before.Pass || got.File != "b" {
		t.Fatal(got)
	}
	if p := matches(t, db, id, "interrupted"); len(p.Hits) != 1 {
		t.Fatal(p)
	}
}
