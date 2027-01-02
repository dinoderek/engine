package control

import "slices"

// linked is the initiative a plan's row points to, or NULL. It never parses a
// row that is not JSON, as waiting does not.
const linked = "CASE WHEN json_valid(data) THEN json_extract(data, '$.initiative.id') END"

// initiativeSchema keeps every brief an initiative had, its findings and what
// is known of its session, and indexes the plans that point to an initiative.
const initiativeSchema = recordSchema + supersessionSchema + roundSchema + roundAlertSchema + pageSchema + `CREATE TABLE IF NOT EXISTS initiative_briefs (initiative TEXT NOT NULL, version INTEGER NOT NULL,
 data TEXT NOT NULL, PRIMARY KEY(initiative, version)) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS initiative_findings (id INTEGER PRIMARY KEY, initiative TEXT NOT NULL, data TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS initiative_findings_of ON initiative_findings(initiative, id);
CREATE TABLE IF NOT EXISTS initiative_sessions (initiative TEXT PRIMARY KEY, data TEXT NOT NULL) WITHOUT ROWID;
` + "CREATE INDEX IF NOT EXISTS items_initiative ON items(" + linked + ") WHERE " + linked + " IS NOT NULL;\n"

// work is the condition that a row of items is not an initiative, and
// workAttempt that a row of attempts is not one's, nor an assignment's. Every
// query that lists items or attempts of any kind carries one: neither is a plan
// or a task, and no pass coordinates it.
const (
	work        = "kind<>'" + KindInitiative + "'"
	workAttempt = "substr(item, 1, 1) NOT IN ('" + initiativePrefix + "','" + assignmentPrefix + "')"
)

// PlansOfInitiative are the plans and ideas linked to initiative that are not
// deleted, in its order.
func (t *Tx) PlansOfInitiative(initiative string) []Item {
	return slices.DeleteFunc(t.slotsOf(initiative), func(p Item) bool { return p.Deleted != nil })
}

// slotsOf are the plans and ideas linked to initiative in its order, the
// deleted ones in the places they had.
func (t *Tx) slotsOf(initiative string) []Item {
	return fetchAll[Item](t, "SELECT data FROM items INDEXED BY items_initiative WHERE "+linked+"=? AND "+linked+" IS NOT NULL"+
		" ORDER BY json_extract(data, '$.initiative.order'), CAST(substr(id, 2) AS INTEGER)", initiative)
}

// PutBrief stores b as the brief initiative has from b.Version on.
func (t *Tx) PutBrief(initiative string, b Brief) {
	t.mustWrite()
	t.exec("INSERT OR REPLACE INTO initiative_briefs(initiative,version,data) VALUES(?,?,?)", initiative, b.Version, t.encode(b))
}

// BriefAt is the brief initiative had at version.
func (t *Tx) BriefAt(initiative string, version int) (Brief, bool) {
	return fetch[Brief](t, "SELECT data FROM initiative_briefs WHERE initiative=? AND version<=? ORDER BY version DESC LIMIT 1", initiative, version)
}

// Briefs are every brief initiative had, without their text, oldest first.
func (t *Tx) Briefs(initiative string) []Brief {
	return fetchAll[Brief](t, "SELECT json_remove(data, '$.body') FROM initiative_briefs WHERE initiative=? ORDER BY version", initiative)
}

// AddInitiativeFinding stores f under the next number and returns it.
func (t *Tx) AddInitiativeFinding(f InitiativeFinding) InitiativeFinding {
	t.mustWrite()
	if t.err == nil {
		t.fail(t.q.QueryRowContext(t.ctx, "SELECT COALESCE(MAX(id), 0)+1 FROM initiative_findings").Scan(&f.ID))
	}
	t.PutInitiativeFinding(f)
	return f
}

// PutInitiativeFinding stores f under its number.
func (t *Tx) PutInitiativeFinding(f InitiativeFinding) {
	t.mustWrite()
	t.exec("INSERT OR REPLACE INTO initiative_findings(id,initiative,data) VALUES(?,?,?)", f.ID, f.Initiative, t.encode(f))
}

// InitiativeFinding is the finding with this number.
func (t *Tx) InitiativeFinding(id int) (InitiativeFinding, bool) {
	return fetch[InitiativeFinding](t, "SELECT data FROM initiative_findings WHERE id=?", id)
}

// OpenFindingsOf are the findings on initiative that are not closed, oldest
// first.
func (t *Tx) OpenFindingsOf(initiative string) []InitiativeFinding {
	return fetchAll[InitiativeFinding](t, "SELECT data FROM initiative_findings WHERE initiative=? AND json_extract(data, '$.closed') IS NULL ORDER BY id", initiative)
}
