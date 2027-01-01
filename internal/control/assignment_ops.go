package control

import (
	"cmp"
	"fmt"
	"slices"
	"time"
)

// assignments runs an operation on assignments. Each change is an update on the
// assignment, of the operation's own kind, in the same transaction.
func (s Service) assignments(tx *Tx, a Actor, r Request) (Response, error) {
	switch r.Op {
	case OpAssignmentSpawn:
		return s.spawn(tx, a, r)
	case OpAssignmentList:
		return listAssignments(tx, a, r)
	}
	as, ok := tx.Assignment(r.ID)
	switch {
	case a.Role == "worker" && !readable(tx, a, r.ID):
		// The same whether there is one.
		return Response{}, problem(403, "%s is outside this execution's scope", r.ID)
	case !ok:
		return Response{}, problem(404, "unknown assignment %s", r.ID)
	}
	switch r.Op {
	case OpAssignmentGet:
		return Response{Assignment: &as, Attempts: tx.AttemptsFor(as.ID)}, nil
	case OpAssignmentStop:
		return s.stopAssignment(tx, a, r, as)
	case OpAssignmentRetry:
		return s.retryAssignment(tx, a, r, as)
	case OpAssignmentClaim:
		return s.claimAssignment(tx, a, r, as)
	}
	return s.reportAssignment(tx, a, r, as)
}

// spawn queues the assignment r asks for. The same requester and key find the
// same one for good, from a later attempt too, where a receipt is its
// attempt's alone and expires.
func (s Service) spawn(tx *Tx, a Actor, r Request) (Response, error) {
	if err := manages(a); err != nil {
		return Response{}, err
	}
	by := requesterOf(tx, a)
	request, digest := fingerprint([]string{by.Kind, by.ID, r.Key}), fingerprint(r.Assignment)
	if was, same, ok := tx.requested(request, digest); ok {
		if !same {
			return Response{}, problem(409, "request key was already used for a different assignment, %s", was.ID)
		}
		return Response{Assignment: &was, replayed: true}, nil
	}
	as, err := r.Assignment.assignment()
	if err != nil {
		return Response{}, err
	}
	if err := placeAssignment(tx, a, *r.Assignment, &as); err != nil {
		return Response{}, err
	}
	as.ID, as.State, as.Version, as.Requester = tx.NextID(assignmentPrefix), AssignmentQueued, 1, by
	as.Created = s.now()
	as.Updated, as.Root = as.Created, as.ID
	if parent, ok := tx.Assignment(by.ID); ok {
		as.Parent, as.Root = parent.ID, parent.Root
	}
	tx.addAssignment(as, request, digest)
	tx.AppendUpdate(a, Request{ID: as.ID}, r.Op, as.Objective, as.Created)
	return Response{Assignment: &as}, nil
}

// placeAssignment sets the repository, the initiative and the work of as from
// q, or from the caller's session, and checks each: sharedScope has held a
// session to its repository, and a reference may not join two.
func placeAssignment(tx *Tx, a Actor, q AssignmentRequest, as *Assignment) error {
	as.Repo, as.Initiative = q.Repo, q.initiative()
	if a.Role == "worker" {
		owner := executionOwner(tx, a)
		as.Repo = owner.Repo
		if q.Initiative == nil {
			as.Initiative = openInitiative(tx, owner)
		}
	} else if as.Repo == "" {
		as.Repo = tx.item(as.Initiative).Repo
	}
	if tx.item(as.Repo).Kind != "repo" || q.Repo != "" && q.Repo != as.Repo {
		return problem(400, "name the repository of the assignment, or its initiative")
	}
	if as.Initiative != "" {
		if _, err := joinable(tx, Item{ID: "the assignment", Repo: as.Repo}, as.Initiative); err != nil {
			return err
		}
	}
	for _, id := range q.Work {
		work := tx.subject(id)
		switch {
		case work.ID == "" || work.Kind == "repo":
			return problem(404, "unknown work %q: name a plan, a task, an initiative or an assignment", id)
		case work.Repo != as.Repo:
			return problem(400, "%s is in another repository than the assignment", id)
		case work.Deleted != nil || Root(tx, work).Deleted != nil:
			return problem(409, "%s is deleted", id)
		case !slices.Contains(as.Work, id):
			as.Work = append(as.Work, id)
		}
	}
	if len(as.Work) > assignmentWorkMax {
		return problem(400, "an assignment is for at most %d plans, tasks, initiatives or assignments", assignmentWorkMax)
	}
	return nil
}

// openInitiative is the initiative that owner, whose session delegates, is or
// belongs to, or "" when it has none or that is closed.
func openInitiative(tx *Tx, owner Item) string {
	id := tx.placed([]Item{owner})[owner.ID].initiative
	if tx.item(id).State != InitiativeOpen {
		return ""
	}
	return id
}

// listAssignments are the rows of what r names, or of the caller's repository,
// from the one after r.After.
func listAssignments(tx *Tx, a Actor, r Request) (Response, error) {
	if r.State != "" && !slices.Contains(assignmentStates, r.State) {
		return Response{}, problem(400, "%q is no state of an assignment", r.State)
	}
	reads, under := reachOf(tx, a), Item{}
	id := r.ID
	if id == "" {
		id = reads.repo
	}
	if id != "" {
		under = tx.subject(id)
		if !reads.item(under) {
			return Response{}, problem(403, "%s is outside this execution's scope", id)
		}
		if under.ID == "" {
			return Response{}, problem(404, "unknown item %s", id)
		}
	}
	out := Response{Assignments: tx.assignmentsUnder(under, r.State, r.After)}
	for i := range out.Assignments {
		as := &out.Assignments[i]
		as.Objective, as.Reason = Summary(as.Objective), Summary(as.Reason)
	}
	return out, nil
}

// asRead refuses a change of as by a caller that did not read it as it is.
func asRead(r Request, as Assignment) error {
	if r.Version != as.Version {
		return problem(409, "version is %d", as.Version)
	}
	return nil
}

// stopAssignment ends as for good, queued or under way: its session loses its
// credential, and what it still sends is refused. A version is checked when r
// gives one. Its children go on.
func (s Service) stopAssignment(tx *Tx, a Actor, r Request, as Assignment) (Response, error) {
	if err := manages(a); err != nil {
		return Response{}, err
	}
	if r.Version != 0 {
		if err := asRead(r, as); err != nil {
			return Response{}, err
		}
	}
	why, err := stopWhy(r)
	switch {
	case err != nil:
		return Response{}, err
	case why == "" && a.Role == "worker":
		return Response{}, problem(400, "say why with --why")
	case as.State != AssignmentQueued && !as.underWay():
		return Response{}, problem(409, "%s is %s already", as.ID, as.State)
	}
	as.Reason = why
	return s.endAssignment(tx, a, r, as, AssignmentStopped), nil
}

// endReasons are why the attempt of an assignment that reached a state ended.
var endReasons = map[string]string{AssignmentCompleted: EndAssignmentDone, AssignmentFailed: EndAssignmentFailed, AssignmentStopped: EndStopped}

// endAssignment records that as came to state, which ends its execution. The
// reply holds that attempt, by which its session's retry of the request is told
// from any other use of the credential (replayedEnd).
func (s Service) endAssignment(tx *Tx, a Actor, r Request, as Assignment, state string) Response {
	out := Response{}
	if at := tx.attempt(as.Attempt); at.ID != "" && at.State != "ended" {
		at.State, at.Ended, at.Reason = "ended", s.now(), endReasons[state]
		tx.PutAttempt(at)
		out.Attempt = &at
	}
	as.State, as.Ended, as.EndedBy = state, s.now(), a.Name
	text := as.Reason
	if state == AssignmentCompleted {
		text = as.Result.Text
	}
	out.Assignment = s.changed(tx, a, r, as, text)
	return out
}

// changed stores as at its next version, with the update that says what r did.
func (s Service) changed(tx *Tx, a Actor, r Request, as Assignment, text string) *Assignment {
	as.Version++
	as.Updated = s.now()
	tx.putAssignment(as)
	tx.AppendUpdate(a, Request{ID: as.ID}, r.Op, text, as.Updated)
	return &as
}

// retryAssignment queues a failed assignment again, from its checkpoint, for a
// new attempt. One that completed or was stopped stays so.
func (s Service) retryAssignment(tx *Tx, a Actor, r Request, as Assignment) (Response, error) {
	if err := cmp.Or(manages(a), asRead(r, as)); err != nil {
		return Response{}, err
	}
	if as.State != AssignmentFailed {
		return Response{}, problem(409, "%s is %s: only a failed assignment is tried again", as.ID, as.State)
	}
	text := "after: " + as.Reason
	as.State, as.Reason, as.Ended, as.EndedBy = AssignmentQueued, "", time.Time{}, ""
	return Response{Assignment: s.changed(tx, a, r, as, text)}, nil
}

// claimAssignment gives a queued assignment a new attempt on the host r's body
// names, with the harness its state names, as the coordinator's claim of a task
// does: its receipt recovers the credential for as long as the attempt lasts.
func (s Service) claimAssignment(tx *Tx, a Actor, r Request, as Assignment) (Response, error) {
	if a.Role != "coordinator" {
		return Response{}, problem(403, "only the coordinator starts an assignment")
	}
	if err := asRead(r, as); err != nil {
		return Response{}, err
	}
	switch {
	case as.State != AssignmentQueued:
		return Response{}, problem(409, "%s is %s, not queued", as.ID, as.State)
	case r.Body == "" || r.State == "":
		return Response{}, problem(400, "a start requires a host and a harness")
	}
	id, secret := tx.NextID("a"), Secret()
	_, name, _ := cutSlug(tx.item(as.Repo).Slug)
	at := Attempt{ID: id, Item: as.ID, Host: r.Body, Harness: r.State, RunID: fmt.Sprintf("%s-%d-%s", name, Number(as.ID), id), State: "dispatching", Started: s.now()}
	tx.PutCredential(digest([]byte(secret)), Actor{Name: id, Role: "worker", Attempt: id})
	tx.PutAttempt(at)
	as.State, as.Attempt = AssignmentRunning, id
	return Response{Assignment: s.changed(tx, a, r, as, dispatchText(at, "")), Attempt: &at, Credential: secret}, nil
}

// reportAssignment is what the current execution of as says of it, or the
// coordinator of one that it saw fail.
func (s Service) reportAssignment(tx *Tx, a Actor, r Request, as Assignment) (Response, error) {
	own := a.Role == "worker" && a.Attempt == as.Attempt
	if !own && (r.Op != OpAssignmentFail || a.Role != "coordinator") {
		return Response{}, problem(403, "only the current execution of %s reports on it", as.ID)
	}
	if err := asRead(r, as); err != nil {
		return Response{}, err
	}
	if !as.underWay() {
		return Response{}, problem(409, "%s is %s", as.ID, as.State)
	}
	switch r.Op {
	case OpAssignmentWait, OpAssignmentFail:
		why, err := stopWhy(r)
		if err != nil {
			return Response{}, err
		}
		if why == "" {
			return Response{}, problem(400, "%s says why", r.Op)
		}
		as.Reason = why
		if r.Op == OpAssignmentFail {
			return s.endAssignment(tx, a, r, as, AssignmentFailed), nil
		}
		as.State = AssignmentWaiting
		return Response{Assignment: s.changed(tx, a, r, as, why)}, nil
	case OpAssignmentResume:
		if as.State != AssignmentWaiting {
			return Response{}, problem(409, "%s does not wait", as.ID)
		}
		was := as.Reason
		as.State, as.Reason = AssignmentRunning, ""
		return Response{Assignment: s.changed(tx, a, r, as, "waited for: "+was)}, nil
	}
	text, err := passage("its text", r.Body, true)
	if err != nil {
		return Response{}, err
	}
	note := &AssignmentNote{Text: text, Attempt: a.Attempt, At: s.now()}
	if r.Op == OpAssignmentFinish {
		as.Result, as.Reason = note, ""
		return s.endAssignment(tx, a, r, as, AssignmentCompleted), nil
	}
	as.Checkpoint = note
	return Response{Assignment: s.changed(tx, a, r, as, text)}, nil
}
