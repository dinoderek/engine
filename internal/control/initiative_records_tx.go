package control

import (
	"database/sql"
	"encoding/json"
	"time"
)

const recordSchema = `
CREATE TABLE IF NOT EXISTS initiative_files (
 initiative TEXT NOT NULL, name TEXT NOT NULL, version INTEGER NOT NULL,
 size INTEGER NOT NULL, hidden INTEGER NOT NULL DEFAULT 0, data TEXT NOT NULL,
 PRIMARY KEY(initiative,name,version)) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS initiative_parts (
 upload TEXT NOT NULL, offset INTEGER NOT NULL, initiative TEXT NOT NULL,
 size INTEGER NOT NULL, created TEXT NOT NULL, data BLOB NOT NULL,
 PRIMARY KEY(upload,offset)) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS initiative_parts_age ON initiative_parts(created);
CREATE INDEX IF NOT EXISTS initiative_parts_size ON initiative_parts(initiative,size);
CREATE TABLE IF NOT EXISTS initiative_measures (
 initiative TEXT NOT NULL, name TEXT NOT NULL, seq INTEGER NOT NULL, data TEXT NOT NULL,
 PRIMARY KEY(initiative,name,seq)) WITHOUT ROWID;
`

func (t *Tx) initiativeBytes(id string) int64 {
	return t.bytesOf("SELECT coalesce(sum(size),0) FROM initiative_files WHERE initiative=?", id)
}

func (t *Tx) stagedBytes(id string) int64 {
	return t.bytesOf("SELECT coalesce(sum(size),0) FROM initiative_parts WHERE initiative=?", id)
}

func (t *Tx) partBytes(upload string) int64 {
	return t.bytesOf("SELECT coalesce(sum(size),0) FROM initiative_parts WHERE upload=?", upload)
}

func (t *Tx) bytesOf(query, id string) int64 {
	var n int64
	if t.err == nil {
		t.fail(t.q.QueryRowContext(t.ctx, query, id).Scan(&n))
	}
	return n
}

func (t *Tx) addFilePart(id, upload string, offset int, data []byte, now time.Time) {
	t.mustWrite()
	t.exec("INSERT INTO initiative_parts(upload,offset,initiative,size,created,data) VALUES(?,?,?,?,?,?)",
		upload, offset, id, len(data), now.Format(timeLayout), data)
}

func (t *Tx) fileParts(upload string) []byte {
	var data []byte
	t.rows(func(row *sql.Rows) error {
		var part []byte
		if err := row.Scan(&part); err != nil {
			return err
		}
		data = append(data, part...)
		return nil
	}, "SELECT data FROM initiative_parts WHERE upload=? ORDER BY offset", upload)
	return data
}

func (t *Tx) clearFileParts(upload string) {
	t.mustWrite()
	t.exec("DELETE FROM initiative_parts WHERE upload=?", upload)
}

func (t *Tx) sweepFileParts(before time.Time) {
	t.mustWrite()
	t.exec("DELETE FROM initiative_parts WHERE (upload,offset) IN (SELECT upload,offset FROM initiative_parts WHERE created<? ORDER BY created LIMIT 8)", before.Format(timeLayout))
}

func (t *Tx) addInitiativeFile(id string, f InitiativeFile) {
	t.mustWrite()
	t.exec("INSERT INTO initiative_files(initiative,name,version,size,data) VALUES(?,?,?,?,?)", id, f.Name, f.Version, f.Size, t.encode(f))
}

func (t *Tx) initiativeFile(id, name string, version int) (InitiativeFile, bool) {
	var hidden bool
	var file InitiativeFile
	query := "SELECT data,hidden FROM initiative_files WHERE initiative=? AND name=? AND version=?"
	args := []any{id, name, version}
	if version == 0 {
		query = "SELECT data,hidden FROM initiative_files WHERE initiative=? AND name=? ORDER BY version DESC LIMIT 1"
		args = args[:2]
	}
	t.rows(func(row *sql.Rows) error {
		var data string
		if err := row.Scan(&data, &hidden); err != nil {
			return err
		}
		return json.Unmarshal([]byte(data), &file)
	}, query, args...)
	return file, hidden
}

func (t *Tx) initiativeFiles(id string, after RecordCursor) ([]InitiativeFile, *RecordCursor) {
	rows := fetchAll[InitiativeFile](t, "SELECT data FROM initiative_files WHERE initiative=? AND hidden=0 AND (name,version)>(?,?) ORDER BY name,version LIMIT ?", id, after.Name, after.Sequence, recordBatch)
	t.marks(id).label(rows)
	return recordPage(t, rows, maxBody, recordBatch, func(f InitiativeFile) RecordCursor { return RecordCursor{f.Name, f.Version} })
}

// newest limits a query on initiative_files f to the visible files of one
// initiative, each at its latest version.
const newest = `initiative=? AND hidden=0 AND version=(SELECT max(version) FROM initiative_files WHERE initiative=f.initiative AND name=f.name)`

// indexedFiles are the files of an initiative that have an About line, each at
// its latest version, by name, from the one after the cursor.
func (t *Tx) indexedFiles(id string, after RecordCursor) ([]InitiativeFile, *RecordCursor) {
	rows := fetchAll[InitiativeFile](t, "SELECT data FROM initiative_files f WHERE "+newest+
		" AND name>? AND json_extract(data,'$.about') IS NOT NULL ORDER BY name LIMIT ?", id, after.Name, recordBatch)
	for i, f := range t.marks(id).label(rows) {
		rows[i].Superseded = f.Superseded.brief()
	}
	return recordPage(t, rows, maxBody/2, recordBatch, func(f InitiativeFile) RecordCursor { return RecordCursor{f.Name, f.Version} })
}

// latestFiles are the visible files of id, each at its latest version, by name,
// at most limit.
func (t *Tx) latestFiles(id string, limit int) []InitiativeFile {
	return fetchAll[InitiativeFile](t, "SELECT data FROM initiative_files f WHERE "+newest+" ORDER BY name LIMIT ?", id, limit)
}

// unlistedFiles counts those that have none.
func (t *Tx) unlistedFiles(id string) int {
	return int(t.bytesOf("SELECT count(*) FROM initiative_files f WHERE "+newest+" AND json_extract(data,'$.about') IS NULL", id))
}

func (t *Tx) hideInitiativeFile(id, name string, hidden bool) {
	t.mustWrite()
	t.exec("UPDATE initiative_files SET hidden=? WHERE initiative=? AND name=?", hidden, id, name)
}

// Sequence zero holds the target. Positive sequences order the readings even
// when two arrive at the same instant.
func (t *Tx) putMeasure(id string, m Measurement) {
	t.mustWrite()
	t.exec("INSERT OR REPLACE INTO initiative_measures(initiative,name,seq,data) VALUES(?,?,?,?)", id, m.Name, m.Sequence, t.encode(m))
}

func (t *Tx) latestMeasure(id, name string) (Measurement, bool) {
	return fetch[Measurement](t, "SELECT data FROM initiative_measures WHERE initiative=? AND name=? ORDER BY seq DESC LIMIT 1", id, name)
}

func (t *Tx) measurements(id, name string, after RecordCursor) ([]Measurement, *RecordCursor) {
	const batch = 64
	query := "SELECT data FROM initiative_measures WHERE initiative=? AND (name,seq)>(?,?) ORDER BY name,seq LIMIT ?"
	args := []any{id, after.Name, after.Sequence, batch}
	if name != "" {
		query = "SELECT data FROM initiative_measures WHERE initiative=? AND name=? AND seq>? ORDER BY seq LIMIT ?"
		args = []any{id, name, after.Sequence, batch}
	}
	rows := fetchAll[Measurement](t, query, args...)
	return recordPage(t, rows, maxBody, batch, func(m Measurement) RecordCursor { return RecordCursor{m.Name, m.Sequence} })
}

func (t *Tx) measureSummaries(id string, after RecordCursor, budget int) ([]MeasureSummary, *RecordCursor) {
	rows := fetchAll[MeasureSummary](t, `SELECT json_object('name',name,'unit',json_extract(data,'$.unit'),
 'now',case when seq>0 then json_extract(data,'$.value') end,
 'at',case when seq>0 then json_extract(data,'$.at') end,
 'start',(SELECT json_extract(data,'$.value') FROM initiative_measures WHERE initiative=? AND name=m.name AND seq=1),
 'target',(SELECT json_extract(data,'$.value') FROM initiative_measures WHERE initiative=? AND name=m.name AND seq=0))
 FROM initiative_measures m WHERE initiative=? AND name>? AND seq=(SELECT max(seq) FROM initiative_measures WHERE initiative=? AND name=m.name)
 ORDER BY name LIMIT ?`, id, id, id, after.Name, id, recordBatch)
	return recordPage(t, rows, budget, recordBatch, func(m MeasureSummary) RecordCursor { return RecordCursor{Name: m.Name} })
}
