package control

import (
	"regexp"
	"time"
)

// UpgradeTitles is the most change titles an upgrade's record holds, and
// upgradeTitleMax the most characters of each.
const (
	UpgradeTitles   = 50
	upgradeTitleMax = 200
)

// UpgradeRun is one `engine upgrade` run, kept for good. Its end stays zero
// when it was never recorded.
type UpgradeRun struct {
	UpgradeRecord
	// Before and After are the commits of the server's engine before the run
	// and of its target; Before is empty when the run could not read it.
	Before string `json:"before,omitempty"`
	After  string `json:"after,omitempty"`
	// Titles are the newest changes between them, newest first, and Changes
	// how many there are in all.
	Titles  []string `json:"titles,omitempty"`
	Changes int      `json:"changes,omitempty"`
}

// recordsSchema creates the tables of upgrade runs and server outages when
// absent: one row each, its start in timeLayout so text order is time order.
// Neither is ever swept.
const recordsSchema = `CREATE TABLE IF NOT EXISTS upgrades (start TEXT PRIMARY KEY, data TEXT NOT NULL) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS outages (start TEXT PRIMARY KEY, data TEXT NOT NULL) WITHOUT ROWID;
`

var upgradeCommitRe = regexp.MustCompile(`^[0-9a-f]{7,40}$`)

// markable refuses a start's or end's request that says anything but what
// the run changes.
func (u UpgradeRequest) markable() error {
	if u.Run != "" || len(u.Hosts) > 0 {
		return problem(400, "only the upgrade op's release takes a run or hosts")
	}
	for _, commit := range []string{u.Before, u.Commit} {
		if commit != "" && !upgradeCommitRe.MatchString(commit) {
			return problem(400, "an upgrade's commits are 7 to 40 hex digits")
		}
	}
	if len(u.Titles) > UpgradeTitles || u.Changes < len(u.Titles) {
		return problem(400, "an upgrade names at most %d titles, and counts every change", UpgradeTitles)
	}
	for _, title := range u.Titles {
		if err := shortLine("a change's title", title, upgradeTitleMax); err != nil {
			return err
		}
	}
	return nil
}

// recordRun stores the run that u marks, with what the request says it
// changes; what an earlier mark said stays unless this one says it too.
func recordRun(tx *Tx, u UpgradeRecord, r *UpgradeRequest) {
	// A run whose start an older server marked has no row until its end.
	run, _ := tx.upgradeRun(u.Start)
	run.UpgradeRecord = u
	if r != nil {
		if r.Before != "" {
			run.Before = r.Before
		}
		if r.Commit != "" {
			run.After = r.Commit
		}
		if r.Changes > 0 {
			run.Titles, run.Changes = r.Titles, r.Changes
		}
	}
	tx.mustWrite()
	tx.exec("INSERT OR REPLACE INTO upgrades(start,data) VALUES(?,?)", u.Start.UTC().Format(timeLayout), tx.encode(run))
}

func (t *Tx) upgradeRun(start time.Time) (UpgradeRun, bool) {
	return fetch[UpgradeRun](t, "SELECT data FROM upgrades WHERE start=?", start.UTC().Format(timeLayout))
}

// UpgradeRuns are the runs that started from from to to, both included,
// oldest first.
func (t *Tx) UpgradeRuns(from, to time.Time) []UpgradeRun {
	return fetchAll[UpgradeRun](t, "SELECT data FROM upgrades WHERE start>=? AND start<=? ORDER BY start",
		from.UTC().Format(timeLayout), to.UTC().Format(timeLayout))
}

// Outage is a stretch in which the server did not run: from the coordinator's
// last known moment to the start of the pass that found the gap.
type Outage struct {
	Start time.Time `json:"start"`
	End   time.Time `json:"end"`
	// Upgrade is the start of the upgrade run whose outage it is, zero for
	// one no upgrade explains.
	Upgrade time.Time `json:"upgrade,omitzero"`
}

// putOutage stores the outage from start to end, as the newest upgrade's
// when the two overlap.
func (t *Tx) putOutage(start, end time.Time) {
	t.mustWrite()
	o := Outage{Start: start.UTC(), End: end.UTC()}
	if u := t.Upgrade(); !u.Start.IsZero() && u.Start.Before(end) && u.until().After(start) {
		o.Upgrade = u.Start
	}
	t.exec("INSERT OR REPLACE INTO outages(start,data) VALUES(?,?)", o.Start.Format(timeLayout), t.encode(o))
}

// Outages are the server's outages that started from from to to, both
// included, oldest first.
func (t *Tx) Outages(from, to time.Time) []Outage {
	return fetchAll[Outage](t, "SELECT data FROM outages WHERE start>=? AND start<=? ORDER BY start",
		from.UTC().Format(timeLayout), to.UTC().Format(timeLayout))
}
