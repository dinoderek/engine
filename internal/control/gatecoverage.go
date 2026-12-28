package control

import (
	"cmp"
	"database/sql"
	"strings"
	"unicode"

	"github.com/dinoderek/engine/internal/gate"
)

const (
	NoBranch    = "no-default-branch"
	NoBaseline  = "no-baseline"
	NoTaskTotal = "no-task-measurement"
)

// CoverageEntry is a default series point (Task empty) or one task's
// comparison. Detail explains a missing point or change.
type CoverageEntry struct {
	Task        string            `json:"task,omitempty"`
	Measurement *gate.Observation `json:"measurement,omitempty"`
	Baseline    *gate.Observation `json:"baseline,omitempty"`
	Points      *float64          `json:"points,omitempty"`
	Detail      string            `json:"detail,omitempty"`
}

func validReportBranch(b string) bool {
	if b == "" {
		return true
	}
	if len(b) > 1024 || b == "HEAD" || strings.HasPrefix(b, "-") || strings.HasSuffix(b, ".") ||
		strings.ContainsAny(b, " ~^:?*[\\") || strings.Contains(b, "..") || strings.Contains(b, "@{") || strings.IndexFunc(b, unicode.IsControl) >= 0 {
		return false
	}
	for part := range strings.SplitSeq(b, "/") {
		if part == "" || part[0] == '.' || strings.HasSuffix(part, ".lock") {
			return false
		}
	}
	return true
}

// A batch selects limit repositories, or limit tasks and limit default
// runs independently. Offset continues within a batch cut by the byte cap.
func (s Service) readPortfolio(tx *Tx, repo Item, r Request) (Response, error) {
	q, err := reportQueryOf(repo, r)
	if err != nil {
		return Response{}, err
	}
	c := reportCursor{Repo: repo.ID, View: q.view, Limit: q.limit, Branch: q.branch, Run: q.view, Offset: 1}
	if q.cursor != nil {
		c = *q.cursor
		if c.Run != q.view || !c.Started.IsZero() {
			return Response{}, problem(400, "invalid report cursor")
		}
	}
	out := GateReport{Repo: repo.ID, View: q.view, Limit: q.limit, DefaultBranch: q.branch}
	size := cmp.Or(s.reportPage, gateReportPage)
	var next int
	var more bool
	if q.view == ReportCoverage {
		entries, n, detail, rest := tx.coverageBatch(c)
		out.Window, out.Detail, more = n, detail, rest
		out.Coverage, next, out.Omitted = pageEntries(entries, c.Offset-1, size, func(CoverageEntry) int { return 0 })
	} else {
		repos := tx.reportItems(c)
		more = len(repos) > q.limit
		entries := []RepoAdoption{}
		for _, id := range repos[:min(q.limit, len(repos))] {
			entries = append(entries, tx.adoption(id))
		}
		out.Window = len(entries)
		out.Adoption, next, out.Omitted = pageEntries(entries, c.Offset-1, size, func(RepoAdoption) int { return 0 })
	}
	if next > 0 || more {
		if next == 0 {
			c.Batch += q.limit
		}
		c.Offset = next + 1
		out.Next = c.encode()
	}
	return Response{Report: &out}, nil
}

func (t *Tx) reportItems(c reportCursor) []string {
	var ids []string
	scan := func(rows *sql.Rows) error {
		var id string
		if err := rows.Scan(&id); err != nil {
			return err
		}
		ids = append(ids, id)
		return nil
	}
	if c.View == ReportAdoption {
		t.rows(scan, "SELECT id FROM items INDEXED BY items_kind WHERE kind='repo'"+byNumber+" LIMIT ? OFFSET ?", c.Limit+1, c.Batch)
	} else {
		t.rows(scan, `SELECT id FROM items INDEXED BY items_repo WHERE repo=? AND kind='task' AND `+live("items.id")+`
 ORDER BY CAST(substr(id,2) AS INTEGER) DESC,id DESC LIMIT ? OFFSET ?`, c.Repo, c.Limit+1, c.Batch)
	}
	return ids
}

type coverageWindow struct {
	tasks    map[string][]CoverageEntry
	seen     map[[3]string]bool
	series   []CoverageEntry
	defaults int
}

// Visit passing totals newest first. A task's first total wins even
// when dirty or unusable. Only later iterations can supply its baseline.
func (t *Tx) coverageBatch(c reportCursor) ([]CoverageEntry, int, string, bool) {
	ids := t.reportItems(c)
	more := len(ids) > c.Limit
	ids = ids[:min(len(ids), c.Limit)]
	w := coverageWindow{tasks: map[string][]CoverageEntry{}, seen: map[[3]string]bool{}}
	for _, id := range ids {
		w.tasks[id] = nil
	}
	t.walkCoverage(c, ids, &w)
	entries := w.series
	for _, id := range ids {
		if len(w.tasks[id]) == 0 {
			entries = append(entries, CoverageEntry{Task: id, Detail: NoTaskTotal})
		}
		entries = append(entries, w.tasks[id]...)
	}
	detail := ""
	if c.Branch == "" {
		detail = NoBranch
	} else if w.defaults == 0 {
		detail = NoBaseline
	}
	return entries, min(c.Limit, max(0, w.defaults-c.Batch)), detail, more || w.defaults > c.Batch+c.Limit
}

// Read package evidence in bounded batches. Baselines can predate the
// chart window, so the history walk has no arbitrary age cutoff.
func (t *Tx) walkCoverage(c reportCursor, ids []string, w *coverageWindow) {
	at, run := "~", ""
	for {
		runs := fetchAll[StoredGateRun](t, `SELECT g.data FROM gate_runs g INDEXED BY gate_runs_started
 WHERE g.repo=? AND (g.started,g.run)<(?,?) AND json_extract(g.data,'$.run.result')='pass'
 AND (json_extract(g.data,'$.task') IN (SELECT value FROM json_each(?))
 OR (?<>'' AND json_extract(g.data,'$.run.branch')=? AND json_extract(g.data,'$.run.dirty')=0))
 AND EXISTS(SELECT 1 FROM gate_rows r WHERE r.repo=g.repo AND r.run=g.run AND r.scope='total')
 ORDER BY g.started DESC,g.run DESC LIMIT 32`, c.Repo, at, run, idList(ids), c.Branch, c.Branch)
		if len(runs) == 0 {
			return
		}
		names := make([]string, len(runs))
		for i, r := range runs {
			names[i] = r.Run.Run
		}
		records := t.gateRecords(c.Repo, names, "kind IN ('lane','package') OR scope IN ('total','package')", "kind='package'")
		for _, r := range runs {
			obs := gate.Observations(r.Run, records[r.Run.Run])
			w.add(c, r, obs)
		}
		last := runs[len(runs)-1].Run
		at, run = last.Started.Format(timeLayout), last.Run
	}
}

func (w *coverageWindow) add(c reportCursor, r StoredGateRun, obs []gate.Observation) {
	if len(obs) == 0 {
		return
	}
	if c.Branch != "" && r.Run.Branch == c.Branch && !r.Run.Dirty {
		for i := range obs {
			if w.defaults >= c.Batch && w.defaults < c.Batch+c.Limit {
				w.series = append(w.series, CoverageEntry{Measurement: &obs[i], Detail: obs[i].Gap()})
			}
			w.match(&obs[i])
		}
		w.defaults++
	}
	if _, ok := w.tasks[r.Task]; !ok {
		return
	}
	for i, o := range obs {
		key := [3]string{r.Task, o.Lane, o.Unit}
		if w.seen[key] {
			continue
		}
		w.seen[key] = true
		reason := NoBaseline
		if c.Branch == "" {
			reason = NoBranch
		}
		w.tasks[r.Task] = append(w.tasks[r.Task], CoverageEntry{Task: r.Task, Measurement: &obs[i], Detail: cmp.Or(o.Gap(), reason)})
	}
}

func (w *coverageWindow) match(base *gate.Observation) {
	for _, entries := range w.tasks {
		for i := range entries {
			e := &entries[i]
			o := e.Measurement
			// A matching baseline with no denominator still wins.
			if e.Points != nil || e.Detail == gate.ZeroTotal || o.Gap() != "" || o.Lane != base.Lane || !base.Started.Before(o.Started) {
				continue
			}
			points, gap := o.Change(*base)
			if gap == "" || gap == gate.ZeroTotal || e.Baseline == nil || e.Detail == gate.MixedUnits && gap != gate.MixedUnits {
				e.Baseline, e.Points, e.Detail = base, points, gap
			}
		}
	}
}
