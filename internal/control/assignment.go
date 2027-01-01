package control

import (
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// The operations on assignments, each served only where Service.Delegation is
// set. A session's own execution checkpoints, waits, resumes, finishes and
// fails its assignment; any session of the repository spawns, stops and
// retries one. Only the coordinator claims one for a host.
const (
	OpAssignmentSpawn      = "assignment-spawn"
	OpAssignmentGet        = "assignment-get"
	OpAssignmentShow       = "assignment-show"
	OpAssignmentList       = "assignment-list"
	OpAssignmentStop       = "assignment-stop"
	OpAssignmentRetry      = "assignment-retry"
	OpAssignmentClaim      = "assignment-claim"
	OpAssignmentCheckpoint = "assignment-checkpoint"
	OpAssignmentWait       = "assignment-wait"
	OpAssignmentResume     = "assignment-resume"
	OpAssignmentFinish     = "assignment-finish"
	OpAssignmentFail       = "assignment-fail"
)

// assignmentOps are all of them, and delegationOps those that change one: the
// access log has every request for one of these, in the session's group too.
var (
	assignmentOps = append([]string{OpAssignmentGet, OpAssignmentShow, OpAssignmentList}, delegationOps...)
	delegationOps = []string{OpAssignmentSpawn, OpAssignmentStop, OpAssignmentRetry, OpAssignmentClaim,
		OpAssignmentCheckpoint, OpAssignmentWait, OpAssignmentResume, OpAssignmentFinish, OpAssignmentFail}
)

// KindAssignment is the kind of the stand-in item of an assignment
// (Assignment.item), which is no record of items.
const KindAssignment = "assignment"

// assignmentPrefix opens an assignment's ID.
const assignmentPrefix = "s"

// assignmentRef matches an assignment's ID, whether or not there is one. Its
// digits are bounded, as a longer number would wrap around to another's.
var assignmentRef = regexp.MustCompile(`^` + assignmentPrefix + `[1-9][0-9]{0,17}$`)

// IsAssignment reports whether ref is an assignment's ID, in either case.
func IsAssignment(ref string) bool { return assignmentRef.MatchString(strings.ToLower(ref)) }

// assignmentTakers are the other operations that may name one.
var assignmentTakers = append([]string{"updates", "say", "ask"}, fileOps...)

// What an assignment's session is for.
const (
	RoleResearch = "research"
	RolePlanning = "planning"
)

// The states of an assignment. A failed one can be queued again by a retry;
// completed and stopped are final.
const (
	AssignmentQueued    = "queued"
	AssignmentRunning   = "running"
	AssignmentWaiting   = "waiting"
	AssignmentCompleted = "completed"
	AssignmentFailed    = "failed"
	AssignmentStopped   = "stopped"
)

var assignmentStates = []string{AssignmentQueued, AssignmentRunning, AssignmentWaiting, AssignmentCompleted, AssignmentFailed, AssignmentStopped}

// Why the attempt of an assignment ended, when not stopped (EndStopped).
const (
	EndAssignmentDone   = "assignment-completed"
	EndAssignmentFailed = "assignment-failed"
)

const (
	// objectiveMax is the most characters of an objective.
	objectiveMax = 2000
	// assignmentWorkMax is how much work one assignment refers to.
	assignmentWorkMax = 20
	// assignmentPage is how many assignments a list returns.
	assignmentPage = 50
)

// Assignment is one problem that a session delegated to a session of its own.
// It is no plan, task or item: nothing approves, dispatches, merges or counts
// it with implementation work. It outlives its attempts and its requester.
type Assignment struct {
	ID   string `json:"id"`
	Role string `json:"role"`
	// Collaborative is set when the operator is to take part in its session.
	Collaborative bool   `json:"collaborative,omitempty"`
	Repo          string `json:"repo"`
	// Initiative is the one it belongs to, or empty, and Work the plans, tasks,
	// initiatives and assignments it is for.
	Initiative  string   `json:"initiative,omitempty"`
	Work        []string `json:"work,omitempty"`
	Objective   string   `json:"objective"`
	Deliverable string   `json:"deliverable,omitempty"`
	Constraints string   `json:"constraints,omitempty"`
	Brief       string   `json:"brief,omitempty"`
	// Asked is the operator's own request that a session passed on, or nil.
	Asked *HumanRequest `json:"asked,omitempty"`
	// Requester asked for it. Parent is the assignment whose session did, or
	// empty, and Root the first of that line, itself when it has no parent.
	// None ever changes.
	Requester Requester `json:"requester"`
	Parent    string    `json:"parent,omitempty"`
	Root      string    `json:"root"`
	State     string    `json:"state"`
	// Reason is what a waiting one waits for, or why one failed or stopped.
	Reason string `json:"reason,omitempty"`
	// WaitFor is what a waiting one named: its children and its questions.
	WaitFor []string `json:"wait_for,omitempty"`
	// Attempt is its latest execution, or empty.
	Attempt    string          `json:"attempt,omitempty"`
	Checkpoint *AssignmentNote `json:"checkpoint,omitempty"`
	Result     *AssignmentNote `json:"result,omitempty"`
	Version    int             `json:"version"`
	Created    time.Time       `json:"created"`
	Updated    time.Time       `json:"updated"`
	// Ended is when it completed, failed or stopped, and EndedBy the author of
	// that.
	Ended   time.Time `json:"ended,omitzero"`
	EndedBy string    `json:"ended_by,omitempty"`
}

// Requester is who asked for an assignment, whichever attempt it runs in: the
// session of item ID, or the operator. Kind tells a planning conversation from
// the planner of the same plan, and both from their initiative's main session
// (roleOf). Attempt is the one it asked in.
type Requester struct {
	Kind    string `json:"kind"`
	ID      string `json:"id,omitempty"`
	Attempt string `json:"attempt,omitempty"`
}

// HumanRequest is where the operator asked for what a session then delegated:
// the update that holds their words, and the attempt that quoted them. It keeps
// no words, which may be private to that session's conversation, and it is no
// consent to anything.
type HumanRequest struct {
	Update  int    `json:"update"`
	Attempt string `json:"attempt"`
}

// AssignmentNote is a checkpoint or a result, and the attempt that wrote it.
type AssignmentNote struct {
	Text    string    `json:"text"`
	Attempt string    `json:"attempt"`
	At      time.Time `json:"at"`
}

// AssignmentRequest is what a spawn asks for. The server derives the rest.
type AssignmentRequest struct {
	Role          string `json:"role"`
	Collaborative bool   `json:"collaborative,omitempty"`
	Objective     string `json:"objective"`
	Deliverable   string `json:"deliverable,omitempty"`
	Constraints   string `json:"constraints,omitempty"`
	Brief         string `json:"brief,omitempty"`
	// Quote is the operator's words that a session passes this request on for.
	Quote string `json:"quote,omitempty"`
	// Repo is the operator's to name, as a session's is its own.
	Repo string `json:"repo,omitempty"`
	// Initiative is nil for the caller's own, and empty for none.
	Initiative *string  `json:"initiative,omitempty"`
	Work       []string `json:"work,omitempty"`
}

// underWay reports whether an execution may work on a.
func (a Assignment) underWay() bool {
	return a.State == AssignmentRunning || a.State == AssignmentWaiting
}

// item stands in for a where a check reads an item's repository and group.
func (a Assignment) item() Item {
	if a.ID == "" {
		return Item{}
	}
	out := Item{ID: a.ID, Kind: KindAssignment, Repo: a.Repo, State: a.State, Version: a.Version}
	if a.Initiative != "" {
		out.Initiative = &InitiativeLink{ID: a.Initiative}
	}
	return out
}

// subject is the item id, or the stand-in of the assignment id.
func (t *Tx) subject(id string) Item {
	if as, ok := t.Assignment(id); ok {
		return as.item()
	}
	return t.item(id)
}

// roleOf is what the session of attempt at, which is owner's, is.
func roleOf(at Attempt, owner Item) string {
	switch {
	case at.Planning != "":
		return "planning"
	case owner.Kind == KindInitiative, owner.Kind == KindAssignment:
		return owner.Kind
	case owner.Kind == "plan":
		return "planner"
	}
	return "executor"
}

func requesterOf(tx *Tx, a Actor) Requester {
	if a.Role != "worker" {
		return Requester{Kind: a.Role}
	}
	at := tx.attempt(a.Attempt)
	return Requester{Kind: roleOf(at, tx.subject(at.Item)), ID: at.sessionKey(), Attempt: at.ID}
}

// named are the items and assignments q names.
func (q *AssignmentRequest) named() []string {
	if q == nil {
		return nil
	}
	return append([]string{q.Repo, q.initiative()}, q.Work...)
}

func (q *AssignmentRequest) initiative() string {
	if q == nil || q.Initiative == nil {
		return ""
	}
	return *q.Initiative
}

// assignmentRefs copies what r says of an assignment, so that its references
// can be resolved in place, and returns those to work and to a repository,
// whose slug it resolves itself. An assignment's own ID has no name to resolve,
// only its case.
func assignmentRefs(tx *Tx, r *Request) (refs, repos []*string) {
	lower := func(ref *string) {
		if id := strings.ToLower(*ref); assignmentRef.MatchString(id) {
			*ref = id
		}
	}
	if slices.Contains(assignmentTakers, r.Op) || slices.Contains(assignmentOps, r.Op) {
		lower(&r.ID)
	}
	slug := func(ref *string) {
		if !strings.Contains(*ref, "/") {
			return
		}
		if repo, ok := tx.RepoBySlug(*ref); ok {
			*ref = repo.ID
		}
	}
	if r.Op == OpAssignmentList {
		slug(&r.ID)
	}
	r.WaitFor = slices.Clone(r.WaitFor)
	for i := range r.WaitFor {
		lower(&r.WaitFor[i])
	}
	if r.Assignment == nil {
		return nil, nil
	}
	q := *r.Assignment
	r.Assignment, q.Work = &q, slices.Clone(q.Work)
	if q.Initiative != nil {
		id := *q.Initiative
		q.Initiative = &id
		refs = append(refs, &id)
	}
	for i := range q.Work {
		lower(&q.Work[i])
		refs = append(refs, &q.Work[i])
	}
	slug(&q.Repo)
	return refs, []*string{&q.Repo}
}

// assignmentField refuses what a spawn asks for on any other operation, and on
// an operation on assignments whatever it does not take.
func assignmentField(r Request) error {
	if (r.Assignment != nil) != (r.Op == OpAssignmentSpawn) {
		return problem(400, "%s, and only it, says what to delegate", OpAssignmentSpawn)
	}
	if r.Tree && r.Op != OpAssignmentStop || len(r.WaitFor) > 0 && r.Op != OpAssignmentWait {
		return problem(400, "only %s takes a tree, and only %s what to wait for", OpAssignmentStop, OpAssignmentWait)
	}
	if !slices.Contains(assignmentOps, r.Op) {
		return nil
	}
	takes := Request{Op: r.Op, Key: r.Key, Assignment: r.Assignment}
	switch r.Op {
	case OpAssignmentSpawn:
	case OpAssignmentGet, OpAssignmentShow:
		takes.ID = r.ID
	case OpAssignmentList:
		takes.ID, takes.State, takes.After = r.ID, r.State, r.After
	case OpAssignmentClaim:
		takes.ID, takes.Version, takes.Body, takes.State = r.ID, r.Version, r.Body, r.State
	case OpAssignmentRetry, OpAssignmentResume:
		takes.ID, takes.Version = r.ID, r.Version
	default:
		takes.ID, takes.Version, takes.Body, takes.Tree, takes.WaitFor = r.ID, r.Version, r.Body, r.Tree, r.WaitFor
	}
	if fingerprint(r) != fingerprint(takes) {
		return problem(400, "%s takes nothing else of a request", r.Op)
	}
	return nil
}

// passage is text without the space around it. What names it must say
// something when needed.
func passage(what, text string, needed bool) (string, error) {
	text = strings.TrimSpace(text)
	switch {
	case text == "" && needed:
		return "", problem(400, "%s is required", what)
	case len(text) > MaxRepairBody || strings.ContainsRune(text, 0):
		return "", problem(400, "%s is at most %d bytes of text: keep the rest in a file", what, MaxRepairBody)
	}
	return text, nil
}

// assignment is what q says of a new one, checked, without its place.
func (q AssignmentRequest) assignment() (Assignment, error) {
	out := Assignment{Role: q.Role, Collaborative: q.Collaborative}
	if q.Role != RoleResearch && q.Role != RolePlanning {
		return out, problem(400, "an assignment is for %s or %s", RoleResearch, RolePlanning)
	}
	for _, f := range []struct {
		what   string
		from   string
		to     *string
		needed bool
	}{{"an objective", q.Objective, &out.Objective, true}, {"a deliverable", q.Deliverable, &out.Deliverable, false}, {"constraints", q.Constraints, &out.Constraints, false}, {"a brief", q.Brief, &out.Brief, false}} {
		var err error
		if *f.to, err = passage(f.what, f.from, f.needed); err != nil {
			return out, err
		}
	}
	if n := utf8.RuneCountInString(out.Objective); n > objectiveMax {
		return out, problem(400, "an objective has %d characters: at most %d fit", n, objectiveMax)
	}
	return out, nil
}
