package control

import (
	"cmp"
	"encoding/base64"
	"encoding/json"
	"slices"
	"time"

	"github.com/dinoderek/engine/internal/gate"
)

// The gate-report views: the selected runs, the slowest measurements, one
// measurement's trend, and stragglers.
const (
	ReportCoverage   = "coverage"
	ReportAdoption   = "adoption"
	ReportRuns       = "runs"
	ReportSlow       = "slow"
	ReportTrend      = "trend"
	ReportStragglers = "stragglers"
)

// The missing-data reasons a gate report gives for a lane or measurement
// it has no detail of, never reading an absent row as zero: the lane
// reached level lane; a report it declared was missing or unreadable; its
// test rows passed their retention; or the lane has detail but no row of
// this measurement.
const (
	DetailLaneOnly      = "lane-only"
	DetailReportMissing = "report-missing"
	DetailTestsExpired  = "tests-expired"
	DetailNotMeasured   = "not-measured"
)

const (
	// GateReportLimit is how many runs a gate-report selects unless it
	// asks for another number, of 1–MaxGateReportLimit.
	GateReportLimit    = 20
	MaxGateReportLimit = 100
	// SlowTop is how many measurements of each kind the slow view ranks.
	SlowTop = 15
	// gateReportPage bounds a page's entries, and the scopes they cite, in
	// encoded bytes; the rest of the reply fits in the remaining 64 KiB of
	// its 1 MiB, as its key, JSON-encoded, and its host are bounded by
	// maxReportKey and maxReportHost; the reply holds each at most twice.
	gateReportPage = 1<<20 - 64<<10
	maxReportKey   = 8 << 10
	maxReportHost  = 255
)

// GateReportRequest is a gate-report's selection: its view (runs when
// empty), the trend view's measurement key, the host whose runs it selects
// (all when empty), and a cursor from an earlier page's Next.
type GateReportRequest struct {
	DefaultBranch string `json:"default_branch,omitempty"`
	View          string `json:"view,omitempty"`
	Key           string `json:"key,omitempty"`
	Host          string `json:"host,omitempty"`
	Cursor        string `json:"cursor,omitempty"`
}

// GateReport is a page of a gate-report: the repository, its selection,
// Window, how many runs the selection holds, and the view's entries, its
// list present even when empty. Scopes are the lane and package sets its
// entries cite; Limited counts the window's runs with lanes lacking detail,
// by reason. Next, when set, continues the page; Omitted counts entries
// too large for any page, left out.
type GateReport struct {
	Repo          string           `json:"repo"`
	View          string           `json:"view"`
	Key           string           `json:"key,omitempty"`
	Host          string           `json:"host,omitempty"`
	Limit         int              `json:"limit"`
	Window        int              `json:"window"`
	DefaultBranch string           `json:"default_branch,omitempty"`
	Detail        string           `json:"detail,omitempty"`
	Coverage      []CoverageEntry  `json:"coverage,omitzero"`
	Adoption      []RepoAdoption   `json:"adoption,omitzero"`
	Runs          []ReportRun      `json:"runs,omitzero"`
	Slow          []SlowEntry      `json:"slow,omitzero"`
	Trend         []TrendPoint     `json:"trend,omitzero"`
	Stragglers    []StragglerEntry `json:"stragglers,omitzero"`
	Scopes        []ReportScope    `json:"scopes,omitempty"`
	Limited       []LimitedDetail  `json:"limited,omitempty"`
	Next          string           `json:"next,omitempty"`
	Omitted       int              `json:"omitted,omitempty"`
}

// ReportRun is one run of the runs view, judged as gate-runs judges it.
// StartLoad and PeakLoad are load per CPU, null when unknown.
type ReportRun struct {
	Started      time.Time    `json:"started"`
	Run          string       `json:"run"`
	Host         string       `json:"host"`
	Task         string       `json:"task,omitempty"`
	Result       string       `json:"result"`
	Seconds      float64      `json:"seconds"`
	Arrival      string       `json:"arrival"`
	Lanes        []ReportLane `json:"lanes"`
	BaselineRuns int          `json:"baseline_runs"`
	WarmingUp    bool         `json:"warming_up,omitempty"`
	Drift        []gate.Drift `json:"drift,omitempty"`
	Sealed       bool         `json:"sealed"`
	StartLoad    *float64     `json:"start_load"`
	PeakLoad     *float64     `json:"peak_load"`
	Overlaps     int          `json:"overlaps"`
}

// ReportLane is a run's lane: its level, result and seconds, and why it
// lacks test detail, if it does.
type ReportLane struct {
	Name    string  `json:"name"`
	Level   string  `json:"level"`
	Result  string  `json:"result"`
	Seconds float64 `json:"seconds"`
	Detail  string  `json:"detail,omitempty"`
}

// SlowEntry is one measurement of the slow view: its median seconds over
// Samples passing observations in passing runs of one host and scope.
// LaneOnly marks a lane whose packages the scope does not know.
type SlowEntry struct {
	Key      string  `json:"key"`
	Kind     string  `json:"kind"`
	Lane     string  `json:"lane,omitempty"`
	Name     string  `json:"name,omitempty"`
	Host     string  `json:"host"`
	Scope    string  `json:"scope"`
	LaneOnly bool    `json:"lane_only,omitempty"`
	Median   float64 `json:"median"`
	Samples  int     `json:"samples"`
}

// TrendPoint is one run of the trend view that ran the key's lane: its
// context, its measurement's seconds and result, or null seconds and the
// reason, and whether its host or scope differs from the point before.
type TrendPoint struct {
	Started      time.Time `json:"started"`
	Run          string    `json:"run"`
	Host         string    `json:"host"`
	Task         string    `json:"task,omitempty"`
	RunResult    string    `json:"run_result"`
	Scope        string    `json:"scope"`
	ScopeChanged bool      `json:"scope_changed,omitempty"`
	Seconds      *float64  `json:"seconds"`
	Result       string    `json:"result,omitempty"`
	Detail       string    `json:"detail,omitempty"`
}

// StragglerEntry is one straggler: a run's passing measurement against
// Reference, the lower quartile of Samples earlier comparable runs, with
// the run's load per CPU (null when unknown) and overlaps.
type StragglerEntry struct {
	Key       string    `json:"key"`
	Kind      string    `json:"kind"`
	Lane      string    `json:"lane,omitempty"`
	Name      string    `json:"name,omitempty"`
	Run       string    `json:"run"`
	Started   time.Time `json:"started"`
	Host      string    `json:"host"`
	Task      string    `json:"task,omitempty"`
	Seconds   float64   `json:"seconds"`
	Reference float64   `json:"reference"`
	Samples   int       `json:"samples"`
	StartLoad *float64  `json:"start_load"`
	PeakLoad  *float64  `json:"peak_load"`
	Overlaps  int       `json:"overlaps"`
}

// ReportScope is a lane and package set comparable runs share: its counted
// lanes and, for each with package rows, how many packages. A lane absent
// from Packages has an unknown package set.
type ReportScope struct {
	ID       string         `json:"id"`
	Lanes    string         `json:"lanes"`
	Packages map[string]int `json:"packages,omitempty"`
}

// LimitedDetail is how many of the window's runs had a lane lacking detail
// for Reason.
type LimitedDetail struct {
	Reason string `json:"reason"`
	Runs   int    `json:"runs"`
}

// reportCursor is a page's continuation: the selection that issued it,
// the newest run of its window, which later pages keep, and the offset of
// the next entry.
type reportCursor struct {
	Repo    string    `json:"r"`
	View    string    `json:"v"`
	Key     string    `json:"k,omitempty"`
	Host    string    `json:"h,omitempty"`
	Limit   int       `json:"n"`
	Started time.Time `json:"s"`
	Run     string    `json:"i"`
	Branch  string    `json:"b,omitempty"`
	Batch   int       `json:"a,omitempty"`
	Offset  int       `json:"o"`
}

func (c reportCursor) encode() string {
	b, _ := json.Marshal(c)
	return base64.RawURLEncoding.EncodeToString(b)
}

// reportQuery is a validated gate-report request.
type reportQuery struct {
	repo   Item
	view   string
	key    gate.Key
	branch string
	host   string
	limit  int
	cursor *reportCursor
}

// reportFields refuses a report selection on any operation but
// gate-report or gate-adoption.
func reportFields(r Request) error {
	if r.Report != nil && r.Op != "gate-report" && r.Op != "gate-adoption" {
		return problem(400, "only gate-report or gate-adoption takes a report selection")
	}
	return nil
}

// reportQueryOf validates r against repo: a known view, a key the trend
// view needs and no other takes, a bounded host, a limit of
// 1–MaxGateReportLimit, and a cursor this repository and selection issued.
func reportQueryOf(repo Item, r Request) (reportQuery, error) {
	var sel GateReportRequest
	if r.Report != nil {
		sel = *r.Report
	}
	q := reportQuery{repo: repo, view: cmp.Or(sel.View, ReportRuns), branch: sel.DefaultBranch, host: sel.Host, limit: cmp.Or(r.Limit, GateReportLimit)}
	if r.Op == "gate-adoption" {
		if sel.View != "" || r.ID != "" || sel.Host != "" {
			return q, problem(400, "gate-adoption takes only limit and cursor")
		}
		q.view = ReportAdoption
	}
	switch {
	case q.view == ReportCoverage && (sel.Host != "" || !validReportBranch(sel.DefaultBranch)):
		return q, problem(400, "invalid coverage branch or host")
	case q.view != ReportCoverage && sel.DefaultBranch != "":
		return q, problem(400, "only coverage takes a default branch")
	case r.Op != "gate-adoption" && !slices.Contains([]string{ReportRuns, ReportSlow, ReportTrend, ReportStragglers, ReportCoverage}, q.view):
		return q, problem(400, "a gate-report view is runs, slow, trend or stragglers, or coverage")
	case r.Limit < 0 || r.Limit > MaxGateReportLimit:
		return q, problem(400, "a gate-report limit is 1–%d", MaxGateReportLimit)
	case len(sel.Host) > maxReportHost:
		return q, problem(400, "a gate-report host is at most %d bytes", maxReportHost)
	case (sel.Key != "") != (q.view == ReportTrend):
		return q, problem(400, "the trend view, and only it, takes a measurement key")
	case len(Encode(sel.Key)) > maxReportKey:
		return q, problem(400, "a measurement key is at most %d bytes as a JSON string", maxReportKey)
	}
	if q.view == ReportTrend {
		key, err := gate.ParseKey(sel.Key)
		if err != nil {
			return q, problem(400, "invalid measurement key %q: %v", sel.Key, err)
		}
		q.key = key
	}
	if sel.Cursor != "" {
		c, err := cursorOf(sel.Cursor, q, sel.Key)
		if err != nil {
			return q, err
		}
		q.cursor = &c
	}
	return q, nil
}

// cursorOf decodes text, refusing one that is malformed or that another
// repository, view or selection issued.
func cursorOf(text string, q reportQuery, key string) (reportCursor, error) {
	var c reportCursor
	b, err := base64.RawURLEncoding.DecodeString(text)
	if err == nil {
		err = json.Unmarshal(b, &c)
	}
	switch {
	case err != nil || c.Offset < 1 || c.Run == "" || c.Batch < 0 || c.Batch > 1<<30:
		return c, problem(400, "invalid gate-report cursor")
	case c.Repo != q.repo.ID:
		return c, problem(400, "this gate-report cursor is for another repository")
	case c.Branch != q.branch || c.View != q.view || c.Key != key || c.Host != q.host || c.Limit != q.limit:
		return c, problem(400, "this gate-report cursor is for another view or selection; repeat its view, key, host and limit")
	}
	return c, nil
}

// readGateReport is gate-report, the operator's timing report of one
// repository, named by its ID or slug: a page of the view over the
// selected runs, newest by start then run ID, on the host when one is
// named.
func (s Service) readGateReport(tx *Tx, a Actor, r Request) (Response, error) {
	if err := operator(a); err != nil {
		return Response{}, err
	}
	if r.Op == "gate-adoption" {
		return s.readPortfolio(tx, Item{}, r)
	}
	repo, ok := tx.Item(r.ID)
	if !ok || repo.Kind != "repo" {
		if repo, ok = tx.RepoBySlug(r.ID); !ok {
			return Response{}, problem(404, "no repository %s is registered", r.ID)
		}
	}
	if r.Report != nil && r.Report.View == ReportCoverage {
		return s.readPortfolio(tx, repo, r)
	}
	q, err := reportQueryOf(repo, r)
	if err != nil {
		return Response{}, err
	}
	var window []StoredGateRun
	if q.cursor != nil {
		window = tx.GateRunWindow(repo.ID, q.host, q.cursor.Started, q.cursor.Run, q.limit)
	} else {
		window = tx.GateRunWindow(repo.ID, q.host, time.Time{}, "", q.limit)
	}
	rep := newReporter(tx, s.now(), q, window)
	out := rep.page(s.reportPage)
	return Response{Report: &out}, nil
}
