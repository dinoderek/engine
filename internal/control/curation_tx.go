package control

import (
	"database/sql"
	"encoding/json"
)

// supersessionSchema keeps every mark made. One version of a file has at most
// one that is not undone.
const supersessionSchema = `
CREATE TABLE IF NOT EXISTS initiative_supersessions (
 id INTEGER PRIMARY KEY, initiative TEXT NOT NULL, name TEXT NOT NULL, version INTEGER NOT NULL,
 replacement TEXT NOT NULL, undone INTEGER NOT NULL DEFAULT 0, data TEXT NOT NULL);
CREATE UNIQUE INDEX IF NOT EXISTS initiative_supersessions_standing ON initiative_supersessions(initiative,name,version) WHERE undone=0;
CREATE INDEX IF NOT EXISTS initiative_supersessions_of ON initiative_supersessions(initiative,id);
`

// fileVersion is one version of a file of an initiative.
type fileVersion struct {
	name    string
	version int
}

// standingMark is a mark with where both its files stand now.
type standingMark struct {
	Supersession
	latest, withLatest int
	hidden, withHidden bool
}

// fileMarks are the marks of an initiative that are not undone, by the version
// they mark.
type fileMarks map[fileVersion]standingMark

// The files of a mark s: f is the one it marks and r the one to read instead,
// each at its latest version. CROSS JOIN keeps SQLite from starting with files.
const markedFiles = ` CROSS JOIN initiative_files f ON f.initiative=s.initiative AND f.name=s.name
  AND f.version=(SELECT max(version) FROM initiative_files WHERE initiative=s.initiative AND name=s.name)
 CROSS JOIN initiative_files r ON r.initiative=s.initiative AND r.name=s.replacement
  AND r.version=(SELECT max(version) FROM initiative_files WHERE initiative=s.initiative AND name=s.replacement)`

const standingMarks = "SELECT s.data,f.version,f.hidden,r.version,r.hidden FROM initiative_supersessions s"

func (t *Tx) markRows(query string, args ...any) []standingMark {
	var out []standingMark
	t.rows(func(row *sql.Rows) error {
		var m standingMark
		var data string
		if err := row.Scan(&data, &m.latest, &m.hidden, &m.withLatest, &m.withHidden); err != nil {
			return err
		}
		if err := json.Unmarshal([]byte(data), &m.Supersession); err != nil {
			return err
		}
		out = append(out, m)
		return nil
	}, query, args...)
	return out
}

func (t *Tx) marks(id string) fileMarks {
	out := fileMarks{}
	for _, m := range t.markRows(standingMarks+" INDEXED BY initiative_supersessions_standing"+markedFiles+" WHERE s.initiative=? AND s.undone=0", id) {
		out[fileVersion{m.Name, m.Version}] = m
	}
	return out
}

// supersessions are every mark id had, undone ones too, oldest first, without
// the names of files that are hidden now.
func (t *Tx) supersessions(id string, after RecordCursor) ([]Supersession, *RecordCursor) {
	var rows []Supersession
	for _, m := range t.markRows(standingMarks+" INDEXED BY initiative_supersessions_of"+markedFiles+" WHERE s.initiative=? AND s.id>? ORDER BY s.id LIMIT ?", id, after.Sequence, recordBatch) {
		rows = append(rows, m.shown())
	}
	return recordPage(t, rows, maxBody, recordBatch, func(m Supersession) RecordCursor { return RecordCursor{Sequence: m.ID} })
}

func (m standingMark) shown() Supersession {
	out := m.Supersession
	switch {
	case m.Undone != nil:
		out.State = MarkUndone
	case m.hidden || m.withHidden:
		out.State = MarkLapsed
	case m.latest != m.Version:
		out.State = MarkOutdated
	default:
		out.State = MarkCurrent
	}
	if m.hidden {
		out.Name, out.Version = "", 0
	}
	if m.withHidden {
		out.With, out.WithVersion = "", 0
	}
	return out
}

// shows is the mark of a version of a file while both its files are visible.
func (f fileMarks) shows(name string, version int) (standingMark, bool) {
	m, ok := f[fileVersion{name, version}]
	return m, ok && !m.hidden && !m.withHidden
}

// replacement is the label of a version of a file, or nil. It follows the chain
// to its end: supersedes lets in no cycle, and a later version of a file
// starts without a mark, so there is one.
func (f fileMarks) replacement(name string, version int) *Replacement {
	m, ok := f.shows(name, version)
	if !ok {
		return nil
	}
	out := Replacement{Mark: m.ID, Name: m.With, Version: m.WithVersion, Latest: m.withLatest, Why: m.Why, By: m.By}
	for {
		if m, ok = f.shows(m.With, m.withLatest); !ok {
			return &out
		}
		out.Final, out.FinalVersion = m.With, m.withLatest
	}
}

// leads reports whether the marks from a version of a file lead to the file
// end. A mark whose file is hidden counts: a restore brings it back.
func (f fileMarks) leads(name string, version int, end string) bool {
	for {
		m, ok := f[fileVersion{name, version}]
		if !ok {
			return false
		}
		if m.With == end {
			return true
		}
		name, version = m.With, m.withLatest
	}
}

// superseded are the files whose latest version is superseded.
func (f fileMarks) superseded() []string {
	names := []string{}
	for at, m := range f {
		if _, ok := f.shows(at.name, at.version); ok && m.latest == at.version {
			names = append(names, at.name)
		}
	}
	return names
}

// label sets what supersedes each of files.
func (f fileMarks) label(files []InitiativeFile) []InitiativeFile {
	for i := range files {
		files[i].Superseded = f.replacement(files[i].Name, files[i].Version)
	}
	return files
}

// brief leaves out of a label what only the file's own reads show.
func (r *Replacement) brief() *Replacement {
	if r == nil {
		return nil
	}
	out := *r
	out.Why, out.By = "", ""
	return &out
}

func (t *Tx) mark(id string, number int) (Supersession, bool) {
	return fetch[Supersession](t, "SELECT data FROM initiative_supersessions WHERE id=? AND initiative=?", number, id)
}

// addMark stores m under the next number and returns it.
func (t *Tx) addMark(id string, m Supersession) Supersession {
	t.mustWrite()
	if t.err == nil {
		t.fail(t.q.QueryRowContext(t.ctx, "SELECT COALESCE(MAX(id), 0)+1 FROM initiative_supersessions").Scan(&m.ID))
	}
	t.exec("INSERT INTO initiative_supersessions(id,initiative,name,version,replacement,data) VALUES(?,?,?,?,?,?)", m.ID, id, m.Name, m.Version, m.With, t.encode(m))
	return m
}

func (t *Tx) undoMark(m Supersession) {
	t.mustWrite()
	t.exec("UPDATE initiative_supersessions SET undone=1,data=? WHERE id=?", t.encode(m), m.ID)
}
