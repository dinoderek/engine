package control

import (
	"cmp"
	"slices"
	"strings"
	"time"
)

// QueueSession is a session with an execution that has not ended.
type QueueSession struct {
	QueueRef
	Attempt string    `json:"attempt"`
	Role    string    `json:"role"`
	Harness string    `json:"harness"`
	State   string    `json:"state"`
	Started time.Time `json:"started"`
	// Slot is how the session stands to its host's slots, one of the Slot
	// constants, as of the last pass that read the host.
	Slot string `json:"slot"`
	// Observed is what its window last showed, and LastSeen when.
	Observed string       `json:"observed"`
	LastSeen time.Time    `json:"last_seen,omitzero"`
	Wait     string       `json:"wait,omitempty"` // an EngineWait's reason, while it stands
	Loan     *QueueLoan   `json:"loan,omitempty"`
	Checks   *QueueChecks `json:"checks,omitempty"`
	Causes   []QueueCause `json:"causes,omitempty"`
	// Tests are the gates its host reported, running first. None is no sign
	// that it runs no test.
	Tests []QueueTesting `json:"tests,omitempty"`
}

// How a session stands to its host's slots.
const (
	SlotStarting = "starting"
	SlotHeld     = "held"
	// SlotReserved is a parked session with a slot reserved to wake it.
	SlotReserved = "reserved"
	SlotParked   = "parked"
	// SlotBorrowed runs on the slot of the session its Loan names.
	SlotBorrowed = "borrowed"
)

// QueueLoan is a session's part in lending a slot, With the other's task.
type QueueLoan struct {
	State string `json:"state"`
	With  string `json:"with,omitempty"`
}

// The states of a QueueLoan: the lender's two, then the borrower's three.
const (
	LoanLent       = "lent"
	LoanRecalling  = "recalling"
	LoanBorrowing  = "borrowing"
	LoanRecalled   = "recalled"
	LoanYielded    = "yielded"
	checksRunning  = "running"
	checksEnded    = "ended"
	checksUnproven = "unconfirmed"
)

// QueueChecks are the pull request checks a session waits for, at the Head it
// waits on. State is running while an observation of them is fresh, ended once
// they are to be checked again, else unconfirmed.
type QueueChecks struct {
	PR    string `json:"pr"`
	Head  string `json:"head"`
	State string `json:"state"`
	// Since is when engine first saw them running at Head, and Checked when it
	// last did: GitHub may have started them before Since.
	Since   time.Time `json:"observed_since,omitzero"`
	Checked time.Time `json:"checked,omitzero"`
}

func (q *queueRead) sessions() {
	for _, row := range q.facts.sessions {
		at := q.facts.attempts[row.Item]
		if at.State == "ended" {
			continue
		}
		item := q.tx.item(row.Item)
		s := QueueSession{QueueRef: q.ref(item, at.Host), Attempt: at.ID, Role: row.Role, Harness: at.Harness, State: item.State,
			Started: at.Started, Slot: q.slot(at), Observed: row.Observed, LastSeen: row.LastSeen, Loan: q.loan(at), Causes: q.take(item.ID), Tests: q.tests(at)}
		if item.Kind == "task" && q.tx.WaitsOnEngine(item) {
			s.Wait = at.Wait.Reason
		}
		if c := at.CI; c.Request != 0 && q.tx.BoundCI(at) {
			s.Checks = &QueueChecks{PR: c.PR, Head: c.Head, Since: c.Since, Checked: c.Checked, State: checksUnproven}
			switch {
			case c.Ready != 0:
				s.Checks.State = checksEnded
			case c.Pending(q.out.At):
				s.Checks.State = checksRunning
			}
		}
		q.out.Sessions = append(q.out.Sessions, s)
	}
	slices.SortFunc(q.out.Sessions, func(a, b QueueSession) int {
		return cmp.Or(strings.Compare(a.Host, b.Host), strings.Compare(a.Repo, b.Repo), Number(a.ID)-Number(b.ID), strings.Compare(a.ID, b.ID))
	})
}

// slot trusts a wake's reservation only until the wake: the pass that made it
// may have sent it since.
func (q *queueRead) slot(at Attempt) string {
	switch {
	case at.Parked:
		return SlotParked
	case q.pass.Capacity.Waking[at.ID] && !at.Woke.After(q.pass.Fleet.At):
		return SlotReserved
	case at.Loan.From != "":
		return SlotBorrowed
	case at.State == "dispatching":
		return SlotStarting
	}
	return SlotHeld
}

func (q *queueRead) loan(at Attempt) *QueueLoan {
	with := func(id string) string { return q.tx.attempt(id).Item }
	switch l := at.Loan; {
	case l.Resume != 0:
		return &QueueLoan{State: LoanYielded, With: with(l.From)}
	case l.From != "" && l.Recall:
		return &QueueLoan{State: LoanRecalled, With: with(l.From)}
	case l.From != "":
		return &QueueLoan{State: LoanBorrowing, With: with(l.From)}
	case at.CI.Borrower == "":
		return nil
	}
	l := QueueLoan{State: LoanLent, With: with(at.CI.Borrower)}
	if q.tx.attempt(at.CI.Borrower).Loan.Recall {
		l.State = LoanRecalling
	}
	return &l
}

// QueueTurn is a place in a repository's finalisation turn on one host: Place
// 0 has the turn, or is offered it, and the rest wait in order.
type QueueTurn struct {
	QueueRef
	Attempt string `json:"attempt"`
	Place   int    `json:"place"`
	State   string `json:"state"`
	// Asked is when it asked for the turn, and Granted when its window began.
	Asked    time.Time `json:"asked,omitzero"`
	Granted  time.Time `json:"granted,omitzero"`
	Deadline time.Time `json:"deadline,omitzero"`
	// Remaining is what is left of the window, in seconds: of a paused turn
	// when its clock stopped, at Paused, and of one that gave the turn back
	// what it returns with. It is missing when no window has begun.
	Remaining *int64    `json:"remaining_seconds,omitempty"`
	Paused    time.Time `json:"paused,omitzero"`
	// Why says what the place waits on, or why its clock is stopped.
	Why string `json:"why,omitempty"`
}

// The states of a QueueTurn.
const (
	TurnHeld   = "held"
	TurnPaused = "paused"
	// TurnOffered is not yet begun: other merges wait on it all the same.
	TurnOffered = "offered"
	// TurnOverdue is past its deadline, and TurnKept so while recovery keeps
	// it: no other merge waits on it then.
	TurnOverdue = "overdue"
	TurnKept    = "kept"
	TurnWaiting = "waiting"
)

func (q *queueRead) turns() {
	for _, repo := range q.tx.ItemsByKindUnder("repo", "") {
		if repo.Final == nil {
			continue
		}
		for _, f := range q.tx.FinalByHost(repo) {
			if f.Holder != nil {
				q.out.Turns = append(q.out.Turns, q.holder(*f.Holder))
			}
			for i, w := range f.Waiting {
				q.out.Turns = append(q.out.Turns, q.waiter(f, i, w))
			}
		}
	}
	slices.SortStableFunc(q.out.Turns, func(a, b QueueTurn) int {
		return cmp.Or(strings.Compare(a.Host, b.Host), strings.Compare(a.Repo, b.Repo), a.Place-b.Place)
	})
}

func (q *queueRead) turn(t FinalTurn, place int, state string) QueueTurn {
	return QueueTurn{QueueRef: q.ref(q.tx.item(t.Task), t.Host), Attempt: t.Attempt, Place: place, State: state,
		Asked: q.tx.update(t.Asked).At, Granted: t.Granted, Deadline: t.Deadline, Paused: t.Paused}
}

func (q *queueRead) holder(t FinalTurn) QueueTurn {
	row, now := q.turn(t, 0, TurnHeld), q.out.At
	if t.Pending() {
		row.State, row.Why = TurnOffered, "its session is being woken with it"
		if t.Handoff.Failure != "" {
			row.Why += "; the last wake failed: " + Summary(t.Handoff.Failure)
		}
		row.Remaining = seconds(t.Remaining)
		return row
	}
	if !t.Paused.IsZero() {
		now, row.State, row.Why = t.Paused, TurnPaused, "its clock is stopped until its session has its slot back"
		if by := q.tx.attempt(q.tx.attempt(t.Attempt).CI.Borrower).Item; by != "" {
			row.Why += " from " + summaryName(q.tx, by)
		}
	}
	left := max(0, t.Deadline.Sub(now))
	secs := int64(left / time.Second)
	row.Remaining = &secs
	switch {
	case t.Kept:
		row.State, row.Why = TurnKept, "past its deadline and kept for recovery: other merges go on"
	case left == 0:
		row.State, row.Why = TurnOverdue, "past its deadline: the next pass releases it"
	}
	return row
}

// waiter is the turn of f's waiter i, t.
func (q *queueRead) waiter(f Finalisation, i int, t FinalTurn) QueueTurn {
	row := q.turn(t, i+1, TurnWaiting)
	row.Remaining = seconds(t.Remaining)
	switch again := t.Handoff.Again; {
	case i > 0:
		row.Why = "behind " + summaryName(q.tx, f.Waiting[i-1].Task)
	case f.Holder != nil:
		row.Why = "behind " + summaryName(q.tx, f.Holder.Task)
	case q.out.At.Before(again):
		row.Why = "its last offer was not taken: offered again from " + again.UTC().Format(time.RFC3339)
	case q.tx.attempt(t.Attempt).Parked:
		row.Why = "next: its session waits for a slot"
	default:
		row.Why = "next: its session is not at its prompt yet, or the next pass offers it"
	}
	return row
}

// seconds is d where a window has begun.
func seconds(d time.Duration) *int64 {
	if d == 0 {
		return nil
	}
	n := int64(d / time.Second)
	return &n
}
