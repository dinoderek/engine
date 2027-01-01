package control

import (
	"database/sql"
	"errors"
	"strings"
)

// knowledgeMatches is a bounded candidate page for an already authorized
// initiative. Terms are literal tokens. The caller owns presentation and
// ranking. After advances over discarded rows too.
type knowledgePage struct {
	Sources  []knowledgeSource
	Complete bool
	After    int64
}

func (t *Tx) knowledgeMatches(id string, terms []string, after int64) (knowledgePage, error) {
	var page knowledgePage
	in := t.item(id)
	if in.Kind != KindInitiative || in.Deleted != nil || len(terms) == 0 {
		return page, t.Err()
	}
	rev := t.knowledgeRevision(id)
	err := t.store.knowledge.run(t.ctx, false, func(index *Tx) error {
		page.Complete = index.knowledgeProgress(id).complete(rev)
		index.rows(func(r *sql.Rows) error {
			var kind, name, stamp string
			if err := r.Scan(&page.After, &kind, &name, &stamp); err != nil {
				return err
			}
			src := t.knowledgeSource(in, kind, name)
			if src.Kind != "" && fingerprint(src) == stamp {
				page.Sources = append(page.Sources, src)
			} else {
				page.Complete = false
			}
			return t.Err()
		}, knowledgeQuery, knowledgeExpression(id, terms), after, id, knowledgeBatch)
		return index.Err()
	})
	if errors.Is(err, errKnowledgeOffline) {
		return page, nil
	}
	return page, err
}

const knowledgeQuery = `SELECT words.rowid,s.kind,s.name,s.stamp
 FROM words CROSS JOIN sources s ON s.id=words.rowid
 WHERE words MATCH ? AND words.rowid>? AND s.initiative=?
 ORDER BY words.rowid LIMIT ?`

func knowledgeExpression(id string, terms []string) string {
	quote := func(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }
	parts := []string{"scope:" + quote(id)}
	for _, term := range terms {
		parts = append(parts, "{title about body}:"+quote(term))
	}
	return strings.Join(parts, " AND ")
}
