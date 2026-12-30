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
	Unseen int `json:"unseen_decisions,omitempty"`
	// Approved are the plans that sessions of initiatives approved of late on
	// the operator's words.
	Approved []SessionApproval `json:"approved,omitempty"`
	// Waiting are the rounds that wait for the operator.
	Waiting   []WaitingRound `json:"waiting,omitempty"`
	Attention []Attention    `json:"attention"`
	Running   []SummaryPlan  `json:"running"`
	Pending   []SummaryPlan  `json:"pending"`
}

// Attention is one thing that waits for the operator: an open question, or
// an item StuckItems shows.
type Attention struct {
	Target string `json:"target"`
	// Reason is the question, or why the item is stuck; Stuck is then which
	// of StuckReasons, and Since when it began.
	Reason    string    `json:"reason"`
	Stuck     string    `json:"stuck,omitempty"`
	Since     time.Time `json:"since,omitzero"`
	Question  int       `json:"question,omitempty"`
	Choices   []string  `json:"choices,omitempty"`
	Recommend string    `json:"recommend,omitempty"`
	Next      string    `json:"next,omitempty"`
}

type SummaryPlan struct {
	Initiative   *InitiativeRef   `json:"initiative,omitempty"`
	Integrated   int              `json:"integrated,omitempty"`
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
	Harness  string     `json:"harness,omitempty"`
	Step     *UpdateRef `json:"step,omitempty"`
	Name     string     `json:"name,omitempty"`
	Started  time.Time  `json:"started"`
	ID       string     `json:"id"`
	Title    string     `json:"title"`
	State    string     `json:"state"`
	Host     string     `json:"host"`
	Observed string     `json:"observed"`
	Progress string     `json:"progress,omitempty"`
	PR       string     `json:"pr,omitempty"`
}

type summaryFacts struct {
	reads         reach
	placementWait func(Item) string
	sessions      map[string]SessionRow
	attempts      map[string]Attempt
	queue         map[string]QueueEntry
	asked         map[string]int
	stuck         map[string]string // what a plan with nothing else to wait on waits on
}

func (s Service) workSummary(tx *Tx, a Actor) (Response, error) {
	if err := operator(a); err != nil {
		return Response{}, err
	}
	out, _ := s.summary(tx, StuckItems(tx, s.now()), false)
	return Response{Summary: &out}, nil
}

func (s Service) summary(tx *Tx, stuck []Stuck, report bool) (WorkSummary, summaryFacts) {
	out := WorkSummary{Attention: []Attention{}, Running: []SummaryPlan{}, Pending: []SummaryPlan{}}
	f := s.newFacts()
	out.Waiting = tx.waitingRounds(s.now())
	if !report {
		out.Unseen, out.Approved = tx.unseenDecisions(), tx.sessionApprovals(s.now())
	} else {
		f.placementWait = nil
	}
	out.readQuestions(tx, f)
	for _, st := range stuck {
		if st.Question != 0 {
			continue // the question says it
		}
		f.stuck[st.Item] = "needs attention, as above"
		out.Attention = append(out.Attention, Attention{Target: strings.TrimSpace(st.Name + " " + st.Title), Reason: st.Text, Stuck: st.Reason, Since: st.Since, Next: st.Next})
	}
	s.readSessions(tx, f)
	out.readPlans(tx, f, report, slices.DeleteFunc(tx.unfinishedPlans(), func(p Item) bool { return isIdea(tx, p) }))
	return out, f
}

func (s Service) newFacts() summaryFacts {
	return summaryFacts{reads: everything, placementWait: s.PlacementWait, sessions: map[string]SessionRow{}, attempts: map[string]Attempt{},
		queue: map[string]QueueEntry{}, asked: map[string]int{}, stuck: map[string]string{}}
}

// readSessions reads the sessions and the queues they wait in.
func (s Service) readSessions(tx *Tx, f summaryFacts) {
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
}

func (out *WorkSummary) readPlans(tx *Tx, f summaryFacts, report bool, plans []Item) {
	for _, p := range plans {
		tasks := tx.ItemsOfPlan(p.ID)
		repo := tx.item(p.Repo)
		plan := SummaryPlan{Initiative: refOf(tx, p), Name: WorkName(repo, p), ID: p.ID, Repo: repo.Slug, Title: Summary(p.Title), Total: counted(tasks),
			Status: PlanStatus(p, tasks, f.asked[p.ID] != 0), Coordinating: p.Coordinating}
		p.Name = plan.Name
		addPlan(tx, &plan, p, tasks, f)
		for _, task := range tasks {
			task.Name = WorkName(repo, task)
			addTask(tx, &plan, task, f)
		}
		if p.OneShot && len(tasks) == 1 {
			task := tasks[0]
			plan.OneShot, plan.ID, plan.Name, plan.Title = true, task.ID, WorkName(repo, task), Summary(task.Title)
		}
		if len(plan.Sessions) > 0 {
			if report {
				plan.statusDetails(tx, f, p, tasks)
			}
			out.Running = append(out.Running, plan)
		} else {
			if len(plan.Waiting) == 0 {
				plan.wait(cmp.Or(f.stuck[p.ID], "awaiting dispatch"))
			}
			out.Pending = append(out.Pending, plan)
		}
	}

}

func (t *Tx) unfinishedPlans() []Item {
	return fetchAll[Item](t, "SELECT data FROM items WHERE kind='plan' AND state NOT IN ('done','cancelled')"+byNumber)
}

// readQuestions lists every open question, fleet questions included. A reply
// does not settle one.
func (out *WorkSummary) readQuestions(tx *Tx, f summaryFacts) {
	for u := range tx.OpenQuestions(0, "") {
		parts := PartsOf(u)
		entry := Attention{Target: cmp.Or(summaryName(tx, u.Item), u.Host, "fleet"), Reason: parts.Lead, Next: parts.Next, Recommend: parts.Recommend,
			Question: u.ID, Choices: u.Choices}
		f.asked[u.Item] = cmp.Or(f.asked[u.Item], u.ID)
		if u.Task != "" {
			if task := summaryName(tx, u.Task); task != entry.Target {
				entry.Target += " / " + task
			}
			f.asked[u.Task] = cmp.Or(f.asked[u.Task], u.ID)
		}
		if i := u.Recommended; i != nil && *i >= 0 && *i < len(u.Choices) {
			entry.Recommend = cmp.Or(entry.Recommend, u.Choices[*i])
		}
		out.Attention = append(out.Attention, entry)
	}
}

func addPlan(tx *Tx, plan *SummaryPlan, p Item, tasks []Item, f summaryFacts) {
	if id := f.asked[p.ID]; id != 0 {
		plan.wait(fmt.Sprintf("question #%d", id))
	}
	if p.Dropped != nil {
		plan.wait("to be dropped once its merge or launch ends")
	}
	if gap := planGap(p, tasks); gap != "" {
		plan.wait(p.Name + " " + gap)
	}
	switch {
	case p.State == "prepare":
		plan.wait("awaiting approval")
	case len(p.After) > 0:
		if !plan.dependencies(tx, p.After, f.reads) {
			plan.wait("prerequisites met, awaiting start")
		}
	case !p.Coordinating:
		plan.wait("start with engine run " + p.Name)
	case p.State == "planned" && EffectiveDelivery(p) == DeliveryPlan:
		switch in := p.Integration; {
		case in == nil || in.Tip == "":
			plan.wait("integration branch creation")
		case in.Missing:
			plan.wait(p.Name + " integration branch missing")
		case in.Moved != "":
			plan.wait(p.Name + " integration branch moved")
		}
	}
	addSession(plan, p, f)
}

func addTask(tx *Tx, plan *SummaryPlan, t Item, f summaryFacts) {
	if t.State == "done" {
		plan.Done++
		return
	}
	if Closed(t.State) {
		return
	}
	switch {
	case t.Dropped != nil:
		plan.wait(t.Name + " to be dropped once its merge or launch ends")
	case t.Held:
		plan.wait(t.Name + " held")
	case t.State == "failed":
		plan.wait(t.Name + " failed")
	case f.asked[t.ID] != 0:
		plan.wait(fmt.Sprintf("question #%d", f.asked[t.ID]))
	case t.State == "needs-human":
		plan.wait(t.Name + " needs human input")
	case t.State == "todo" && plan.Coordinating:
		if !plan.dependencies(tx, t.Depends, f.reads) && f.asked[plan.ID] == 0 && f.placementWait != nil {
			if reason := f.placementWait(t); reason != "" {
				plan.wait(t.Name + " " + Summary(reason))
			}
		}
	}
	addSession(plan, t, f)
}

func (plan *SummaryPlan) wait(reason string) {
	if !slices.Contains(plan.Waiting, reason) {
		plan.Waiting = append(plan.Waiting, reason)
	}
}

func (plan *SummaryPlan) dependencies(tx *Tx, ids []string, reads reach) bool {
	waiting := false
	for _, id := range ids {
		d := tx.item(id)
		if Satisfied(tx, plan.ID, d) {
			continue
		}
		waiting = true
		if !reads.item(d) {
			plan.wait("waiting on " + id + " of another repository")
			continue
		}
		state := cmp.Or(stands(d), "unknown")
		switch {
		case d.State == "done" && d.Integrated != nil:
			state = "awaiting delivery of " + summaryName(tx, d.Plan)
		case d.Held && !Closed(d.State):
			state = "held"
		case d.Kind == "plan" && len(d.After) > 0:
			state = "waiting"
		case d.Kind == "plan" && !d.Coordinating && d.State != "prepare" && !Closed(d.State):
			state += ", coordination off"
		}
		plan.wait("waiting on " + strings.TrimSpace(summaryName(tx, id)+" "+Summary(d.Title)) + " (" + state + ")")
	}
	return waiting
}

func addSession(plan *SummaryPlan, item Item, f summaryFacts) {
	row, ok := f.sessions[item.ID]
	if !ok || workDone(item) {
		return
	}
	switch at := f.attempts[item.ID]; {
	case at.State == "dispatching" || at.Moved() || at.Reason == EndRefused:
		launchWait(plan, item, at)
		return
	case row.Observed == "exited":
		plan.wait(item.Name + " session exited on " + row.Host)
		return
	case row.Observed == "limited":
		plan.wait(item.Name + " usage limit on " + row.Host)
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
func launchWait(plan *SummaryPlan, item Item, at Attempt) {
	switch status := DispatchStatus(at); {
	case at.Ending == EndStopped:
		if !item.Held {
			plan.wait(item.Name + " awaiting redispatch")
		}
	case at.Moved() || at.Ending == EndMoved:
		plan.wait(item.Name + " awaiting dispatch " + moveWhere(at))
	case at.Reason == EndRefused:
		plan.wait(item.Name + " launch refused on " + at.Host + ": " + Summary(at.Refusal))
	case status != "":
		plan.wait(item.Name + " " + Summary(status))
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
	return workName(tx, i, tx.item)
}

// workName is the name i's work goes by: a one-shot's is its task's. item
// reads an item, its repository.
func workName(tx *Tx, i Item, item func(string) Item) string {
	if i.OneShot {
		if tasks := tx.TasksOf(i); len(tasks) == 1 {
			i = tasks[0]
		}
	}
	return WorkName(item(i.Repo), i)
}
