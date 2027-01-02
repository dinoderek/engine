package control

import (
	"database/sql"
	"errors"
	"strings"
)

// knowledgeSearch selects one page of an already authorized initiative.
// Terms are literal: SQL and FTS5 syntax in them is text.
type knowledgeSearch struct {
	Terms         []string
	Kind          string
	Offset, Limit int
	// Text ends the page before the hit whose text would take what its
	// excerpts are cut from over this many bytes.
	Text int64
	// Superseded includes the superseded files, after every match that is not.
	Superseded bool
	// State is the earlier page's, "" for a first page.
	State string
}

type knowledgePage struct {
	Hits []knowledgeHit
	// Complete says that the index covers every source as it is now.
	Complete bool
	// Omits says that q is for files too, and left superseded ones out.
	Omits bool
	// State names what was ranked: the same one ranks the same way.
	State string
	// Next is the offset of the next page, 0 after the last. Like Hits it
	// counts confirmed sources only: an outdated row must not show.
	Next int
}

type knowledgeHit struct {
	knowledgeSource
	Excerpt    string
	Superseded *Replacement
}

var (
	errKnowledgeMoved  = errors.New("knowledge search state changed")
	errKnowledgeSearch = errors.New("knowledge search failed")
)

// knowledgeMatches ranks in the index and shows only what the records of this
// transaction confirm.
func (t *Tx) knowledgeMatches(in Item, q knowledgeSearch) (knowledgePage, error) {
	var page knowledgePage
	if in.Kind != KindInitiative || in.Deleted != nil || len(q.Terms) == 0 {
		return page, t.Err()
	}
	rev, marks := t.knowledgeRevision(in.ID), t.marks(in.ID)
	superseded := marks.superseded()
	page.Omits = len(superseded) > 0 && !q.Superseded && (q.Kind == "" || q.Kind == SourceDocument)
	err := t.store.knowledge.run(t.ctx, false, func(index *Tx) error {
		p := index.knowledgeProgress(in.ID)
		page.Complete = p.complete(rev)
		page.State = fingerprint([]string{rev, p.Content})[:cursorDigest]
		if q.State != "" && q.State != page.State {
			return errKnowledgeMoved
		}
		confirmed, read := 0, int64(0)
		for _, row := range index.knowledgeRows(in.ID, q, superseded) {
			src := t.knowledgeSource(in, row.kind, row.name)
			if src.Kind == "" || fingerprint(src) != row.stamp {
				page.Complete = false
				continue
			}
			if confirmed++; confirmed <= q.Offset {
				continue
			}
			read += max(src.Size, int64(len(src.Body)))
			if n := len(page.Hits); n == q.Limit || n > 0 && read > q.Text {
				page.Next = confirmed - 1
				break
			}
			page.Hits = append(page.Hits, marks.hit(src, index.knowledgeExcerpt(row.id, src, q.Terms)))
		}
		return t.Err()
	})
	switch {
	case err == nil, t.Err() != nil, errors.Is(err, errKnowledgeMoved), errors.Is(err, errKnowledgeOffline):
		return page, err
	}
	return page, errors.Join(errKnowledgeSearch, err)
}

// hit is a match in src, labelled if it is superseded.
func (f fileMarks) hit(src knowledgeSource, excerpt string) knowledgeHit {
	hit := knowledgeHit{knowledgeSource: src, Excerpt: excerpt}
	if src.Kind != SourceDocument {
		return hit
	}
	if hit.Superseded = f.replacement(src.Name, src.Version).brief(); hit.Superseded != nil {
		hit.Status = "superseded"
	}
	return hit
}

// knowledgeRow is a candidate: an index entry, which may be outdated.
type knowledgeRow struct {
	id                int64
	kind, name, stamp string
}

// knowledgeRows are the candidates of q in rank order, on every page: which of
// them count is for the caller to confirm. A source ranks by its standing, where
// a file of superseded is like a closed finding, then by where the terms are,
// then by kind, newest first and by name. No corpus statistic has a part, as it
// would carry what other initiatives hold.
func (t *Tx) knowledgeRows(id string, q knowledgeSearch, superseded []string) []knowledgeRow {
	query, args := knowledgeQuery(id, q, t.encode(superseded))
	var out []knowledgeRow
	t.rows(func(r *sql.Rows) error {
		var row knowledgeRow
		err := r.Scan(&row.id, &row.kind, &row.name, &row.stamp)
		out = append(out, row)
		return err
	}, query, args...)
	return out
}

// A term in the title weighs 4 and one in a document's --about line 2. Terms
// that stand close together in the text weigh 1, so that text alone never
// outranks either.
const (
	knowledgeTitle = 4
	knowledgeAbout = 2
	knowledgeNear  = 1
	knowledgeClose = "24" // tokens
)

func knowledgeQuery(id string, q knowledgeSearch, superseded string) (string, []any) {
	scope := "scope:" + ftsText(id) + " AND "
	all := scope + ftsAll(q.Terms)
	var near []string
	var score strings.Builder
	var weights []any
	add := func(weight int, match string) {
		score.WriteString("+?*(s.id IN (SELECT rowid FROM words WHERE words MATCH ?))")
		weights = append(weights, weight, scope+match)
	}
	for _, term := range q.Terms {
		near = append(near, ftsText(term))
		add(knowledgeTitle, "title:"+ftsText(term))
		add(knowledgeAbout, "about:"+ftsText(term))
	}
	add(knowledgeNear, "body:NEAR("+strings.Join(near, " ")+", "+knowledgeClose+")")
	// The records, not the index, say what is superseded, so a mark counts at once.
	const marked = "(s.kind='document' AND s.name IN (SELECT value FROM json_each(?)))"
	query := `SELECT s.id,s.kind,s.name,s.stamp
 FROM words w CROSS JOIN sources s ON s.id=w.rowid
 WHERE w.words MATCH ? AND s.initiative=? AND ? IN ('',s.kind) AND (? OR NOT ` + marked + `)
 ORDER BY s.standing OR ` + marked + `,0` + score.String() + ` DESC,
 CASE s.kind WHEN 'brief' THEN 0 WHEN 'document' THEN 1 WHEN 'finding' THEN 2 WHEN 'plan' THEN 3 ELSE 4 END,
 s.number DESC,s.name`
	return query, append([]any{all, id, q.Kind, q.Superseded, superseded, superseded}, weights...)
}

// ftsText is s as FTS5 text. Its punctuation separates words, which then
// match only side by side and in order.
func ftsText(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }

// ftsAll matches the sources that hold every term, in any of their texts.
func ftsAll(terms []string) string {
	parts := make([]string, len(terms))
	for i, term := range terms {
		parts[i] = "{title about body}:" + ftsText(term)
	}
	return strings.Join(parts, " AND ")
}

// knowledgeExcerpt is the part of a source's text with the most terms. When
// its text has none it is the --about line, or without one the text's start.
// FTS5's snippet() is no help: its time grows with the square of the matches.
func (t *Tx) knowledgeExcerpt(row int64, src knowledgeSource, terms []string) string {
	text := src.Body
	if src.Kind == "document" {
		t.rows(func(r *sql.Rows) error { return r.Scan(&text) }, "SELECT body FROM words WHERE rowid=?", row)
	}
	at, found := densest(text, terms)
	if !found && src.About != "" {
		text = src.About
	}
	return excerptAt(text, at)
}
