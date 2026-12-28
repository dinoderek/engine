package ui

import (
	"cmp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

// Summary groups. Every task belongs to exactly one.
const (
	groupDone       = "done"
	groupInProgress = "in-progress"
	groupReady      = "ready"
	groupBlocked    = "blocked"
)

// Repo is a repository as the plan filters show it.
type Repo struct {
	ID    string `json:"id"`
	Slug  string `json:"slug"`
	Title string `json:"title"`
}

// PlanRow is one plan's metadata in the plan list. State is the plan's
// status (control.PlanStatus), as the server reports it.
type PlanRow struct {
	// Initiative is the one it belongs to.
	Initiative *control.InitiativeRef `json:"initiative,omitempty"`
	Task       string                 `json:"task,omitempty"`
	Name       string                 `json:"name,omitempty"`
	Priority   string                 `json:"priority,omitempty"`
	ID         string                 `json:"id"`
	Repo       string                 `json:"repo"`
	Slug       string                 `json:"slug"`
	Title      string                 `json:"title"`
	State      string                 `json:"state"`
	// Running is a plan being coordinated. Created and Updated are when it
	// was created and last changed, as the server reports them.
	Running bool      `json:"running,omitempty"`
	Created time.Time `json:"created,omitzero"`
	Updated time.Time `json:"updated,omitzero"`
	// After are the plans and tasks a waiting plan waits on.
	AfterNames []string `json:"after_names,omitempty"`
	After      []string `json:"after,omitempty"`
	// Kind is "task" for a task deleted by itself, which only the list of
	// deleted items shows.
	Kind string `json:"kind,omitempty"`
}

// Filter narrows and orders the plan list. Every set field must match.
// State is a plan status, stateRunning, stateDeleted, or empty or stateAll for
// any; Sort is one of sorts, empty for the first.
type Filter struct {
	Repo, State, Query, Sort string
}

// The state filter's choices besides a status: plans being coordinated, every
// plan not deleted, and the deleted plans and tasks, which no other shows.
const (
	stateRunning = "running"
	stateAll     = "all"
	stateDeleted = "deleted"
)

// planStatuses are every status a plan can have, in the order a plan moves
// through them (control.PlanStatus).
var planStatuses = []string{"prepare", "approved", "waiting", "planned", "executing", "blocked", "done", "cancelled"}

// sorts orders the plan list: the newest change first, the newest plan
// first, or by repository with the newest change first within one. A plan
// the server gives no time sorts last; ties go by number.
var sorts = map[string]func(a, b PlanRow) int{
	"updated": func(a, b PlanRow) int { return b.Updated.Compare(a.Updated) },
	"created": func(a, b PlanRow) int { return b.Created.Compare(a.Created) },
	"repo": func(a, b PlanRow) int {
		return cmp.Or(cmp.Compare(cmp.Or(a.Slug, a.Repo), cmp.Or(b.Slug, b.Repo)), b.Updated.Compare(a.Updated))
	},
}

// PlanList is the plan list view with the facets its filters offer.
type PlanList struct {
	Repos  []Repo    `json:"repos"`
	States []string  `json:"states"`
	Plans  []PlanRow `json:"plans"`
	Total  int       `json:"total"`
}

// Counts are the four mutually exclusive summary counts of the tasks not
// dropped.
type Counts struct {
	Done       int `json:"done"`
	InProgress int `json:"in_progress"`
	Ready      int `json:"ready"`
	Blocked    int `json:"blocked"`
}

// Prerequisite is an unfinished task another task waits for, possibly in another plan.
type Prerequisite struct {
	OneShot bool   `json:"one_shot,omitempty"`
	Name    string `json:"name,omitempty"`
	ID      string `json:"id"`
	Title   string `json:"title"`
	State   string `json:"state"`
	Plan    string `json:"plan,omitempty"`
}

// TaskRow is one direct child of the selected plan.
type TaskRow struct {
	Name    string         `json:"name,omitempty"`
	ID      string         `json:"id"`
	Title   string         `json:"title"`
	State   string         `json:"state"`
	Group   string         `json:"group"`
	Host    string         `json:"host,omitempty"`
	Waiting []Prerequisite `json:"waiting"`
	// Feedback is the unresolved question that applies to the task, its own
	// or its plan's, as the Sessions tab shows it.
	Feedback *control.UpdateRef `json:"feedback,omitempty"`
	// Held is a todo task the operator or its own session stopped. Controls are its version
	// and the writes its state allows.
	Held bool `json:"held,omitempty"`
	// Landed and DeliveryWait are, in plan delivery, how far the task has
	// landed and where it waits, as the server derives them.
	Landed       string `json:"landed,omitempty"`
	DeliveryWait string `json:"delivery_wait,omitempty"`
	Controls
}

// PlanDetail is the selected plan's task pane, with the plan's controls.
type PlanDetail struct {
	Plan   PlanRow   `json:"plan"`
	Counts Counts    `json:"counts"`
	Tasks  []TaskRow `json:"tasks"`
	// Delivery is a plan in plan delivery's progress, as the server derives
	// it for the CLI too; absent in task delivery.
	Delivery *control.DeliveryProgress `json:"delivery,omitempty"`
	// Approval is the operator's words that approved it in its initiative's
	// session.
	Approval *control.SessionApproval `json:"approval,omitempty"`
	Controls
}

// initiativeRef names the initiative p belongs to, nil for none.
func initiativeRef(p control.Item) *control.InitiativeRef {
	if p.Initiative == nil {
		return nil
	}
	return &control.InitiativeRef{ID: p.Initiative.ID, Name: p.Initiative.Name, Title: p.Initiative.Title}
}

func byNumber[T any](items []T, id func(T) string) {
	sort.SliceStable(items, func(i, j int) bool { return control.Number(id(items[i])) < control.Number(id(items[j])) })
}

// planList projects repository and plan records and applies the filter.
func planList(repos, plans []control.Item, f Filter) PlanList {
	out := PlanList{Repos: []Repo{}, States: slices.Clone(planStatuses), Plans: []PlanRow{}, Total: len(plans)}
	slugs := map[string]string{}
	for _, r := range repos {
		slugs[r.ID] = r.Slug
		out.Repos = append(out.Repos, Repo{ID: r.ID, Slug: r.Slug, Title: r.Title})
	}
	byNumber(out.Repos, func(r Repo) string { return r.ID })
	query := strings.ToLower(strings.TrimSpace(f.Query))
	for _, p := range plans {
		row := PlanRow{Initiative: initiativeRef(p), Name: p.Name, Task: p.DisplayTask, Priority: p.Priority, ID: p.ID, Repo: p.Repo, Slug: slugs[p.Repo], Title: p.Title, State: cmp.Or(p.Status, p.State),
			Running: p.Coordinating, Created: p.Created, Updated: p.Updated, After: p.After, AfterNames: p.AfterNames}
		if !slices.Contains(out.States, row.State) {
			out.States = append(out.States, row.State)
		}
		if matches(row, f, query) {
			out.Plans = append(out.Plans, row)
		}
	}
	byNumber(out.Plans, func(p PlanRow) string { return p.ID })
	order, ok := sorts[f.Sort]
	if !ok {
		order = sorts["updated"]
	}
	slices.SortStableFunc(out.Plans, order)
	return out
}

// deletedList projects the deleted plans and tasks, and applies the filter's
// other fields. An item is as new as its delete, and a one-shot is one row.
func deletedList(repos, items []control.Item, f Filter) PlanList {
	rows := make([]control.Item, 0, len(items))
	tasks, shown := map[string]control.Item{}, map[string]bool{}
	for _, it := range items {
		tasks[it.ID] = it
		shown[it.DisplayTask] = true
	}
	for _, it := range items {
		if shown[it.ID] {
			continue // its one-shot's row shows it
		}
		if t, ok := tasks[it.DisplayTask]; ok {
			it.Name, it.Title, it.Priority = t.Name, t.Title, t.Priority
		}
		it.Status, it.Coordinating, it.After, it.AfterNames, it.Updated = stateDeleted, false, nil, nil, it.Deleted.At
		rows = append(rows, it)
	}
	f.State = stateAll
	out := planList(repos, rows, f)
	out.States = slices.Clone(planStatuses)
	for i, row := range out.Plans {
		if isTask(row.ID) {
			out.Plans[i].Kind = "task"
		}
	}
	return out
}

func matches(p PlanRow, f Filter, query string) bool {
	if f.Repo != "" && p.Repo != f.Repo || !stateMatches(p, f.State) {
		return false
	}
	if query == "" {
		return true
	}
	return strings.Contains(strings.ToLower(strings.Join([]string{p.ID, p.Name, p.Task, p.Repo, p.Slug, p.Title}, "\n")), query)
}

// stateMatches reports whether a plan passes the state filter.
func stateMatches(p PlanRow, state string) bool {
	switch state {
	case "", stateAll:
		return true
	case stateRunning:
		return p.Running
	}
	return p.State == state
}

// planDetail projects a plan view, the attempt list and the session rows into
// the task pane. The view holds the plan, its repository, its tasks and their
// transitive prerequisites.
func planDetail(id string, view []control.Item, live []control.Attempt, sessions []control.SessionRow) PlanDetail {
	items := map[string]control.Item{}
	for _, it := range view {
		items[it.ID] = it
	}
	plan := items[id]
	out := PlanDetail{Plan: PlanRow{Initiative: initiativeRef(plan), Name: plan.Name, Priority: plan.Priority, ID: plan.ID, Repo: plan.Repo, Slug: items[plan.Repo].Slug, Title: plan.Title, State: shownState(plan), After: plan.After, AfterNames: plan.AfterNames}, Tasks: []TaskRow{}, Delivery: plan.Progress,
		Controls: itemControls(plan, control.Attempt{}, surroundings{Merged: holdsMerged(id, view)})}
	hosts := activeHosts(live)
	feedback := feedbackByTask(sessions)
	asked := plan.Question
	dispatchable := plan.ApprovedVersion > 0 && plan.State != "prepare"
	for _, t := range view {
		if t.Kind != "task" || t.Plan != id {
			continue
		}
		row := TaskRow{Name: t.Name, ID: t.ID, Title: t.Title, State: shownState(t), Host: hosts[t.Attempt], Waiting: []Prerequisite{}, Feedback: feedback[t.ID],
			Held: t.Held, Landed: t.Landed, DeliveryWait: t.DeliveryWait, Controls: itemControls(t, currentAttempt(live, t.Attempt), surroundings{Plan: plan})}
		// The plan's open question holds up every task waiting to start.
		held := asked != nil && row.Host == "" && t.State == "todo"
		if held && row.Feedback == nil {
			row.Feedback = asked
		}
		for _, dep := range t.Depends {
			d, ok := items[dep]
			if !ok {
				d = control.Item{ID: dep, State: "unknown"}
			}
			if !control.Satisfies(d, items[d.Plan], t.Plan) {
				row.Waiting = append(row.Waiting, Prerequisite{OneShot: d.Managed, Name: d.Name, ID: d.ID, Title: d.Title, State: d.State, Plan: d.Plan})
			}
		}
		row.Group = group(t.State, row.Host != "", len(row.Waiting) > 0, held || t.Held, dispatchable)
		if t.State != control.StateCancelled {
			out.Counts.add(row.Group)
		}
		out.Tasks = append(out.Tasks, row)
	}
	byNumber(out.Tasks, func(t TaskRow) string { return t.ID })
	return out
}

// activeHosts maps each unended attempt to the host it runs on.
func activeHosts(attempts []control.Attempt) map[string]string {
	out := map[string]string{}
	for _, at := range attempts {
		if at.State != "ended" {
			out[at.ID] = at.Host
		}
	}
	return out
}

// group maps a task's workflow state, live attempt, prerequisites, its plan's
// open question (held) and its plan's approval to its summary. Explicit
// blocking (operator intervention) wins over activity; activity wins over
// prerequisites and the plan's question, because work on the task is already
// under way. Only an approved plan's tasks can be dispatched.
func group(state string, active, waiting, held, approved bool) string {
	switch {
	case control.Closed(state):
		return groupDone
	case state == "failed" || state == "needs-human":
		return groupBlocked
	case active || state == "running" || state == "in-review":
		return groupInProgress
	case waiting || held:
		return groupBlocked
	case approved && state == "todo":
		return groupReady
	default:
		return groupBlocked
	}
}

func (c *Counts) add(g string) {
	switch g {
	case groupDone:
		c.Done++
	case groupInProgress:
		c.InProgress++
	case groupReady:
		c.Ready++
	default:
		c.Blocked++
	}
}
