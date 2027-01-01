package control

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

func (t *Tx) knowledgeProgress(id string) knowledgeProgress {
	p, _ := fetch[knowledgeProgress](t, "SELECT data FROM progress WHERE initiative=?", id)
	return p
}

func (p knowledgeProgress) complete(rev string) bool {
	return rev != "" && p.Revision == rev && p.Phase == "done" && !p.Missing
}

var errKnowledgeChanged = errors.New("knowledge source changed")

// indexBatch has a single caller in serve. A pass records its starting
// revision. A later mutation invalidates that certificate even if it lands
// between the final control snapshot and the independent sidecar commit.
func (s *Store) indexBatch(ctx context.Context, id string) (bool, error) {
	var p knowledgeProgress
	err := s.knowledge.run(ctx, false, func(t *Tx) error { p = t.knowledgeProgress(id); return t.Err() })
	if err != nil {
		return false, err
	}
	var rev string
	var sources []knowledgeSource
	var skip bool
	err = s.Read(ctx, func(t *Tx) error {
		rev = t.knowledgeRevision(id)
		if rev == "" {
			return t.Err()
		}
		if p.Phase == "done" {
			if p.complete(rev) || p.Revision == rev && p.Retry > time.Now().Unix() {
				skip = true
				return nil
			}
			p = knowledgeProgress{Content: p.Content}
		}
		if p.Pass != "" && p.Revision != rev {
			p.Revision = ""
		}
		if p.Pass == "" {
			p.Pass, p.Revision = Secret(), rev
		}
		if p.Phase != "prune" {
			sources = t.nextSources(t.item(id), &p)
		}
		return t.Err()
	})
	if err != nil || skip {
		return false, err
	}
	if rev == "" {
		// Seed older databases lazily, without changing an item or its version.
		return true, s.Write(ctx, func(t *Tx) error {
			t.exec("INSERT OR IGNORE INTO knowledge_revision VALUES(?,hex(randomblob(16)))", id)
			return t.Err()
		})
	}
	err = s.publishKnowledge(ctx, id, p, sources)
	if errors.Is(err, errKnowledgeChanged) {
		return true, nil
	}
	return true, err
}

func (s *Store) publishKnowledge(ctx context.Context, id string, p knowledgeProgress, sources []knowledgeSource) error {
	return s.knowledge.run(ctx, true, func(index *Tx) error {
		for _, src := range sources {
			changed, ok := index.indexSource(src, p.Pass, s.ArchiveDir())
			if changed {
				p.Content = Secret()
			}
			if !ok {
				p.Missing = true
			}
			if index.err != nil {
				return index.err
			}
		}
		if p.Phase == "prune" {
			index.pruneSources(id, &p)
		}
		if index.err != nil {
			return index.err
		}
		// Compare after decompression and tokenization. Readers independently
		// compare the same stamp against their own authoritative WAL snapshot.
		if err := s.Read(ctx, func(t *Tx) error {
			in := t.item(id)
			for _, src := range sources {
				if t.knowledgeSource(in, src.Kind, src.Name) != src {
					return errKnowledgeChanged
				}
			}
			return t.Err()
		}); err != nil {
			return err
		}
		index.exec("INSERT OR REPLACE INTO progress VALUES(?,?)", id, index.encode(p))
		return index.Err()
	})
}

// indexSource reports whether it changed what a search can find, and whether
// src is indexed now.
func (t *Tx) indexSource(src knowledgeSource, pass, dir string) (changed, ok bool) {
	var row int64
	var stamp string
	t.rows(func(r *sql.Rows) error { return r.Scan(&row, &stamp) },
		"SELECT id,stamp FROM sources WHERE initiative=? AND kind=? AND name=?", src.Initiative, src.Kind, src.Name)
	current := fingerprint(src)
	if stamp == current {
		t.exec("UPDATE sources SET seen=? WHERE id=?", pass, row)
		return false, true
	}
	if row != 0 {
		t.removeSource(row)
	}
	body, err := src.text(t.ctx, dir)
	if err != nil {
		t.fail(t.ctx.Err())
		return row != 0, false
	}
	if t.err != nil {
		return false, false
	}
	t.fail(t.q.QueryRowContext(t.ctx, "INSERT INTO sources(initiative,kind,name,standing,number,stamp,seen) VALUES(?,?,?,?,?,?,?) RETURNING id",
		src.Initiative, src.Kind, src.Name, src.standing(), src.number(), current, pass).Scan(&row))
	t.exec("INSERT INTO words(rowid,scope,title,about,body) VALUES(?,?,?,?,?)", row, src.Initiative, src.Title, src.About, body)
	return true, t.err == nil
}

func (t *Tx) removeSource(row int64) {
	t.exec("DELETE FROM words WHERE rowid=?", row)
	t.exec("DELETE FROM sources WHERE id=?", row)
}

func (t *Tx) pruneSources(id string, p *knowledgeProgress) {
	var stale []int64
	count := 0
	t.rows(func(r *sql.Rows) error {
		var seen string
		if err := r.Scan(&p.Pruned, &seen); err != nil {
			return err
		}
		if seen != p.Pass {
			stale = append(stale, p.Pruned)
		}
		count++
		return nil
	}, "SELECT id,seen FROM sources INDEXED BY sources_page WHERE initiative=? AND id>? ORDER BY id LIMIT ?", id, p.Pruned, knowledgeBatch)
	for _, row := range stale {
		t.removeSource(row)
		p.Content = Secret()
	}
	if count < knowledgeBatch {
		p.Phase = "done"
		if p.Missing {
			p.Retry = time.Now().Add(time.Minute).Unix()
		}
	}
}
