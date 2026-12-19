package control

import (
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// The sources of timeline events the server derives or fetches. Other
// sources append their own events (AppendTimeline) under names of their own.
const (
	SourceAttempt = "attempt"
	SourceUpdate  = "update"
	SourceReview  = "review"
	SourceGitHub  = "github"
)

// TimelineEvent is one event of a task's timeline. Its key is Task, Source
// and SourceID: an event is stored once, and never changes. A span, such as
// a review round or a session, has an End; one still running is Open, and
// is shown on read but never stored until it ends.
type TimelineEvent struct {
	Task     string    `json:"task"`
	Source   string    `json:"source"`
	SourceID string    `json:"source_id"`
	At       time.Time `json:"at"`
	End      time.Time `json:"end,omitzero"`
	Open     bool      `json:"open,omitempty"`
	Kind     string    `json:"kind"`
	Detail   string    `json:"detail,omitempty"`
	// Attempt is the execution the event belongs to, when one does.
	Attempt string `json:"attempt,omitempty"`
	// Phase is, on read, the task's phase when the event happened. It is
	// never stored.
	Phase string `json:"phase,omitempty"`
}

// Timeline is a task's events in order, with the phases they give it.
type Timeline struct {
	Task   string          `json:"task"`
	Events []TimelineEvent `json:"events"`
	Phases []TimelinePhase `json:"phases"`
}

// GitHubDue is a task whose GitHub times are still to fetch: due from Due,
// after Failures failed fetches.
type GitHubDue struct {
	Task     string    `json:"task"`
	Due      time.Time `json:"due"`
	Failures int       `json:"failures,omitempty"`
}

// timelineSchema creates the timeline tables when absent. Neither is ever
// swept; a due row goes once its fetch is done or abandoned.
const timelineSchema = `CREATE TABLE IF NOT EXISTS timeline (
 task TEXT NOT NULL, source TEXT NOT NULL, source_id TEXT NOT NULL, at TEXT NOT NULL, data TEXT NOT NULL,
 PRIMARY KEY(task, source, source_id)) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS timeline_due (task TEXT PRIMARY KEY, due TEXT NOT NULL, data TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS timeline_due_at ON timeline_due(due);
`

// timeLayout is a stored time column's text: UTC to the nanosecond, so that
// text order is time order.
const timeLayout = "2006-01-02T15:04:05.000000000Z"

// AppendTimeline stores e on its task's timeline, unless an event is already
// stored under its key, and reports whether it did. An event without a task,
// source, source ID, kind or time, ending before it starts, or still open
// fails the transaction.
func (t *Tx) AppendTimeline(e TimelineEvent) bool {
	t.mustWrite()
	if err := checkEvent(e); err != nil {
		t.fail(err)
		return false
	}
	if t.err != nil {
		return false
	}
	e.At, e.End, e.Phase = e.At.UTC(), e.End.UTC(), ""
	res, err := t.q.ExecContext(t.ctx, "INSERT OR IGNORE INTO timeline(task,source,source_id,at,data) VALUES(?,?,?,?,?)",
		e.Task, e.Source, e.SourceID, e.At.Format(timeLayout), t.encode(e))
	t.fail(err)
	if err != nil {
		return false
	}
	n, _ := res.RowsAffected()
	return n == 1
}

// checkEvent is what makes e unfit to store, or nil.
func checkEvent(e TimelineEvent) error {
	switch {
	case e.Task == "" || e.Source == "" || e.SourceID == "" || e.Kind == "" || e.At.IsZero():
		return fmt.Errorf("control: a timeline event needs a task, source, source id, kind and time: %+v", e)
	case !e.End.IsZero() && e.End.Before(e.At):
		return fmt.Errorf("control: timeline event %s/%s ends before it starts", e.Source, e.SourceID)
	case e.Open:
		return fmt.Errorf("control: timeline event %s/%s is still open", e.Source, e.SourceID)
	}
	return nil
}

// TimelineOf are the task's stored events, in no particular order.
func (t *Tx) TimelineOf(task string) []TimelineEvent {
	return fetchAll[TimelineEvent](t, "SELECT data FROM timeline WHERE task=?", task)
}

// TimelineHas reports whether an event is stored under the key.
func (t *Tx) TimelineHas(task, source, id string) bool {
	var n int
	if t.err == nil {
		err := t.q.QueryRowContext(t.ctx, "SELECT 1 FROM timeline WHERE task=? AND source=? AND source_id=?", task, source, id).Scan(&n)
		if !errors.Is(err, sql.ErrNoRows) {
			t.fail(err)
		}
	}
	return n == 1
}

// GitHubDueBy are the tasks whose GitHub fetch is due by now, soonest first.
func (t *Tx) GitHubDueBy(now time.Time) []GitHubDue {
	return fetchAll[GitHubDue](t, "SELECT data FROM timeline_due WHERE due<=? ORDER BY due", now.UTC().Format(timeLayout))
}

// GitHubDueOf is the task's pending GitHub fetch, if it has one.
func (t *Tx) GitHubDueOf(task string) (GitHubDue, bool) {
	return fetch[GitHubDue](t, "SELECT data FROM timeline_due WHERE task=?", task)
}

// PutGitHubDue stores the task's pending GitHub fetch.
func (t *Tx) PutGitHubDue(d GitHubDue) {
	t.mustWrite()
	d.Due = d.Due.UTC()
	t.exec("INSERT OR REPLACE INTO timeline_due(task,due,data) VALUES(?,?,?)", d.Task, d.Due.Format(timeLayout), t.encode(d))
}

// DeleteGitHubDue removes the task's pending GitHub fetch.
func (t *Tx) DeleteGitHubDue(task string) {
	t.mustWrite()
	t.exec("DELETE FROM timeline_due WHERE task=?", task)
}

// githubDue makes the task's GitHub fetch due at u, when u is the merge or
// integration that finished it: once per task, so never when it already
// has one pending or done.
func (t *Tx) githubDue(u Update) {
	if (u.Kind != MergeMerged && u.Kind != KindIntegrated) || u.Snapshot == nil || u.Snapshot.Kind != "task" || u.Snapshot.State != "done" {
		return
	}
	if _, pending := t.GitHubDueOf(u.Item); pending || t.TimelineHas(u.Item, SourceGitHub, githubFetched) {
		return
	}
	t.PutGitHubDue(GitHubDue{Task: u.Item, Due: u.At})
}
