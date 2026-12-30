package control

import (
	"cmp"
	"fmt"
	"slices"
	"time"
)

// QueueReady is a task of a running plan that nothing but its start holds up,
// and that has no session. It is listed once, whatever the hosts say of it.
type QueueReady struct {
	QueueRef
	State string `json:"state"`
	// Assessed is whether the last placement looked at the task as it stands
	// now: Why, Slots and Hosts are its answer. A task made ready or changed
	// since has none, rather than an old one.
	Assessed bool   `json:"assessed"`
	Why      string `json:"why,omitempty"`
	// Slots is how many free slots the task could take when the pass ended.
	Slots  int          `json:"slots"`
	Hosts  []HostReason `json:"hosts"`
	Causes []QueueCause `json:"causes,omitempty"`
}

func (r QueueReady) couldRunOn(host string) bool {
	return len(r.Hosts) == 0 || slices.ContainsFunc(r.Hosts, func(h HostReason) bool { return h.Host == host && h.Compatible })
}

// QueueBlocked is a plan or task with no session that waits for something
// other than capacity.
type QueueBlocked struct {
	QueueRef
	State  string       `json:"state"`
	Causes []QueueCause `json:"causes"`
}

// QueueCause is one thing that holds an item up. Operator is whether only the
// operator ends it, as their alerts have it; Alert is then the same on every
// item that the same action frees.
type QueueCause struct {
	Text     string    `json:"text"`
	Since    time.Time `json:"since,omitzero"`
	Operator bool      `json:"operator,omitempty"`
	Alert    string    `json:"alert,omitempty"`
	Next     string    `json:"next,omitempty"`
}

// readCauses keeps what is stuck, told apart as the operator's alerts tell it:
// what needs them, and what only waits on that.
func (q *queueRead) readCauses() {
	add := func(s Stuck, operator bool, alert string) {
		if _, ok := q.causes[s.Item]; !ok {
			q.stuck = append(q.stuck, s.Item)
		}
		q.causes[s.Item] = append(q.causes[s.Item], QueueCause{Text: Summary(s.Text), Since: s.Since, Operator: operator, Alert: alert, Next: s.Next})
	}
	stuck := StuckItems(q.tx, q.out.At)
	for _, s := range stuck {
		if s.Reason == StuckQuestion {
			add(s, true, s.ID)
		}
	}
	for _, a := range Alerts(stuck) {
		for _, s := range a.Entries {
			add(s, !s.Answered, a.ID)
		}
		for _, s := range a.Held {
			add(s, false, a.ID)
		}
	}
}

// take gives id's causes to the one row that shows them.
func (q *queueRead) take(id string) []QueueCause {
	out := q.causes[id]
	delete(q.causes, id)
	return out
}

// waiting lists what plans told to run have yet to start: the tasks placement
// could start, in its order, and the rest with what holds each.
func (q *queueRead) waiting() {
	order := map[string]int{}
	for i, w := range q.pass.Waits {
		order[w.ID] = i
	}
	last := len(order)
	rank := func(r QueueReady) int {
		if i, ok := order[r.ID]; ok && r.Assessed {
			return i
		}
		return last
	}
	for _, plan := range q.tx.unfinishedPlans() {
		if !plan.Coordinating && len(plan.After) == 0 {
			continue
		}
		tasks := q.tx.ItemsOfPlan(plan.ID)
		q.block(plan, q.planHolds(plan, tasks))
		if !plan.Coordinating {
			continue // the plan's own row stands for its tasks until it runs
		}
		for _, t := range tasks {
			q.task(plan, t, order)
		}
	}
	slices.SortStableFunc(q.out.Ready, func(a, b QueueReady) int { return rank(a) - rank(b) })
	for _, id := range q.stuck {
		if _, left := q.causes[id]; left {
			item := q.tx.item(id)
			item.ID = id
			q.block(item, nil)
		}
	}
	slices.SortStableFunc(q.out.Blocked, func(a, b QueueBlocked) int { return operatorFirst(a) - operatorFirst(b) })
}

func operatorFirst(b QueueBlocked) int {
	if slices.ContainsFunc(b.Causes, func(c QueueCause) bool { return c.Operator }) {
		return 0
	}
	return 1
}

// block adds item's row, if anything holds it.
func (q *queueRead) block(item Item, reasons []string) {
	causes := q.take(item.ID)
	stuck := len(causes) > 0
	for _, why := range reasons {
		if !stuck || !isAsked(why) { // the question's own cause says it
			causes = append(causes, QueueCause{Text: Summary(why)})
		}
	}
	if len(causes) > 0 {
		q.out.Blocked = append(q.out.Blocked, QueueBlocked{QueueRef: q.ref(item, ""), State: item.State, Causes: causes})
	}
}

// task lists t, a task of plan, unless a session has it, or a queue does and
// nothing is to start it again.
func (q *queueRead) task(plan, t Item, order map[string]int) {
	at := q.facts.attempts[t.ID]
	_, queued := q.facts.queue[t.ID]
	if Closed(t.State) || queued && !Vanished(q.tx, t) || at.ID != "" && at.State != "ended" {
		return
	}
	why := q.taskHolds(plan, t)
	for _, h := range q.pass.HeldBack {
		if len(why) == 0 && h.ID == t.ID && h.Version == t.Version {
			why = append(why, h.Reason)
		}
	}
	if len(why) > 0 {
		q.block(t, why)
		return
	}
	row := QueueReady{QueueRef: q.ref(t, ""), State: t.State, Hosts: []HostReason{}, Causes: q.take(t.ID),
		Why: "the last pass has no answer for it as it stands now"}
	if q.pass.Fleet.At.IsZero() {
		row.Why = "no pass has looked at it since the server started"
	}
	if i, ok := order[t.ID]; ok && q.pass.Waits[i].Version == t.Version {
		w := q.pass.Waits[i]
		row.Assessed, row.Why, row.Slots = true, Summary(w.Reason), w.Usable
		for _, h := range w.Hosts {
			h.Reason = Summary(h.Reason)
			row.Hosts = append(row.Hosts, h)
		}
	}
	q.out.Ready = append(q.out.Ready, row)
}

// taskHolds is what t's records say keeps placement from looking at it, as
// placement reads them: one whose session died is to start again, whatever
// state it died in, unless its own question is open.
func (q *queueRead) taskHolds(plan, t Item) []string {
	row := SummaryPlan{ID: plan.ID} // whose tasks an integrated one satisfies
	name, asked := q.ref(t, "").Name, q.facts.asked[t.ID]
	switch {
	case t.Dropped != nil:
		row.wait(name + " to be dropped once its merge or launch ends")
	case t.PlanMove != nil:
		row.wait("its move to another plan is pending")
	case t.Held:
		row.wait(name + " held")
	case t.State == "failed":
		row.wait(name + " failed")
	case asked != 0:
		row.wait(fmt.Sprintf("question #%d", asked))
	case t.State == "todo" || Vanished(q.tx, t):
	case t.State == "needs-human":
		row.wait(name + " needs human input")
	default:
		row.wait("it has no session, and nothing starts one while it is " + t.State)
	}
	row.dependencies(q.tx, t.Depends, everything)
	if plan.Dropped != nil {
		row.wait("its plan is to be dropped")
	} else if plan.State != "planned" {
		row.wait("its plan is not checked and planned yet")
	}
	if held := NewStartHold(q.tx, t.ID); held != 0 {
		row.wait(fmt.Sprintf("its plan waits on question #%d", held))
	}
	if why := branchWait(plan); why != "" {
		row.wait(why)
	}
	return row.Waiting
}

// planHolds is what holds plan itself up.
func (q *queueRead) planHolds(plan Item, tasks []Item) []string {
	row, facts := SummaryPlan{ID: plan.ID, Coordinating: true}, q.facts
	facts.sessions = nil
	plan.Name = cmp.Or(q.ref(plan, "").Name, plan.ID)
	addPlan(q.tx, &row, plan, tasks, facts)
	if at := q.facts.attempts[plan.ID]; plan.State == "approved" && len(tasks) == 0 && (at.ID == "" || at.State == "ended") {
		row.wait("its planner has not started")
	}
	return row.Waiting
}
