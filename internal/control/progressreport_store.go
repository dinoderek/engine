package control

import (
	"database/sql"
	"slices"
	"strings"
	"time"
)

// attemptEndedSchema indexes the ended attempts by when they ended, so a
// report finds a period's sessions without reading every attempt.
const attemptEndedSchema = `CREATE INDEX IF NOT EXISTS attempts_ended ON attempts(julianday(json_extract(data,'$.ended'))) WHERE state='ended';
`

// progressKinds are the kinds of update a report reads.
var progressKinds = []string{"state", MergeMerged, KindIntegrated, KindFinished, "complete-external", KindOverride, KindDelivered, "run", "execution-ended",
	"ask", "decision", MergeTurn, MergeRefused, KindIntegrateTurn, KindIntegrateRefused}

// firstUpdateAt is the ID of the first update at or after at, or one past the
// last. IDs follow time, so it takes a handful of lookups, and needs no index
// on the time of every update.
func (t *Tx) firstUpdateAt(at time.Time) int {
	last, _ := fetch[Update](t, "SELECT data FROM updates ORDER BY id DESC LIMIT 1")
	low, high := 1, last.ID+1
	for low < high && t.err == nil {
		middle := low + (high-low)/2
		// An ID may be missing: the next one says as much.
		u, _ := fetch[Update](t, "SELECT data FROM updates WHERE id>=? ORDER BY id LIMIT 1", middle)
		if u.At.Before(at) {
			low = u.ID + 1
		} else {
			high = middle
		}
	}
	return low
}

// progressUpdates are the updates a report reads (progressKinds) numbered
// from first up to, not including, end, oldest first.
func (t *Tx) progressUpdates(first, end int) []Update {
	return fetchAll[Update](t, "SELECT data FROM updates WHERE id>=? AND id<? AND kind IN (SELECT value FROM json_each(?)) AND "+liveUpdate+" ORDER BY id",
		first, end, idList(progressKinds))
}

// attemptsSince are the attempts not ended before from, by ID. Those ended
// are read a second early: their index rounds its times.
func (t *Tx) attemptsSince(from time.Time) []Attempt {
	out := append(t.UnendedAttempts(), fetchAll[Attempt](t, "SELECT data FROM attempts WHERE state='ended' AND "+workAttempt+" AND "+live("item")+
		" AND julianday(json_extract(data,'$.ended'))>=julianday(?)", from.UTC().Add(-time.Second).Format(timeLayout))...)
	slices.SortFunc(out, func(a, b Attempt) int { return compareIDs(a.ID, b.ID) })
	return slices.DeleteFunc(out, func(at Attempt) bool { return at.State == "ended" && at.Ended.Before(from) })
}

// upgradesUntil are the upgrade runs that started from from to to, and the
// last before them.
func (t *Tx) upgradesUntil(from, to time.Time) []UpgradeRun {
	return fetchAll[UpgradeRun](t, "SELECT data FROM upgrades WHERE start>=COALESCE((SELECT MAX(start) FROM upgrades WHERE start<=?1), ?1)"+
		" AND start<=?2 ORDER BY start", from.UTC().Format(timeLayout), to.UTC().Format(timeLayout))
}

// outagesUntil are the outages that started from from to to, and the last
// before them.
func (t *Tx) outagesUntil(from, to time.Time) []Outage {
	return fetchAll[Outage](t, "SELECT data FROM outages WHERE start>=COALESCE((SELECT MAX(start) FROM outages WHERE start<=?1), ?1)"+
		" AND start<=?2 ORDER BY start", from.UTC().Format(timeLayout), to.UTC().Format(timeLayout))
}

// slotHosts are the hosts with a slot record from from to to, and those a
// pass still reads, by name.
func (t *Tx) slotHosts(from, to time.Time) []string {
	var out []string
	for host := range t.SlotsNow() {
		out = append(out, host)
	}
	t.rows(func(rows *sql.Rows) error {
		var host string
		err := rows.Scan(&host)
		out = append(out, host)
		return err
	}, "SELECT DISTINCT host FROM slot_use WHERE at>=? AND at<=?", from.UTC().Format(timeLayout), to.UTC().Format(timeLayout))
	slices.Sort(out)
	return slices.Compact(out)
}

// slotUsesHeard are host's last record before at that a pass read, and the last
// that its host answered for, oldest first.
func (t *Tx) slotUsesHeard(host string, at time.Time) []SlotUse {
	const last = "SELECT at, data FROM slot_use WHERE host=?1 AND at=(SELECT MAX(at) FROM slot_use WHERE host=?1 AND at<?2" +
		" AND (json_extract(data,'$.unread') IS NULL OR json_extract(data,'$.idle.code')=?3)"
	return fetchAll[SlotUse](t, "SELECT data FROM ("+last+") UNION "+last+" AND json_extract(data,'$.unreachable') IS NULL)) ORDER BY at",
		host, at.UTC().Format(timeLayout), IdleOther)
}

// gateRunsBetween counts the gate runs that started from from until to, in
// every repository.
func (t *Tx) gateRunsBetween(from, to time.Time) int {
	n, _ := fetch[int](t, "SELECT CAST(COUNT(*) AS TEXT) FROM items i CROSS JOIN gate_runs g ON g.repo=i.id AND g.started>=? AND g.started<?"+
		" WHERE i.kind='repo'", from.UTC().Format(timeLayout), to.UTC().Format(timeLayout))
	return n
}

// incidentsActive are the recovery incidents still open or closed since from.
func (t *Tx) incidentsActive(from time.Time) []Incident {
	return append(t.listedIncidents(), fetchAll[Incident](t, "SELECT data FROM incidents WHERE state='closed' AND "+live("target")+
		" AND julianday(json_extract(data,'$.closed'))>=julianday(?)", from.UTC().Add(-time.Second).Format(timeLayout))...)
}

// runBefore reports whether plan was run, not only made to wait, before
// update id: a later run resumes it.
func (t *Tx) runBefore(plan string, id int) bool {
	for u := range t.scan("SELECT data FROM updates WHERE id>? AND item=? AND kind='run' AND id<? ORDER BY id LIMIT ?", 0, plan, id) {
		if startsPlan(u) {
			return true
		}
	}
	return false
}

// doneBefore reports whether item was done before update end.
func (t *Tx) doneBefore(item string, end int) bool {
	_, ok := fetch[Update](t, "SELECT data FROM updates WHERE item=? AND id<? AND json_extract(data,'$.snapshot.state')='done' ORDER BY id DESC LIMIT 1", item, end)
	return ok
}

// failedBefore reports whether task had already failed, as its last change of
// state before update id left it.
func (t *Tx) failedBefore(task string, id int) bool {
	u, _ := fetch[Update](t, "SELECT data FROM updates WHERE item=? AND id<? AND kind IN ('state','execution-ended') ORDER BY id DESC LIMIT 1", task, id)
	return u.Snapshot != nil && u.Snapshot.State == "failed"
}

// startsPlan reports whether u, a plan's run, started it: one that waits on
// others says so, and starts once they are done.
func startsPlan(u Update) bool { return !strings.Contains(u.Body, " (waiting on ") }
