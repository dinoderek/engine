package control

import (
	"cmp"
	"slices"
)

// overviewInbox bounds the open questions an overview carries. A full count
// means more may follow, which the inbox read pages through.
const overviewInbox = 200

// QuestionStatus is a question's standing as of the read: open until a
// resolution is recorded, which a reply does not do.
type QuestionStatus struct {
	ID    int    `json:"id"`
	State string `json:"state"` // open or resolved
	// Acknowledged is set on a question with an acknowledgement in its
	// thread: only one stored long ago has any.
	Acknowledged bool `json:"acknowledged,omitempty"`
	Replies      int  `json:"replies,omitempty"`
	// Resolution is the update that resolved it.
	Resolution int `json:"resolution,omitempty"`
	// Withdrawn is a resolution that answers nothing (Update.Withdrawn).
	Withdrawn bool `json:"withdrawn,omitempty"`
}

// overview is what the dashboard's lists need in one read transaction: the
// operator's open questions (Updates, at most overviewInbox of them), what is
// stuck (Stuck), every repository and plan with its status, the tasks those
// two are about (Items), and the session rows (Sessions).
func (s Service) overview(tx *Tx, a Actor) (Response, error) {
	if err := operator(a); err != nil {
		return Response{}, err
	}
	open := slices.Collect(tx.OpenQuestions(0, ""))
	out := Response{Stuck: stuckItems(tx, s.now(), open), Updates: open[:min(len(open), overviewInbox)]}
	for _, kind := range []string{"repo", "plan"} {
		out.Items = append(out.Items, withStatuses(tx, tx.ItemsByKindUnder(kind, ""))...)
	}
	shown := map[string]bool{"": true}
	var singles []string
	for _, it := range out.Items {
		shown[it.ID] = true
		if it.OneShot {
			singles = append(singles, it.ID)
		}
	}
	if len(singles) > 0 {
		children := map[string]string{}
		for _, task := range tx.singleTasks(singles) {
			shown[task.ID] = true
			children[task.Plan] = task.ID
			out.Items = append(out.Items, task)
		}
		for i := range out.Items {
			out.Items[i].DisplayTask = children[out.Items[i].ID]
		}
	}
	var about []string
	show := func(ids ...string) {
		for _, id := range ids {
			if !shown[id] {
				shown[id] = true
				about = append(about, id)
			}
		}
	}
	for _, u := range out.Updates {
		show(u.Item, u.Task)
	}
	for _, st := range out.Stuck {
		show(st.Item)
	}
	for _, it := range tx.ItemsByID(about) {
		out.Items = append(out.Items, it)
	}
	out.Items = withoutCards(out.Items)
	slices.SortFunc(out.Items, func(x, y Item) int { return Number(x.ID) - Number(y.ID) })
	out.Sessions = s.sessionRows(tx, tx.SessionAttempts())
	return out, nil
}

// withoutCards drops the plan and task bodies from a read that spans plans.
// Such a read grows with every plan ever made, and a client refuses a reply
// over maxBody; get and a list of one plan still carry the bodies.
func withoutCards(items []Item) []Item {
	for i := range items {
		if items[i].Kind != "repo" {
			items[i].Body = ""
			if m := items[i].PlanMove; m != nil {
				copyMove := *m
				copyMove.Card.Body = ""
				items[i].PlanMove = &copyMove
			}
		}
	}
	return items
}

// planDetail is what the dashboard's plan pane needs in one read
// transaction: the plan view (Items), the current attempt of the plan and of
// each of its tasks (Attempts), and those items' session rows (Sessions).
func (s Service) planDetail(tx *Tx, a Actor, id string) (Response, error) {
	if err := operator(a); err != nil {
		return Response{}, err
	}
	out, err := planView(tx, a, id)
	if err != nil {
		return Response{}, err
	}
	dashboardPrerequisites(tx, out.Items)
	out.Approval = tx.sessionApproval(tx.item(id))
	out.Attempts = tx.CurrentAttemptsOfPlan(id)
	oldestFirst(out.Attempts)
	out.Sessions = s.sessionRows(tx, out.Attempts)
	return out, nil
}

// oldestFirst orders attempts by start; those started in the same instant by
// their number.
func oldestFirst(attempts []Attempt) {
	slices.SortFunc(attempts, func(a, b Attempt) int { return cmp.Or(a.Started.Compare(b.Started), Number(a.ID)-Number(b.ID)) })
}

// Mark external tasks that should open directly instead of through a plan.
func dashboardPrerequisites(tx *Tx, items []Item) {
	plan := items[0]
	var parents []string
	for _, it := range items {
		if it.Kind == "task" && it.Plan != plan.ID {
			parents = append(parents, it.Plan)
		}
	}
	plans := tx.ItemsByID(parents)
	for i, it := range items {
		items[i].Managed = plans[it.Plan].OneShot
	}
}
