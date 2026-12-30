package control

import "time"

// StuckAlert is the last alert sent for a stuck entry, by the entry's ID, or
// for an Alert, by its. It is kept past its clearing for as long as it holds back the next one.
type StuckAlert struct {
	ID      string `json:"id"`
	Message int64  `json:"message"`
	Text    string `json:"text"`
	// Covers are the entries told in this message, by ID, when it groups
	// them by cause (Alerts); none is the entry of its own ID alone.
	Covers []string `json:"covers,omitempty"`
	// Cleared is when the entry was first seen gone, zero while it stands.
	Cleared time.Time `json:"cleared,omitzero"`
	// Settled is whether the message says so.
	Settled bool `json:"settled,omitempty"`
}

const stuckAlertSchema = "CREATE TABLE IF NOT EXISTS telegram_stuck (id TEXT PRIMARY KEY, data TEXT NOT NULL) WITHOUT ROWID;\n"

// StuckAlerts are the alerts kept, by ID.
func (t *Tx) StuckAlerts() []StuckAlert {
	return fetchAll[StuckAlert](t, "SELECT data FROM telegram_stuck ORDER BY id")
}

// SaveStuckAlert records an alert in place of the one with its ID.
func (t *Tx) SaveStuckAlert(a StuckAlert) {
	t.exec("INSERT OR REPLACE INTO telegram_stuck(id,data) VALUES(?,?)", a.ID, t.encode(a))
}

// DropStuckAlert forgets the alert with this ID.
func (t *Tx) DropStuckAlert(id string) {
	t.exec("DELETE FROM telegram_stuck WHERE id=?", id)
}
