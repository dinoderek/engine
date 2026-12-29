package control

import (
	"cmp"
	"slices"
	"strings"
	"time"
)

// ProgressRepo is a repository's work that moved in the period: each plan
// and one-shot that finished a task, was completed or was delivered in it,
// the completed first, then by number.
type ProgressRepo struct {
	ID    string         `json:"id"`
	Slug  string         `json:"slug"`
	Title string         `json:"title"`
	Work  []ProgressWork `json:"work"`
}

// ProgressWork is one plan or one-shot. Completed is when it was, set
// only when that was in the period; Done counts its tasks done by the
// period's end, and Total those it has as of the read, less the cancelled.
type ProgressWork struct {
	Initiative *InitiativeRef `json:"initiative,omitempty"`
	ID         string         `json:"id"`
	Name       string         `json:"name"`
	Title      string         `json:"title"`
	OneShot    bool           `json:"one_shot,omitempty"`
	Completed  time.Time      `json:"completed,omitzero"`
	Done       int            `json:"done"`
	Total      int            `json:"total"`
	// OnMain is false while a finished task waits on the plan's branch.
	OnMain bool           `json:"on_main"`
	Tasks  []ProgressTask `json:"tasks"`
}

// ProgressTask is a task that finished in the period, or, Earlier, one that
// finished before it and was delivered in it: listed, never counted again.
type ProgressTask struct {
	ID       string    `json:"id"`
	Name     string    `json:"name"`
	Title    string    `json:"title"`
	Result   string    `json:"result,omitempty"`
	Finished time.Time `json:"finished,omitzero"`
	// OnMain is false while the work waits on its plan's branch, and NoChange
	// is true of a task that had none to land.
	OnMain   bool `json:"on_main"`
	NoChange bool `json:"no_change,omitempty"`
	Earlier  bool `json:"earlier,omitempty"`
}

// finishes are the period's first update of each item that became done, by
// the item's ID. Only an override leaves done: work it opened again is not
// finished, and once done again counts at its first.
func (p *periodReport) finishes() map[string]time.Time {
	out := map[string]time.Time{}
	for _, u := range p.updates {
		if u.Snapshot == nil || u.Snapshot.State != "done" || u.Item != u.Snapshot.ID {
			continue
		}
		if _, seen := out[u.Item]; !seen && slices.Contains(finishKinds, u.Kind) && p.item(u.Item).State == "done" {
			out[u.Item] = u.At
		}
	}
	return out
}

// finishKinds are the kinds of update that make an item done in the period.
// plan-finish is left out: it records work done outside engine, often long ago.
var finishKinds = []string{"state", MergeMerged, KindIntegrated, KindFinished, "complete-external", KindOverride, KindDelivered}

// work is what was finished and delivered in the period, and its totals.
func (p *periodReport) work() (ProgressTotals, []ProgressRepo) {
	finished := p.finishes()
	var plans []string
	for id := range finished {
		it := p.item(id)
		plans = append(plans, cmp.Or(it.Plan, it.ID))
	}
	slices.SortFunc(plans, compareIDs)
	var totals ProgressTotals
	repos := map[string]*ProgressRepo{}
	for _, id := range slices.Compact(plans) {
		plan := p.item(id)
		if plan.Kind != "plan" {
			continue
		}
		w := p.planWork(plan, finished)
		totals.add(w, !w.Completed.IsZero())
		repo := repos[plan.Repo]
		if repo == nil {
			r := p.item(plan.Repo)
			repo = &ProgressRepo{ID: r.ID, Slug: r.Slug, Title: r.Title}
			repos[plan.Repo] = repo
		}
		repo.Work = append(repo.Work, w)
	}
	out := []ProgressRepo{}
	for _, r := range repos {
		slices.SortStableFunc(r.Work, func(a, b ProgressWork) int {
			return cmp.Compare(rank(a.Completed.IsZero()), rank(b.Completed.IsZero()))
		})
		out = append(out, *r)
	}
	slices.SortFunc(out, func(a, b ProgressRepo) int {
		return cmp.Or(strings.Compare(a.Slug, b.Slug), compareIDs(a.ID, b.ID))
	})
	return totals, out
}

// rank orders false before true.
func rank(late bool) int {
	if late {
		return 1
	}
	return 0
}

func (t *ProgressTotals) add(w ProgressWork, completed bool) {
	for _, task := range w.Tasks {
		switch {
		case task.Earlier:
		case task.NoChange:
			t.Finished++
			t.NoChange++
		case task.OnMain:
			t.Finished++
			t.OnMain++
		default:
			t.Finished++
			t.OnPlanBranch++
		}
	}
	switch {
	case completed && w.OneShot:
		t.OneShots++
	case completed:
		t.Plans++
	}
}

// planWork is what plan did in the period, given when each item finished in it.
func (p *periodReport) planWork(plan Item, finished map[string]time.Time) ProgressWork {
	w := ProgressWork{Initiative: refOf(p.tx, plan), ID: plan.ID, Name: p.name(plan), Title: plan.Title, OneShot: plan.OneShot, Completed: finished[plan.ID], Tasks: []ProgressTask{}}
	var delivered time.Time // when a plan delivered as one was
	if plan.Delivered != nil && plan.Delivered.At.Before(p.to) {
		delivered = plan.Delivered.At
	} else if plan.Delivered == nil {
		delivered = finished[plan.ID] // done by an override, or not yet
	}
	w.OnMain = true
	for _, t := range p.tx.ItemsOfPlan(plan.ID) {
		if t.State == StateCancelled {
			continue
		}
		w.Total++
		at, now := finished[t.ID]
		if !now && (t.State != "done" || p.to.Before(p.now) && !p.tx.doneBefore(t.ID, p.end)) {
			continue
		}
		w.Done++
		onBranch := t.Integrated != nil // until the plan is delivered
		landed := !onBranch || !delivered.IsZero()
		w.OnMain = w.OnMain && landed
		if now || onBranch && landed && p.in(delivered) {
			w.Tasks = append(w.Tasks, ProgressTask{ID: t.ID, Name: p.name(t), Title: t.Title, Result: t.Result, Finished: at, OnMain: landed, NoChange: t.NoChange != nil, Earlier: !now})
		}
	}
	slices.SortStableFunc(w.Tasks, func(a, b ProgressTask) int { return a.Finished.Compare(b.Finished) })
	return w
}
