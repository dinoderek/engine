// Package reconcile is the server coordinator's decision core. Decide reads
// one View, a coordinated plan with its server records
// and what the hosts show of its sessions, and returns the pass's actions.
// It is pure: it reads only the View, changes nothing, and knows no CLI.
package reconcile

import (
	"slices"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
)

// View is everything one pass decides on.
type View struct {
	// Allowed limits new task starts to this scheduling turn. Nil admits all.
	Allowed map[string]bool
	Now     time.Time
	// Root is the coordinated plan.
	Root Item
	// Tasks are the plan's tasks by number.
	Tasks []Item
	// Lint is the plan's lint problems, for a plan with tasks.
	Lint  []string
	Fleet Fleet
}

// Item is one plan or task, with the records and observation a pass
// decides on.
type Item struct {
	control.Item
	// Current is the item's current attempt; its ID is empty when it has none.
	Current control.Attempt
	// Name is the item's session name, its tmux window's on any host.
	Name string
	// Session is the current attempt's session as the hosts show it, nil
	// when the item has no attempt or its attempt vanished.
	Session *Session
	// Vanished is true when the current attempt ended vanished, in an early
	// death, by a move or refused: the task is dispatched again.
	Vanished bool
	// LimitHeld blocks redispatch after a death while auto recovery decides.
	// LimitResume pins an authorized redispatch to its old host and harness.
	LimitHeld   bool
	LimitResume control.Attempt
	// PriorLimit is the limit death whose resume a config refusal followed.
	PriorLimit control.Attempt
	// Moved is the operator's move or stop, or the wait on another task, the next
	// dispatch still follows when the current attempt, its dispatch, ended refused (control.EndRefused) or
	// is still reserved; a current attempt that ended moved
	// (control.Attempt.Moved) is its own move.
	Moved control.Attempt
	// Question is the item's own unresolved operator question, or 0.
	Question int
	// PlanHold is the open plan question that keeps the task from a new
	// start, or 0. A task with an earlier attempt is never held by it.
	PlanHold int
	// RepoRequires are the capabilities the item's repository requires of
	// every task's host, on top of the card's own.
	RepoRequires []string
	// Blocked are the dependencies that are not done.
	Blocked []string
	// Resume is true when an earlier attempt opened a window, so the next
	// dispatch resumes the item's own branch.
	Resume bool
	// Refused are the item's attempts that ended control.EndRefused for
	// their host's own setup, not by the operator's stop or move, whose host
	// and harness placement avoids for a while (Want.Refused).
	Refused []control.Attempt
	// Stopped is true when the operator or its own session stopped the current
	// attempt, or it ended to wait on another task: its session is over, and
	// is released as a moved one's (Strays).
	Stopped bool
	// Claimed is true when the current attempt's session claimed its task
	// (control.Claimed).
	Claimed bool
	// NewestUpdate is the ID of the newest update the current attempt
	// wrote, or 0.
	NewestUpdate int
	// Merge is the request of the task's merge queue entry, nil when it has
	// none; Queue is that entry.
	Merge *control.Update
	Queue *control.QueueEntry
	// FinalTurn is its repository's finalisation turn when the task holds
	// it, else nil.
	FinalTurn *control.FinalTurn
	// MergedAt is when the coordinator recorded the item's merge, or its
	// integration into its plan's branch, or when it finished without a
	// change, or zero.
	MergedAt time.Time
	// MergedHead is the head commit the PR merged at, or the branch had when
	// the task finished without a change, or "" when unknown.
	MergedHead string
	// Cleaned is the task's newest cleanup report, nil when it has none.
	Cleaned *control.Update
	// Strays are the windows the task's attempts that ended moved, stopped
	// or waiting still have on hosts that answered, oldest first: each is released, pushing
	// its branch first, and the task waits for them. StrayUnknown is set
	// when such an attempt, not yet released, is on a host that could not be
	// read, so its window may still be there.
	Strays       []Stray
	StrayUnknown bool
	// Crashes counts the crashes in a row that end with the current attempt
	// (control.Crashes).
	Crashes int
	// Revival is recovery's resume, restart or move of the item after its
	// current attempt's death, from the open death incident about that
	// death: applied, or proposed in advise mode, which releases the next
	// dispatch to placement as legacy places it. Zero when it has none
	// (deathrecovery.go).
	Revival control.RecoveryAction
	// Withheld is set while recovery handles the item's next dispatch in
	// placement's place: placement leaves it, and its slot, to the rest.
	Withheld bool
	// Settled is set while the death of the item's current attempt is not
	// the death class's: once recovery's hold of it took effect, so the
	// operator's resume returns the item to legacy, which dispatches it;
	// and while the host class handles an event on its host.
	Settled bool
	// ReleaseFailed is the release of the current attempt's session, or of
	// its kept worktree after its plan's delivery, that keeps failing, nil
	// when its last release did not fail.
	ReleaseFailed *ReleaseFailure
}

// Stray is a moved, stopped or waiting attempt's window, as its host shows it.
type Stray struct {
	Attempt control.Attempt
	Session Session
}

// Kind is what an action does.
type Kind string

// The actions a pass can take.
const (
	// Dispatch reserves an attempt and launches a planner or executor.
	Dispatch Kind = "dispatch"
	// SetState moves a plan to planned or done; control.PlanStatus derives
	// the rest.
	SetState Kind = "state"
	// EndAttempt ends an attempt whose window died: the server decides
	// vanished, early-death or failed (control.Service.EndDead).
	EndAttempt Kind = "end"
	// Notice tells the operator once per key.
	Notice Kind = "notice"
	// Resume types continue after a usage limit resets.
	Resume Kind = "resume"
	// Release closes a finished session's window and worktree on its host.
	Release Kind = "release"
	// Merge calls the merge op on the host of a merge queue entry's task:
	// a merge for the head, a check for a waiting entry.
	Merge Kind = "merge"
	// Deliver records a plan's final PR merged and landed (Head, Commit);
	// FinalRefuse ends a final request its merge refused (Text, Parts);
	// MergedOutside records the final PR merged at another head (Text).
	Deliver       Kind = "deliver"
	FinalRefuse   Kind = "final-refuse"
	MergedOutside Kind = "merged-outside"
	// QueueStep changes a merge queue entry.
	QueueStep Kind = "queue"
	// Stop clears the root's coordination intent.
	Stop Kind = "stop"
)

// Action is one thing a pass does. Only the fields of its Kind are set.
type Action struct {
	Lender string
	// Seen is when the fleet of a Dispatch was read.
	Seen time.Time
	Kind Kind
	// Item is the plan or task acted on; for Stop, the root.
	Item string
	// Attempt is the attempt an EndAttempt, Resume, Release or Merge acts
	// on, or the one a Notice marks.
	Attempt string
	// Text says why: the notice's body, the ended attempt's reason, or the
	// log line.
	Text string
	// Parts are a notice's parts (a Notice's, a SetState's or a Release's,
	// when Key is set): its kind, lead, detail and next step. Text is
	// their join. Thread keeps the notice on the task's thread, addressed
	// to no one.
	Parts  control.Parts
	Thread bool
	// Stuck is the reason (control.StuckReasons) a NoticeStuck's condition
	// leaves the item stuck for as long as it lasts (Causes), and Why says
	// so where the lead, told once, gives the condition's age.
	Stuck, Why string
	// Unread is a Stuck that only an unread host makes: it counts after
	// control.RefusedWaitLimit.
	Unread bool
	// Ways are what closes each way to start a Stuck item, or its session's
	// way on (control.Cause.Ways).
	Ways []string
	// Tail is the pane log's end an EndAttempt records.
	Tail string
	// OOM is an EndAttempt of a window its host says the kernel's OOM
	// killer ended, with the most memory it held, zero when unknown.
	OOM        bool
	MemoryPeak int64
	// AtLimit is an EndAttempt of a window that died at a usage limit,
	// resetting at ResetsAt; Probe is set when the attempt tried a host ×
	// harness already at a limit, so its end tells no one.
	AtLimit bool
	Probe   bool
	// Host, Harness and Resume are where and how a Dispatch launches, and
	// Rule the placement rule that picked its harness. A host's Notice sets
	// Host to the host it is about.
	Host    string
	Harness string
	Rule    string
	Resume  bool
	// State is the plan state a SetState sets. Key, when set, is a notice
	// with Text sent once the state is set.
	State string
	// Key dedupes a Notice, or the notice a Release sends: one notice per
	// item and key.
	Key string
	// Stalled is the session start, the wait, or the last activity of a
	// quiet session, which a stall or quiet Notice flags.
	Stalled time.Time
	// Limit is the reset a limit Notice marks as alerted, far or stuck.
	Limit int64
	Far   bool
	// ResetsAt is the reset a Resume continues after, or an AtLimit
	// EndAttempt's.
	ResetsAt int64
	// Session is the window a Resume types into or a Release closes.
	Session Session
	// Done is a Release of a done task's session: the host runs the repo's
	// own worktree release too, and deletes the branch once it is merged.
	Done bool
	// Moved is a Release of a moved, stopped or waiting attempt's session:
	// the host pushes its branch first, and keeps its worktree and branch.
	// Stopped, set beside it, keeps both but pushes nothing.
	Stopped bool
	Moved   bool
	// Keep is a Release of an integrated task's session: as for a stopped
	// one, the host keeps its worktree and branch, which its plan's
	// delivery still needs.
	Keep bool
	// Head is the head commit a done task's PR merged at, or a Deliver's;
	// Commit is the merge commit a Deliver landed.
	Head   string
	Commit string
	// Landed is a Deliver's reply, which says how it merged while behind.
	Landed hostops.Merged
	// Bind is a Merge's binding of a plan's final PR.
	Bind *hostops.PlanMerge
	// Approval is a Merge's standing approval of its head while behind.
	Approval int
	// Fix is a FinalRefuse's advice to the executor, when the refusal is
	// not the plan's to repair.
	Fix string
	// Entry is the merge queue entry a Merge acts on, Request its newest
	// request.
	Entry   control.QueueEntry
	Request control.Update
	// Step is the change a QueueStep makes.
	Step *control.QueueStep
}

// open reports whether the item is unfinished: neither done nor dropped.
func (t Item) open() bool { return !control.Closed(t.State) }

// state is the item's state as coordination reads it: a vanished attempt
// leaves its task ready to dispatch again, unless an operator question
// parks it.
func (t Item) state() string {
	if t.Vanished && t.Question == 0 {
		return "todo"
	}
	return t.State
}

// claimStates are the task states an executor holds the task in.
var claimStates = []string{"running", "needs-human", "in-review"}

// claimed reports whether an executor holds the task.
func (t Item) claimed() bool { return slices.Contains(claimStates, t.state()) }

// taken reports whether the task may not start: it is held, or failed.
func (t Item) taken() bool { return t.claimed() || t.state() == "failed" }

// moveHeld reports whether a moved task waits before its next dispatch
// (MoveWait).
func (v View) moveHeld(t Item) bool { return v.MoveWait(t) != "" }

// AtHardStop reports whether the item waits on the operator: it is in
// needs-human, or has its own unresolved question. A session's wait there
// is the protocol's, so it never counts toward a stall.
func (t Item) AtHardStop() bool { return t.State == "needs-human" || t.Question > 0 }

// Wakeable reports whether a pointer at new updates may be typed into the
// item's session: the session is idle, so typing cuts into no turn, and the
// item is at no hard stop.
func (t Item) Wakeable() bool { return t.Listening() && !t.AtHardStop() }

// Listening is Wakeable at a hard stop too: only the answer to what its
// operator typed in the pane is worth a pointer there.
func (t Item) Listening() bool {
	return t.Session != nil && t.Session.Idle() && !t.Stopped
}

// observed returns the item's session, or a zero one that is neither live
// nor unknown.
func (t Item) observed() Session {
	if t.Session == nil {
		return Session{}
	}
	return *t.Session
}

// Sessions are the items with an observed session, the root first, each
// once.
func (v View) Sessions() []Item {
	var out []Item
	for _, t := range append([]Item{v.Root}, v.Tasks...) {
		if t.Session != nil && !slices.ContainsFunc(out, func(o Item) bool { return o.ID == t.ID }) {
			out = append(out, t)
		}
	}
	return out
}
