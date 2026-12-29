package control

// OpLoad reads what any session needs to work on an initiative: its brief, and
// the index of its documents, a line for each. OpOutcomes reads what its plans
// and their tasks gave.
const (
	OpLoad     = "initiative-load"
	OpOutcomes = "initiative-outcomes"
)

// PlanOutcome is what a plan of an initiative gave. Ended is false for one that
// goes on, which is there for its finished tasks.
type PlanOutcome struct {
	InitiativePlan
	Ended bool          `json:"ended"`
	Tasks []TaskOutcome `json:"tasks,omitempty"`
}

// TaskOutcome is a finished task, with the line its merge request or its finish gave.
type TaskOutcome struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Title  string `json:"title"`
	Result string `json:"result,omitempty"`
	PR     string `json:"pr,omitempty"`
}

// loadInitiative is item's brief and the first page of its index, or the page
// after r's cursor.
func loadInitiative(tx *Tx, item Item, r Request) Response {
	var after RecordCursor
	view := &InitiativeView{}
	if r.RecordAfter != nil {
		after = *r.RecordAfter
	} else {
		view.Item, view.Unlisted = unbriefed(tx, item), tx.unlistedFiles(item.ID)
		if b, ok := tx.BriefAt(item.ID, item.Version); ok && item.Body != "" {
			view.Brief = &b
		}
	}
	files, next := tx.indexedFiles(item.ID, after)
	return Response{Initiative: view, Files: files, RecordNext: next}
}

// unbriefed is the initiative item without its brief, under its name.
func unbriefed(tx *Tx, item Item) Item {
	out := *slim(item)
	out.Name = WorkName(tx.item(item.Repo), item)
	return out
}

// outcomesOf lists, in order, the plans of item that ended or have a finished
// task.
func outcomesOf(tx *Tx, item Item) Response {
	repo := tx.item(item.Repo)
	view := &InitiativeView{Item: unbriefed(tx, item), Outcomes: []PlanOutcome{}}
	for i, p := range withStatuses(tx, tx.PlansOfInitiative(item.ID)) {
		out := PlanOutcome{InitiativePlan: planRow(tx, repo, p, i+1), Ended: ended(p)}
		for _, t := range tx.ItemsOfPlan(p.ID) {
			if t.State == "done" {
				out.Tasks = append(out.Tasks, TaskOutcome{ID: t.ID, Name: WorkName(repo, t), Title: t.Title, Result: t.Result, PR: t.PR})
			}
		}
		if out.Ended || len(out.Tasks) > 0 {
			view.Outcomes = append(view.Outcomes, out)
		}
	}
	return Response{Initiative: view}
}

// planRow is plan p of an initiative, its order'th, as a read shows it.
func planRow(tx *Tx, repo, p Item, order int) InitiativePlan {
	row := InitiativePlan{ID: p.ID, Name: WorkName(repo, p), Title: p.Title, State: p.State, Status: p.Status,
		Order: order, Idea: p.Initiative.Idea && !Closed(p.State), PR: p.PR, Result: p.Initiative.Result, Lesson: p.Initiative.Lesson}
	if p.State == StateCancelled && p.Dropped != nil {
		row.Dropped = p.Dropped.Why
	}
	row.Approval = tx.sessionApproval(p)
	return row
}
