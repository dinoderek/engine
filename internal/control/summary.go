package control

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"
)

// WorkSummary is the operator's cross-repository snapshot. A plan appears
// once, grouped by actual sessions rather than coordination intent.
type WorkSummary struct {
	Unseen    int           `json:"unseen_decisions,omitempty"`
	Attention []Attention   `json:"attention"`
	Running   []SummaryPlan `json:"running"`
	Pending   []SummaryPlan `json:"pending"`
}

type Attention struct {
	Target    string   `json:"target"`
	Reason    string   `json:"reason"`
	Notice    int      `json:"notice,omitempty"`
	Question  int      `json:"question,omitempty"`
	Choices   []string `json:"choices,omitempty"`
	Recommend string   `json:"recommend,omitempty"`
	Next      string   `json:"next,omitempty"`
}

type SummaryPlan struct {
	OneShot      bool             `json:"one_shot,omitempty"`
	Name         string           `json:"name,omitempty"`
	ID           string           `json:"id"`
	Repo         string           `json:"repo"`
	Title        string           `json:"title"`
	Status       string           `json:"status"`
	Coordinating bool             `json:"coordinating"`
	Done         int              `json:"done"`
	Total        int              `json:"total"`
	Waiting      []string         `json:"waiting,omitempty"`
	Sessions     []SummarySession `json:"sessions,omitempty"`
}

type SummarySession struct {
	Name     string    `json:"name,omitempty"`
	Started  time.Time `json:"started"`
	ID       string    `json:"id"`
	Title    string    `json:"title"`
	State    string    `json:"state"`
	Host     string    `json:"host"`
	Observed string    `json:"observed"`
	Progress string    `json:"progress,omitempty"`
	PR       string    `json:"pr,omitempty"`
}

type summaryFacts struct {
	placementWait func(Item) string
	sessions      map[string]SessionRow
	attempts      map[string]Attempt
	queue         map[string]QueueEntry
	asked         map[string]int
	notices       map[string]int
}

func (s Service) workSummary(tx *Tx, a Actor) (Response, error) {
	if err := operator(a); err != nil {
		return Response{}, err
	}
	out := WorkSummary{Attention: []Attention{}, Running: []SummaryPlan{}, Pending: []SummaryPlan{}}
	f := summaryFacts{placementWait: s.PlacementWait, sessions: map[string]SessionRow{}, attempts: map[string]Attempt{},
		queue: map[string]QueueEntry{}, asked: map[string]int{}, notices: map[string]int{}}
	out.Unseen = tx.unseenDecisions()
	out.readInbox(tx, f)
	for _, incident := range tx.OpenIncidents() {
		out.Attention = append(out.Attention, Attention{Target: cmp.Or(summaryName(tx, incident.Target), incident.Host),
			Reason: fmt.Sprintf("%s (%s, %s)", incident.Cause, incident.State, incident.ID)})
	}
	for _, q := range tx.QueueEntries() {
		f.queue[q.Task] = q
	}
	attempts := tx.SessionAttempts()
	for _, at := range attempts {
		f.attempts[at.Item] = at
	}
	for _, row := range s.sessionRows(tx, attempts) {
		f.sessions[row.Item] = row
	}
	for _, p := range tx.unfinishedPlans() {
		tasks := tx.ItemsOfPlan(p.ID)
		repo := tx.item(p.Repo)
		plan := SummaryPlan{Name: WorkName(repo, p), ID: p.ID, Repo: repo.Slug, Title: Summary(p.Title), Total: len(tasks),
			Status: PlanStatus(p, tasks, f.asked[p.ID] != 0), Coordinating: p.Coordinating}
		p.Name = plan.Name
		out.addPlan(tx, &plan, p, f)
		for _, task := range tasks {
			task.Name = WorkName(repo, task)
			out.addTask(tx, &plan, task, f)
		}
		if p.OneShot && len(tasks) == 1 {
			task := tasks[0]
			plan.OneShot, plan.ID, plan.Name, plan.Title = true, task.ID, WorkName(repo, task), Summary(task.Title)
		}
		if len(plan.Sessions) > 0 {
			out.Running = append(out.Running, plan)
		} else {
			if len(plan.Waiting) == 0 {
				if id := f.notices[p.ID]; id != 0 {
					plan.wait(fmt.Sprintf("check notice #%d", id))
				} else {
					plan.wait("awaiting dispatch")
				}
			}
			out.Pending = append(out.Pending, plan)
		}
	}
	return Response{Summary: &out}, nil
}

func (t *Tx) unfinishedPlans() []Item {
	return fetchAll[Item](t, "SELECT data FROM items WHERE kind='plan' AND state NOT IN ('done','cancelled')"+byNumber)
}

// Questions precede notices even when a large backlog puts them beyond
// the first inbox page. A reply or acknowledgement does not settle one.
func (out *WorkSummary) readInbox(tx *Tx, f summaryFacts) {
	var notices []Attention
	for u := range tx.InboxAfter(0, "") {
		parts := PartsOf(u)
		entry := Attention{Target: cmp.Or(summaryName(tx, u.Item), u.Host, "fleet"), Reason: parts.Lead, Next: parts.Next, Recommend: parts.Recommend}
		if !u.RequiresReply {
			switch parts.Notice {
			case NoticeWarning, NoticeSession, NoticeHost, NoticeCleanup, NoticeGeneric:
				entry.Notice = u.ID
				f.notices[u.Item] = u.ID
				notices = append(notices, entry)
			}
			continue
		}
		f.asked[u.Item] = cmp.Or(f.asked[u.Item], u.ID)
		if u.Task != "" {
			if task := summaryName(tx, u.Task); task != entry.Target {
				entry.Target += " / " + task
			}
			f.asked[u.Task] = cmp.Or(f.asked[u.Task], u.ID)
		}
		entry.Question, entry.Choices = u.ID, u.Choices
		if i := u.Recommended; i != nil && *i >= 0 && *i < len(u.Choices) {
			entry.Recommend = cmp.Or(entry.Recommend, u.Choices[*i])
		}
		out.Attention = append(out.Attention, entry)
	}
	out.Attention = append(out.Attention, notices...)
}

func (out *WorkSummary) addPlan(tx *Tx, plan *SummaryPlan, p Item, f summaryFacts) {
	if id := f.asked[p.ID]; id != 0 {
		plan.wait(fmt.Sprintf("question #%d", id))
	}
	switch {
	case p.State == "prepare":
		plan.wait("awaiting approval")
	case len(p.After) > 0:
		if !plan.dependencies(tx, p.After) {
			plan.wait("prerequisites met, awaiting start")
		}
	case !p.Coordinating:
		plan.wait("start with engine run " + p.Name)
	case p.State == "planned" && EffectiveDelivery(p) == DeliveryPlan:
		switch in := p.Integration; {
		case in == nil || in.Tip == "":
			plan.wait("integration branch creation")
		case in.Missing:
			out.problem(plan, p, "integration branch missing")
		case in.Moved != "":
			out.problem(plan, p, "integration branch moved")
		}
	}
	out.session(plan, p, f)
}

func (out *WorkSummary) addTask(tx *Tx, plan *SummaryPlan, t Item, f summaryFacts) {
	if t.State == "done" {
		plan.Done++
		return
	}
	if Closed(t.State) {
		return
	}
	switch {
	case t.Held:
		out.problem(plan, t, "held")
	case t.State == "failed":
		out.problem(plan, t, "failed")
	case f.asked[t.ID] != 0:
		plan.wait(fmt.Sprintf("question #%d", f.asked[t.ID]))
	case t.State == "needs-human":
		out.problem(plan, t, "needs human input")
	case t.State == "todo" && plan.Coordinating:
		if !plan.dependencies(tx, t.Depends) && f.asked[plan.ID] == 0 && f.placementWait != nil {
			if reason := f.placementWait(t); reason != "" {
				plan.wait(t.Name + " " + Summary(reason))
			}
		}
	}
	out.session(plan, t, f)
}

func (out *WorkSummary) problem(plan *SummaryPlan, item Item, reason string) {
	out.Attention = append(out.Attention, Attention{Target: item.Name + " " + Summary(item.Title), Reason: reason})
	plan.wait(item.Name + " " + reason)
}

func (plan *SummaryPlan) wait(reason string) {
	if !slices.Contains(plan.Waiting, reason) {
		plan.Waiting = append(plan.Waiting, reason)
	}
}

func (plan *SummaryPlan) dependencies(tx *Tx, ids []string) bool {
	waiting := false
	for _, id := range ids {
		d := tx.item(id)
		if Satisfied(tx, plan.ID, d) {
			continue
		}
		state := cmp.Or(d.State, "unknown")
		switch {
		case d.State == "done" && d.Integrated != nil:
			state = "awaiting delivery of " + summaryName(tx, d.Plan)
		case d.Held:
			state = "held"
		case d.Kind == "plan" && len(d.After) > 0:
			state = "waiting"
		case d.Kind == "plan" && !d.Coordinating && d.State != "prepare" && !Closed(d.State):
			state += ", coordination off"
		}
		plan.wait("waiting on " + strings.TrimSpace(summaryName(tx, id)+" "+Summary(d.Title)) + " (" + state + ")")
		waiting = true
	}
	return waiting
}

func (out *WorkSummary) session(plan *SummaryPlan, item Item, f summaryFacts) {
	row, ok := f.sessions[item.ID]
	if !ok || workDone(item) {
		return
	}
	switch at := f.attempts[item.ID]; {
	case at.State == "dispatching" || at.Moved() || at.Reason == EndRefused:
		out.launchWait(plan, item, at)
		return
	case row.Observed == "exited":
		out.problem(plan, item, "session exited on "+row.Host)
		return
	case row.Observed == "limited":
		out.problem(plan, item, "usage limit on "+row.Host)
	}
	session := SummarySession{Name: row.Name, Started: row.Started, ID: item.ID, Title: Summary(item.Title), State: item.State, Host: row.Host, Observed: row.Observed, PR: item.PR}
	if item.Kind == "plan" {
		session.Title, session.State = "Planner", "planning"
	}
	if q, queued := f.queue[item.ID]; queued {
		queue := "merge"
		if q.Plan != "" {
			queue = "integration"
		}
		session.Progress = strings.TrimSpace(queue + " queue " + q.Phase + " " + Summary(q.Reason))
	} else if row.Latest != nil && !row.Latest.At.Before(row.Started) {
		session.Progress = "Latest · " + row.Latest.Summary
	}
	plan.Sessions = append(plan.Sessions, session)
}

// A move or refused launch can leave an ended attempt in the session
// view for redispatch. Its synthetic exited observation is not a crash.
func (out *WorkSummary) launchWait(plan *SummaryPlan, item Item, at Attempt) {
	switch status := DispatchStatus(at); {
	case at.Ending == EndStopped:
		if !item.Held {
			plan.wait(item.Name + " awaiting redispatch")
		}
	case at.Moved() || at.Ending == EndMoved:
		plan.wait(item.Name + " awaiting dispatch " + moveWhere(at))
	case at.Reason == EndRefused:
		out.problem(plan, item, "launch refused on "+at.Host+": "+Summary(at.Refusal))
	case status != "":
		out.problem(plan, item, Summary(status))
	default:
		plan.wait(item.Name + " dispatching on " + at.Host)
	}
}

func summaryName(tx *Tx, id string) string {
	if id == "" {
		return ""
	}
	i, ok := tx.Item(id)
	if !ok {
		return id
	}
	if i.OneShot {
		if tasks := tx.ItemsOfPlan(id); len(tasks) == 1 {
			i = tasks[0]
		}
	}
	return WorkName(tx.item(i.Repo), i)
}
