package control

import (
	"database/sql"

	"github.com/dinoderek/engine/internal/gate"
)

const (
	NoCompletedPlan      = "no-completed-plan"
	CompletedWithoutRuns = "completed-without-runs"
	SummaryOnly          = "summary-only"
)

type RepoAdoption struct {
	Repo   string         `json:"repo"`
	Slug   string         `json:"slug"`
	Plan   string         `json:"plan,omitempty"`
	Detail string         `json:"detail,omitempty"`
	Routes map[string]int `json:"routes"`
	Lanes  []LaneAdoption `json:"lanes"`
}

type LaneAdoption struct {
	Lane    string                    `json:"lane"`
	Highest string                    `json:"highest"`
	Levels  map[string]map[string]int `json:"levels"`
}

// The first done snapshot is the completion event. Later messages about
// that plan also carry done snapshots and cannot promote an older plan.
func (t *Tx) adoption(repo string) RepoAdoption {
	item, _ := t.Item(repo)
	out := RepoAdoption{Repo: repo, Slug: item.Slug, Routes: map[string]int{}, Lanes: []LaneAdoption{}}
	t.rows(func(rows *sql.Rows) error { return rows.Scan(&out.Plan) }, `SELECT p.id FROM items p INDEXED BY items_repo
 WHERE p.repo=? AND p.kind='plan' AND p.state='done'
 ORDER BY (SELECT min(u.id) FROM updates u INDEXED BY updates_item WHERE u.item=p.id
 AND json_extract(u.data,'$.snapshot.state')='done') DESC, CAST(substr(p.id,2) AS INTEGER) DESC LIMIT 1`, repo)
	if out.Plan == "" {
		out.Detail = NoCompletedPlan
		return out
	}
	t.countAdoption(&out)
	switch {
	case len(out.Routes) == 0:
		out.Detail = CompletedWithoutRuns
	case len(out.Routes) == 1 && out.Routes[ArrivalSummary] > 0:
		out.Detail = SummaryOnly
	}
	return out
}

// The repository/run primary key counts each surviving arrival once.
// Aggregate routes before expanding lanes, including runs with no lanes.
func (t *Tx) countAdoption(out *RepoAdoption) {
	t.rows(func(rows *sql.Rows) error {
		var lane, level, route string
		var count int
		if err := rows.Scan(&lane, &level, &route, &count); err != nil {
			return err
		}
		if lane == "" {
			out.Routes[route] = count
			return nil
		}
		n := len(out.Lanes)
		if n == 0 || out.Lanes[n-1].Lane != lane {
			out.Lanes = append(out.Lanes, LaneAdoption{Lane: lane, Levels: map[string]map[string]int{}})
		}
		l := &out.Lanes[len(out.Lanes)-1]
		if l.Highest == "" || level == gate.LevelCoverage || l.Highest == gate.LevelLane {
			l.Highest = level
		}
		if l.Levels[level] == nil {
			l.Levels[level] = map[string]int{}
		}
		l.Levels[level][route] = count
		return nil
	}, `WITH selected AS MATERIALIZED (
 SELECT g.repo,g.run,json_extract(g.data,'$.arrival') route FROM gate_runs g
 CROSS JOIN items t ON t.id=json_extract(g.data,'$.task')
 WHERE g.repo=? AND t.repo=g.repo AND t.kind='task' AND t.plan=?)
 SELECT '' lane,'' level,route,count(*) FROM selected GROUP BY route
 UNION ALL SELECT json_extract(r.data,'$.name') lane,json_extract(r.data,'$.level') level,s.route,count(DISTINCT s.run)
 FROM selected s CROSS JOIN gate_rows r INDEXED BY gate_rows_run ON r.repo=s.repo AND r.run=s.run
 WHERE r.kind='lane' GROUP BY 1,2,3 ORDER BY 1,2,3`, out.Repo, out.Plan)
}
