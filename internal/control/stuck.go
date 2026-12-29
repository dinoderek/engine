package control

import (
	"cmp"
	"slices"
	"strings"
	"time"
)

// The reasons a plan or task is stuck: it goes no further until the operator
// acts.
const (
	// StuckQuestion is an open question that holds it.
	StuckQuestion = "question"
	// StuckWaiting is a session that waits for input and never asked.
	StuckWaiting = "waiting"
	// StuckQuiet is a session working in a turn with no activity.
	StuckQuiet = "quiet"
	// StuckRecovery is a cause automatic recovery gave up on, or one it only
	// recommends an action for.
	StuckRecovery = "recovery"
	// StuckBlocked is a wait on something that cannot finish without the
	// operator.
	StuckBlocked = "blocked"
	// StuckFailed is a failed task or planner, or a plan that fails its lint.
	StuckFailed = "failed"
	// StuckRefused is a start that hosts keep refusing.
	StuckRefused = "refused"
	// StuckBranch is a plan's integration branch that is missing, moved or
	// not engine's.
	StuckBranch = "branch"
)

// StuckReasons are the reasons an item can be stuck, a closed set.
var StuckReasons = []string{StuckQuestion, StuckWaiting, StuckQuiet, StuckRecovery, StuckBlocked, StuckFailed, StuckRefused, StuckBranch}

// The time limits after which an item is stuck, each defined here alone: the
// coordinator's decisions and the stuck read both use it.
const (
	// StallWait is how long a session may wait for input with no hard stop
	// raised.
	StallWait = 10 * time.Minute
	// RefusedWaitLimit is how long hosts may refuse to start an item, leave
	// its launch with no known outcome, or go unread while it waits on them.
	RefusedWaitLimit = 30 * time.Minute
	// SchedulerFailLimit is how long every coordinator pass may fail.
	SchedulerFailLimit = 10 * time.Minute
)

// Stuck is one plan or task that is stuck for one reason. It is worked out on
// every read (StuckItems) and never stored, so it is gone once its cause is.
type Stuck struct {
	// ID is the item and reason, and for a question its number: the same for
	// as long as the item is stuck for it.
	ID     string `json:"id"`
	Item   string `json:"item"`
	Plan   string `json:"plan,omitempty"`
	Name   string `json:"name,omitempty"`
	Title  string `json:"title,omitempty"`
	Reason string `json:"reason"`
	// Since is when the cause began.
	Since time.Time `json:"since"`
	// Text says why, a sentence for each cause; Next is the command to run.
	Text string `json:"text"`
	Next string `json:"next,omitempty"`
	// Question is the open question that covers it, or 0: the question tells
	// the operator, so nothing else needs to.
	Question int `json:"question,omitempty"`
	// Answered is whether the operator chose to wait on the question about
	// it: they know, so it alerts without a sound.
	Answered bool `json:"answered,omitempty"`
	// Shared names the one cause this entry is proven to share with every
	// other that names it, and On the items that stop what it waits on, when
	// it is stuck for nothing else. Fleet are its causes that name a shared one
	// (Cause.Shared), kept whole when others join them, and Tried what recovery
	// did about it. They serve Alerts and stay in process.
	Shared string   `json:"-"`
	On     []string `json:"-"`
	Fleet  []Stuck  `json:"-"`
	Tried  string   `json:"-"`
}

// Cause is a standing cause that a coordinator pass found for an item: what
// the records alone do not show. The coordinator leaves out one that
// recovery still handles (SawCauses).
type Cause struct {
	Item   string `json:"item"`
	Reason string `json:"reason"`
	// Key tells the causes of one item and reason apart, and one spell of a
	// cause from the next: Since is kept while it stays the same.
	Key string `json:"key"`
	// Attempt is the execution a session's cause was found on: the cause
	// ends with it.
	Attempt string `json:"attempt,omitempty"`
	// After is how long the cause must last before it counts, for one that
	// mostly ends by itself; zero for one that only the operator ends.
	After time.Duration `json:"after,omitempty"`
	// Landed is a cause of a done task's session, which outlives the task.
	Landed bool `json:"landed,omitempty"`
	// Shared names a cause that is the same one on every item that has it,
	// as an unreadable configuration is: they are one alert (Alerts).
	Shared string `json:"shared,omitempty"`
	// Since is when the cause began; zero is when it was first recorded.
	Since time.Time `json:"since,omitzero"`
	Text  string    `json:"text"`
	Next  string    `json:"next,omitempty"`
}

// PushCause is the key of the cause that origin still lacks what attempt left
// when it was set aside (Attempt.Shelved).
func PushCause(attempt string) string { return "push/" + attempt }

// causeSchema creates the standing causes' table when absent: one row a
// scope, a plan's ID or a refused delivery's (deliveryPrefix).
const causeSchema = "CREATE TABLE IF NOT EXISTS stuck_causes (scope TEXT PRIMARY KEY, data TEXT NOT NULL) WITHOUT ROWID;\n"

// deliveryPrefix opens the scope of a task whose merge or integration only
// the operator can put right.
const deliveryPrefix = "delivery/"

// Causes are the standing causes recorded under scope.
func (t *Tx) Causes(scope string) []Cause {
	out, _ := fetch[[]Cause](t, "SELECT data FROM stuck_causes WHERE scope=?", scope)
	return out
}

func (t *Tx) allCauses() []Cause {
	return slices.Concat(fetchAll[[]Cause](t, "SELECT data FROM stuck_causes ORDER BY scope")...)
}

// putCauses replaces scope's causes, writing only a change. A cause already
// there keeps its start.
func (t *Tx) putCauses(scope string, causes []Cause, now time.Time) {
	had := t.Causes(scope)
	for i, c := range causes {
		if !c.Since.IsZero() {
			continue
		}
		causes[i].Since = now
		if j := slices.IndexFunc(had, func(o Cause) bool { return o.Item == c.Item && o.Reason == c.Reason && o.Key == c.Key }); j >= 0 {
			causes[i].Since = had[j].Since
		}
	}
	switch {
	case len(causes) == 0 && len(had) > 0:
		t.dropCauses(scope)
	case len(causes) > 0 && fingerprint(causes) != fingerprint(had):
		t.mustWrite()
		t.exec("INSERT OR REPLACE INTO stuck_causes(scope,data) VALUES(?,?)", scope, t.encode(causes))
	}
}

func (t *Tx) dropCauses(scope string) {
	t.mustWrite()
	t.exec("DELETE FROM stuck_causes WHERE scope=?", scope)
}

// sweepCauses drops the causes of plans no longer coordinated and of tasks
// that are closed.
func (t *Tx) sweepCauses() {
	t.mustWrite()
	t.exec("DELETE FROM stuck_causes WHERE scope IN (SELECT id FROM items WHERE kind='plan' AND coordinating=0)" +
		" OR scope IN (SELECT '" + deliveryPrefix + "'||id FROM items WHERE state IN ('done','cancelled'))")
}

// SawCauses replaces plan's standing causes with those a coordinator pass
// found. A cause found again keeps when it began.
func (s Service) SawCauses(plan string, causes []Cause) error {
	return s.write(func(tx *Tx) error { tx.putCauses(plan, causes, s.now()); return nil })
}

// AddCause adds c to plan's standing causes until its next whole pass: a pass
// that could not look at the plan leaves the others as they are.
func (s Service) AddCause(plan string, c Cause) error {
	return s.write(func(tx *Tx) error {
		causes := slices.DeleteFunc(tx.Causes(plan), func(o Cause) bool { return o.Item == c.Item && o.Reason == c.Reason && o.Key == c.Key })
		tx.putCauses(plan, append(causes, c), s.now())
		return nil
	})
}

// tellBlocked records p on item's thread in answer to request. A NoticeStuck
// notice also blocks item's delivery until it asks again or closes, or this
// execution ends: the next one asks for itself.
func tellBlocked(tx *Tx, item string, request int, p Parts, now time.Time) {
	tx.AppendMessage(coordinatorActor, Request{ID: item, ReplyTo: request, Recipient: "operator"}, "say", p, now)
	if NoticeClass(p.Notice) == ClassStuck {
		tx.putCauses(deliveryPrefix+item, []Cause{{Item: item, Reason: StuckBlocked, Key: "delivery", Attempt: tx.item(item).Attempt, Text: p.Lead, Next: cmp.Or(p.Next, "engine updates "+item)}}, now)
	}
}

// StuckItems are the plans and tasks that are stuck as of now, longest
// first: what engine summary, the dashboard and Telegram all show. Each is
// there once per reason, and once per open question; reasons that tell one
// problem are one entry (fold).
//
// An item is left out while something else will move it on: its session is
// at a usage limit that resets, or waits on engine; recovery handles the
// cause; or the operator stopped it or its plan.
func StuckItems(tx *Tx, now time.Time) []Stuck {
	return stuckItems(tx, now, slices.Collect(tx.OpenQuestions(0, "")))
}

// stuckItems is StuckItems for a read that already holds the open questions.
func stuckItems(tx *Tx, now time.Time, open []Update) []Stuck {
	r := stuckRead{tx: tx, now: now, items: map[string]Item{}, handled: map[string]bool{}, covered: map[string]int{}, tried: map[string]string{}, fleet: map[string][]Stuck{}, found: map[string]*Stuck{}}
	r.questions(open)
	r.incidents()
	r.held()
	r.planners()
	r.failures()
	r.branches()
	r.waits()
	r.launches()
	r.causes()
	r.handsRaised()
	return r.settled()
}

// stuckRead is one read of what is stuck.
type stuckRead struct {
	tx    *Tx
	now   time.Time
	items map[string]Item
	// handled are the items recovery still works on.
	handled map[string]bool
	// covered are the open fleet questions about items that wait to start.
	covered map[string]int
	// tried is what recovery did about each item with an open incident.
	tried map[string]string
	// fleet is each item's causes that name a shared one.
	fleet map[string][]Stuck
	found map[string]*Stuck
	order []string
}

func (r *stuckRead) item(id string) Item {
	it, ok := r.items[id]
	if !ok {
		it = r.tx.item(id)
		r.items[id] = it
	}
	return it
}

// root is the plan that coordinates item id.
func (r *stuckRead) root(id string) Item {
	if it := r.item(id); it.Kind == "task" {
		return r.item(it.Plan)
	}
	return r.item(id)
}

// runs reports whether coordination still works on item id: a stopped plan's
// work, and a held task, wait for the operator by their own choice.
func (r *stuckRead) runs(id string) bool {
	it := r.item(id)
	return it.ID != "" && it.State != StateCancelled && !it.Held && r.root(id).Coordinating
}

// open is runs for an item that is not finished either.
func (r *stuckRead) open(id string) bool { return r.runs(id) && !Closed(r.item(id).State) }

// add is addShared for a cause that is id's alone.
func (r *stuckRead) add(id, reason string, since time.Time, text, next string) {
	r.addShared(id, reason, Stuck{Since: since, Text: text, Next: next})
}

// addShared records that id is stuck for reason, by the cause c: its Since,
// Text, Next, Shared and On. Causes of one item and reason are one entry: it
// began with the oldest, and says each.
func (r *stuckRead) addShared(id, reason string, c Stuck) {
	key := id + "/" + reason
	if s, ok := r.found[key]; ok {
		s.join(c)
		return
	}
	it := r.item(id)
	c.ID, c.Item, c.Plan, c.Title, c.Reason = key, id, it.Plan, Summary(it.Title), reason
	r.found[key], r.order = &c, append(r.order, key)
}

// join adds the cause c to s: the oldest comes first, and its command stands.
// Two causes that are not the same one prove nothing shared.
func (s *Stuck) join(c Stuck) {
	since, text, next := c.Since, c.Text, c.Next
	if s.Shared != c.Shared {
		s.Shared = ""
	}
	s.On = nil
	switch {
	case strings.Contains(s.Text, text):
	case since.Before(s.Since):
		s.Text, s.Next = text+" "+s.Text, cmp.Or(next, s.Next)
	default:
		s.Text, s.Next = s.Text+" "+text, cmp.Or(s.Next, next)
	}
	if since.Before(s.Since) {
		s.Since = since
	}
}

// fold makes one entry of those that tell one problem of an item, so it is
// one card and one alert. Where recovery gave up, what it gave up on joins
// that entry, with its own command; a refusal joins the placement it leaves
// with nowhere to go, which alerts silently too if the operator chose to wait
// on the refusal. A fleet question about the item's start covers the entry,
// unless the entry is only that the scheduler fails.
func (r *stuckRead) fold() {
	for _, key := range r.order {
		s := r.found[key]
		into := r.found[s.Item+"/"+StuckRecovery]
		if into == nil && s.Reason == StuckRefused {
			into = r.found[s.Item+"/"+StuckBlocked]
			if into != nil {
				into.Answered = s.Answered
			}
		}
		if into == nil || !slices.Contains([]string{StuckBlocked, StuckRefused, StuckFailed}, s.Reason) {
			continue
		}
		into.join(*s)
		into.Next = cmp.Or(s.Next, into.Next)
		delete(r.found, key)
	}
	for id, question := range r.covered {
		for _, reason := range []string{StuckRecovery, StuckBlocked, StuckRefused} {
			if s := r.found[id+"/"+reason]; s != nil && s.Shared != schedulerScope {
				s.Question = question
			}
		}
	}
}

// settled are the entries that stand, longest first. A session's wait or
// quiet is dropped while the item is stuck for what explains it, or while
// its merge or integration is queued, and a wait while it is engine's.
func (r *stuckRead) settled() []Stuck {
	r.fold()
	explained := map[string]bool{}
	for _, s := range r.found {
		if s.Reason != StuckWaiting && s.Reason != StuckQuiet {
			explained[s.Item] = true
		}
	}
	out := []Stuck{}
	for _, key := range r.order {
		if r.found[key] == nil {
			continue
		}
		s := *r.found[key]
		if s.Reason == StuckWaiting || s.Reason == StuckQuiet {
			if _, queued := r.tx.QueueEntry(s.Item); queued || explained[s.Item] {
				continue
			}
			if s.Reason == StuckWaiting && r.tx.WaitsOnEngine(r.item(s.Item)) {
				continue
			}
		}
		s.Name, s.Tried = workName(r.tx, r.item(s.Item), r.item), r.tried[s.Item]
		if s.Reason == StuckBlocked || s.Reason == StuckRecovery {
			s.Fleet = r.fleet[s.Item]
		}
		out = append(out, s)
	}
	slices.SortStableFunc(out, func(a, b Stuck) int {
		return cmp.Or(a.Since.Compare(b.Since), cmp.Compare(Number(a.Item), Number(b.Item)))
	})
	return out
}
