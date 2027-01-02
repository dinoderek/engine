package control

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"sync"
	"time"
)

// A nonce also distinguishes two histories forked from the same backup.
// PutItem uses REPLACE, whose implicit delete need not fire delete triggers.
// Capture both sides, including the former parent of a moved task or plan.
const knowledgeOwner = `SELECT CASE kind WHEN 'initiative' THEN id
 WHEN 'plan' THEN ` + linked + `
 WHEN 'task' THEN (SELECT ` + linked + ` FROM items p WHERE p.id=i.plan)
 END FROM items i WHERE id=`

const knowledgeChange = `INSERT OR REPLACE INTO knowledge_revision
 SELECT owner,hex(randomblob(16)) FROM (SELECT (` + knowledgeOwner

const knowledgeChanges = `
CREATE TABLE IF NOT EXISTS knowledge_revision(
 initiative TEXT PRIMARY KEY, revision TEXT NOT NULL) WITHOUT ROWID;
CREATE TRIGGER IF NOT EXISTS knowledge_old BEFORE INSERT ON items BEGIN
 ` + knowledgeChange + `NEW.id) AS owner) WHERE owner IS NOT NULL;
END;
CREATE TRIGGER IF NOT EXISTS knowledge_new AFTER INSERT ON items BEGIN
 ` + knowledgeChange + `NEW.id) AS owner) WHERE owner IS NOT NULL;
END;
CREATE TRIGGER IF NOT EXISTS knowledge_removed BEFORE DELETE ON items BEGIN
 ` + knowledgeChange + `OLD.id) AS owner) WHERE owner IS NOT NULL;
END;
CREATE TRIGGER IF NOT EXISTS knowledge_finding AFTER INSERT ON initiative_findings BEGIN
 INSERT OR REPLACE INTO knowledge_revision VALUES(NEW.initiative,hex(randomblob(16)));
END;
CREATE TRIGGER IF NOT EXISTS knowledge_document AFTER INSERT ON initiative_files BEGIN
 INSERT OR REPLACE INTO knowledge_revision VALUES(NEW.initiative,hex(randomblob(16)));
END;
CREATE TRIGGER IF NOT EXISTS knowledge_superseded AFTER INSERT ON initiative_supersessions BEGIN
 INSERT OR REPLACE INTO knowledge_revision VALUES(NEW.initiative,hex(randomblob(16)));
END;
CREATE TRIGGER IF NOT EXISTS knowledge_unsuperseded AFTER UPDATE ON initiative_supersessions BEGIN
 INSERT OR REPLACE INTO knowledge_revision VALUES(NEW.initiative,hex(randomblob(16)));
END;
CREATE TRIGGER IF NOT EXISTS knowledge_hidden AFTER UPDATE OF hidden ON initiative_files
 WHEN NEW.version=(SELECT max(version) FROM initiative_files WHERE initiative=NEW.initiative AND name=NEW.name)
 BEGIN
 INSERT OR REPLACE INTO knowledge_revision VALUES(NEW.initiative,hex(randomblob(16)));
END;
`

func (t *Tx) knowledgeRevision(id string) string {
	var rev string
	t.rows(func(r *sql.Rows) error { return r.Scan(&rev) }, "SELECT revision FROM knowledge_revision WHERE initiative=?", id)
	return rev
}

// Only the worker opens the sidecar. A backup, a coordinator-only store
// and ordinary server startup do not need it to exist or even be readable.
type knowledgeDB struct {
	mu              sync.Mutex
	writer, readers *sql.DB
}

const knowledgeSchema = `
CREATE TABLE IF NOT EXISTS progress(initiative TEXT PRIMARY KEY,data TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS sources(
 id INTEGER PRIMARY KEY, initiative TEXT NOT NULL, kind TEXT NOT NULL, name TEXT NOT NULL,
 standing INTEGER NOT NULL, number INTEGER NOT NULL,
 stamp TEXT NOT NULL, seen TEXT NOT NULL, UNIQUE(initiative,kind,name));
CREATE INDEX IF NOT EXISTS sources_page ON sources(initiative,id);
CREATE VIRTUAL TABLE IF NOT EXISTS words USING fts5(scope,title,about,body,tokenize='unicode61 remove_diacritics 0');
`

func (k *knowledgeDB) open(path string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.readers != nil {
		return nil
	}
	// An index of another layout is only a copy of the records' text: leave
	// none behind.
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if err := os.Remove(path + ".knowledge-v1" + suffix); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	db := &Store{path: path + ".knowledge-v2"}
	if err := db.privateFile(); err != nil {
		return err
	}
	w, err := db.database(false)
	if err != nil {
		return err
	}
	if _, err = w.Exec(knowledgeSchema); err == nil {
		k.readers, err = db.database(true)
	}
	if err != nil {
		return errors.Join(err, w.Close())
	}
	k.writer = w
	return nil
}

func (k *knowledgeDB) close() error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.writer == nil {
		return nil
	}
	err := errors.Join(k.writer.Close(), k.readers.Close())
	k.writer, k.readers = nil, nil
	return err
}

// run gives the derived records their own WAL snapshot and writer. No
// archive IO, FTS tokenization or segment merge holds the control writer.
func (k *knowledgeDB) run(ctx context.Context, write bool, fn func(*Tx) error) error {
	k.mu.Lock()
	db := k.readers
	if write {
		db = k.writer
	}
	k.mu.Unlock()
	if db == nil {
		return errKnowledgeOffline
	}
	q, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = q.Rollback() }()
	tx := &Tx{ctx: ctx, q: q, write: write}
	if err = fn(tx); err != nil {
		return err
	}
	if tx.err != nil {
		return tx.err
	}
	return q.Commit()
}

var errKnowledgeOffline = errors.New("knowledge index unavailable")

// RunKnowledgeIndex shares the server lifecycle. Round-robin batches keep
// a large initiative or a broken blob from holding up another initiative.
func (s Service) RunKnowledgeIndex(ctx context.Context) {
	w := knowledgeWorker{store: s.Store}
	for ctx.Err() == nil {
		busy, err := w.step(ctx)
		delay := 10 * time.Millisecond
		if err != nil && ctx.Err() == nil {
			s.logf("knowledge index: %v", err)
			delay = time.Minute
		} else if !busy {
			delay = 3 * time.Second
		}
		if !pauseFor(ctx, delay) {
			return
		}
	}
}

type knowledgeWorker struct {
	store *Store
	after int64
	busy  bool
}

func (w *knowledgeWorker) step(ctx context.Context) (bool, error) {
	s := w.store
	if err := s.knowledge.open(s.path); err != nil {
		return false, err
	}
	var id string
	var row int64
	err := s.Read(ctx, func(t *Tx) error {
		t.rows(func(r *sql.Rows) error { return r.Scan(&row, &id) },
			"SELECT rowid,id FROM items INDEXED BY items_kind WHERE kind='initiative' AND slug='' AND rowid>? ORDER BY rowid LIMIT 1", w.after)
		return t.Err()
	})
	if err != nil {
		return false, err
	}
	if id == "" {
		busy := w.busy
		w.after, w.busy = 0, false
		return busy, nil
	}
	w.after = row
	changed, err := s.indexBatch(ctx, id)
	w.busy = w.busy || changed
	return true, err
}
