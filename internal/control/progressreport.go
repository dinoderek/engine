package control

import (
	"cmp"
	"encoding/json"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	// OpProgress reads the progress report.
	OpProgress = "progress"
	// ProgressPeriod is the report's period when the request names none, and
	// ProgressMax the longest: 31 days, and an hour for a change of clock.
	ProgressPeriod = 24 * time.Hour
	ProgressMax    = 31*24*time.Hour + time.Hour
	// progressBytes bounds the report's size, well inside a client's bound on
	// a reply (maxBody): a larger one is drawn coarser (coarsen).
	progressBytes = maxBody * 7 / 8
)

// ProgressReport is what happened from From, included, until To, excluded.
// It holds data only: every surface words and draws it itself.
type ProgressReport struct {
	From   time.Time      `json:"from"`
	To     time.Time      `json:"to"`
	Totals ProgressTotals `json:"totals"`
	// Delivered are the work that moved, by repository.
	Delivered []ProgressRepo `json:"delivered"`
	// Events are what else happened that is worth a line, by time.
	Events []ProgressEvent `json:"events"`
	Counts ProgressCounts  `json:"counts"`
	Hosts  []ProgressHost  `json:"hosts"`
	// Coarse is, in seconds, how long a phase or an empty stretch must last to
	// be told apart in Hosts, set only when the whole would be too large.
	Coarse int `json:"coarse,omitempty"`
}

// ProgressTotals count the tasks and plans that finished in the period.
// OnMain and OnPlanBranch split Finished by where the work was at its end,
// and NoChange is what of it had no change to land.
type ProgressTotals struct {
	Finished     int `json:"finished"`
	OnMain       int `json:"on_main"`
	OnPlanBranch int `json:"on_plan_branch"`
	NoChange     int `json:"no_change,omitempty"`
	Plans        int `json:"plans"`
	OneShots     int `json:"one_shots"`
}

// ProgressCounts are the events only counted.
type ProgressCounts struct {
	Reviews    int `json:"reviews"`
	Gates      int `json:"gates"`
	Retries    int `json:"retries"`
	Recoveries int `json:"recoveries"`
}

// PeriodTime is a period's bound as a person writes it: a date (midnight
// UTC), an RFC 3339 time, or an age before now in days (30d) or hours and
// minutes (12h, 90m). Empty is no bound.
func PeriodTime(v string, now time.Time) (time.Time, bool) {
	if v == "" {
		return time.Time{}, true
	}
	if t, err := time.Parse(time.DateOnly, v); err == nil {
		return t, true
	}
	if t, err := time.Parse(time.RFC3339, v); err == nil {
		return t.UTC(), true
	}
	if days, ok := strings.CutSuffix(v, "d"); ok {
		if n, err := strconv.Atoi(days); err == nil && n > 0 {
			return now.UTC().AddDate(0, 0, -n), true
		}
	}
	if d, err := time.ParseDuration(v); err == nil && d > 0 {
		return now.UTC().Add(-d), true
	}
	return time.Time{}, false
}

// progressFields refuses until on any other operation, and an ID on this one.
func progressFields(r Request) error {
	switch {
	case r.Op != OpProgress && !r.Until.IsZero():
		return problem(400, "only progress takes until")
	case r.Op == OpProgress && r.ID != "":
		return problem(400, "progress reports every repository: it takes no ID")
	}
	return nil
}

// progressPeriod is the period a request selects as of now: until now unless
// it names an earlier end, and since ProgressPeriod before that end.
func progressPeriod(since, until, now time.Time) (from, to time.Time, err error) {
	if to = now; !until.IsZero() && until.Before(now) {
		to = until.UTC()
	}
	if from = to.Add(-ProgressPeriod); !since.IsZero() {
		from = since.UTC()
	}
	switch {
	case !from.Before(to):
		return from, to, problem(400, "the period must start before it ends, and before now")
	case to.Sub(from) > ProgressMax:
		return from, to, problem(400, "the period is at most 31 days")
	}
	return from, to, nil
}

func (s Service) readProgress(tx *Tx, a Actor, r Request) (Response, error) {
	if err := operator(a); err != nil {
		return Response{}, err
	}
	from, to, err := progressPeriod(r.Since, r.Until, s.now())
	if err != nil {
		return Response{}, err
	}
	report := newPeriodReport(tx, from, to, s.now()).report()
	report.coarsen(progressBytes)
	return Response{Progress: &report}, tx.Err()
}

// periodReport builds one report. updates are the period's updates that say
// something of it, oldest first, end the first update after it, and attempts
// those not ended before it.
type periodReport struct {
	tx            *Tx
	from, to, now time.Time
	updates       []Update
	end           int
	attempts      []Attempt
	items         map[string]Item
	timelines     map[string]Timeline
	upgrades      []UpgradeRun
	outages       []Outage
}

func newPeriodReport(tx *Tx, from, to, now time.Time) *periodReport {
	first, end := tx.firstUpdateAt(from), tx.firstUpdateAt(to)
	p := &periodReport{tx: tx, from: from, to: to, now: now, end: end,
		updates: tx.progressUpdates(first, end), attempts: tx.attemptsSince(from), items: map[string]Item{}, timelines: map[string]Timeline{}}
	for _, u := range tx.upgradesUntil(from, to) {
		if u.until().After(from) && u.Start.Before(to) {
			p.upgrades = append(p.upgrades, u)
		}
	}
	for _, o := range tx.outagesUntil(from, to) {
		if o.End.After(from) && o.Start.Before(to) {
			p.outages = append(p.outages, o)
		}
	}
	return p
}

func (p *periodReport) report() ProgressReport {
	out := ProgressReport{From: p.from, To: p.to}
	out.Totals, out.Delivered = p.work()
	sessions := p.sessions()
	uses := p.slotUses(sessions)
	out.Hosts = p.hosts(sessions, uses)
	out.Events = p.events(sessions, uses)
	out.Counts = p.counts()
	return out
}

// in reports whether at falls in the period.
func (p *periodReport) in(at time.Time) bool { return !at.Before(p.from) && at.Before(p.to) }

// item is the item with this ID, read once.
func (p *periodReport) item(id string) Item {
	it, ok := p.items[id]
	if !ok && id != "" {
		it = p.tx.item(id)
		p.items[id] = it
	}
	return it
}

// name is a plan's or task's display name.
func (p *periodReport) name(it Item) string {
	if it.ID == "" {
		return ""
	}
	return WorkName(p.item(it.Repo), it)
}

// readTimelines reads the timelines of the tasks, and the plans, that the
// attempts of the period worked on, and those items, at once.
func (p *periodReport) readTimelines(attempts []Attempt) {
	var ids []string
	for _, at := range attempts {
		ids = append(ids, at.Item)
	}
	slices.Sort(ids)
	ids = slices.Compact(ids)
	maps.Copy(p.items, p.tx.ItemsByID(ids))
	stored := map[string][]TimelineEvent{}
	for _, e := range fetchAll[TimelineEvent](p.tx, "SELECT e.data FROM json_each(?) j CROSS JOIN timeline e ON e.task=j.value", idList(ids)) {
		stored[e.Task] = append(stored[e.Task], e)
	}
	for id, r := range p.tx.timelineRecords(ids) {
		p.timelines[id] = timelineFrom(p.tx, p.item(id), stored[id], *r, p.now)
	}
}

// counts are the events only counted. A review round ends in a session of its
// task, so the period's timelines hold every one.
func (p *periodReport) counts() ProgressCounts {
	c := ProgressCounts{Gates: p.tx.gateRunsBetween(p.from, p.to)}
	for _, tl := range p.timelines {
		for _, e := range tl.Events {
			if e.Source == SourceReview && e.Kind == EventReview && p.in(e.End) {
				c.Reviews++
			}
		}
	}
	for _, u := range p.updates {
		switch u.Kind {
		case MergeTurn, MergeRefused, KindIntegrateTurn, KindIntegrateRefused:
			c.Retries++
		}
	}
	for _, i := range p.tx.incidentsActive(p.from) {
		for _, a := range i.Actions {
			if !a.Applied.IsZero() && p.in(a.Applied) {
				c.Recoveries++
			}
		}
	}
	return c
}

// coarsen drops, while the report is larger than limit, the phases and empty
// stretches too short to see, each into its neighbour: first those under a
// 1440th of the period, then twice as long each time.
func (r *ProgressReport) coarsen(limit int) {
	period := r.To.Sub(r.From)
	for least := period / 1440; least < period; least *= 2 {
		if b, _ := json.Marshal(r); len(b) <= limit {
			return
		}
		r.Coarse = int(least / time.Second)
		for h := range r.Hosts {
			for w := range r.Hosts[h].Rows {
				row := &r.Hosts[h].Rows[w]
				row.Empty = join(row.Empty, least)
				for s := range row.Sessions {
					session := &row.Sessions[s]
					session.Phases = join(session.Phases, least)
					session.Steps = spaced(session.Steps, least)
				}
			}
		}
	}
}

// rowPart is a part of a row: one of a session's phases, or an empty one.
type rowPart[T any] interface {
	span() (from, to time.Time)
	// over is it from from to to, and same whether other says what it says.
	over(from, to time.Time) T
	same(other T) bool
}

// join folds each stretch into the one it touches before it when both say the
// same, or either is shorter than least: the longer names the whole.
func join[T rowPart[T]](all []T, least time.Duration) []T {
	var out []T
	for _, s := range all {
		from, to := s.span()
		if n := len(out); n > 0 {
			last := out[n-1]
			start, end := last.span()
			was, is := end.Sub(start), to.Sub(from)
			if end.Equal(from) && (last.same(s) || min(was, is) < least) {
				if is > was {
					last = s
				}
				out[n-1] = last.over(start, to)
				continue
			}
		}
		out = append(out, s)
	}
	return out
}

// spaced drops each step less than least after the last one kept.
func spaced(steps []ProgressStep, least time.Duration) []ProgressStep {
	var out []ProgressStep
	for _, s := range steps {
		if len(out) == 0 || s.At.Sub(out[len(out)-1].At) >= least {
			out = append(out, s)
		}
	}
	return out
}

// compareIDs orders IDs by their number, then as text.
func compareIDs(a, b string) int { return cmp.Or(Number(a)-Number(b), strings.Compare(a, b)) }
