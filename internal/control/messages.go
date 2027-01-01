package control

import (
	"context"
	"fmt"
	"slices"
	"time"
)

func (s Service) messages(tx *Tx, a Actor, r Request) (Response, error) {
	if r.Op == "updates" || r.Op == "inbox" {
		if r.Op == "inbox" && a.Role == "worker" {
			return Response{}, problem(403, "operator inbox requires operator access")
		}
		return messageListing(tx, a, r), nil
	}
	if err := messageTarget(tx, a, r); err != nil {
		return Response{}, err
	}
	if as, ok := asksRequester(tx, a, r); ok {
		return s.askRequester(tx, a, r, as)
	}
	kind, asker := r.Op, ""
	var offers *MergeApproval
	switch r.Op {
	case "resolve", "reply":
		var err error
		r, kind, err = replyCommand(tx, a, r)
		if err != nil {
			return Response{}, err
		}
	case "ask":
		var err error
		if asker, offers, err = s.askCommand(tx, a, &r); err != nil {
			return Response{}, err
		}
	}
	if err := composed(a, &r); err != nil {
		return Response{}, err
	}
	if r.Recipient != "" && r.Recipient != "operator" && r.Recipient != "task" {
		return Response{}, problem(400, "recipient must be operator or task")
	}
	u := tx.AppendUpdate(a, r, kind, r.Body, s.now())
	if r.Host != "" {
		u.Host = r.Host
		tx.PutUpdate(u)
	}
	if kind == "ask" {
		u.Undo, u.Reserved = r.Undo, r.Reserved
		u.Task, u.Offers = asker, offers
		tx.PutUpdate(u)
	}
	if as, ok := tx.Assignment(u.Item); ok && as.over() && tx.update(u.ReplyTo).Kind == KindAssignmentQuestion {
		s.corrected(tx, as, u)
	}
	out := Response{Updates: []Update{u}, Next: askNext(a, u)}
	if kind == "ask" && immediate(tx, questionTarget(u), r) {
		out.Next = ""
		out.Updates = append(out.Updates, s.recommend(tx, u, "")...)
	}
	if kind == "resolved" {
		question, _ := tx.Update(r.ReplyTo)
		out.Updates = append(out.Updates, s.release(tx, a, question)...)
		out.Updates = append(out.Updates, s.answerOffer(tx, a, question, r.Body)...)
	}
	return out, nil
}

// composed gives r the body that its message has, or refuses it.
func composed(a Actor, r *Request) (err error) {
	if r.Op == "say" && r.RequiresReply {
		return problem(400, "use ask for a response requirement")
	}
	if r.Op == "ask" || r.Op == "say" {
		if r.Body, err = messageBody(a, *r); err != nil {
			return err
		}
	}
	if r.Body == "" {
		return problem(400, "message body is required")
	}
	return nil
}

// askCommand addresses r to the operator, holds the asking task, which it
// returns when the question is another item's, and adds the merge approval
// the question offers.
func (s Service) askCommand(tx *Tx, a Actor, r *Request) (string, *MergeApproval, error) {
	r.Recipient, r.RequiresReply = "operator", true
	asker, err := pauseForQuestion(tx, a, *r, s.now())
	if err != nil {
		return "", nil, err
	}
	offers, err := offerMerge(tx, r)
	return asker, offers, err
}

// messageTarget checks the item a message is about and where it may publish.
func messageTarget(tx *Tx, a Actor, r Request) error {
	if r.ID != "" {
		target := tx.subject(r.ID)
		if target.ID == "" {
			return problem(404, "unknown item")
		}
		if a.Role == "worker" && target.Repo != executionOwner(tx, a).Repo {
			return problem(403, "cannot message another repository")
		}
		if a.Role == "worker" && target.Deleted != nil {
			return problem(409, "%s is deleted", target.ID)
		}
		if target.Kind == KindAssignment && !tx.goesOn(target.ID) {
			return problem(409, "%s is %s: no session reads what is written there", target.ID, target.State)
		}
	}
	if r.Item.Plan != "" {
		return problem(400, "a message takes no plan; ask on the plan itself")
	}
	return nil
}

func messageListing(tx *Tx, a Actor, r Request) Response {
	out, reads := Response{}, reachOf(tx, a)
	updates := tx.UpdatesAfter(r.After, r.ID)
	if r.Op == "inbox" {
		updates = tx.OpenQuestions(r.After, r.ID)
	}
	size, paged := 0, assignmentRef.MatchString(r.ID) || r.ID == "" && r.Op == "updates"
	for u := range updates {
		if !reads.update(tx, u) {
			continue
		}
		// An assignment's updates hold whole checkpoints, of which a page of
		// this many would not fit a reply. A page that may hold them says that
		// more follow.
		full := len(out.Updates) == 200
		if size += len(tx.encode(u)); paged && (full || size > maxBody/2 && len(out.Updates) > 0) {
			out.RecordNext = &RecordCursor{Name: r.ID, Sequence: out.Updates[len(out.Updates)-1].ID}
			break
		}
		out.Updates = append(out.Updates, reads.shown(u))
		if !paged && len(out.Updates) == 200 {
			break
		}
	}
	if r.Op == "updates" && r.ID != "" && reads.item(tx.subject(r.ID)) {
		out.Questions = tx.QuestionStatuses(r.ID)
	}
	return out
}

func replyCommand(tx *Tx, a Actor, r Request) (Request, string, error) {
	parent, ok := tx.Update(r.ReplyTo)
	if !ok {
		return r, "", problem(404, "unknown update")
	}
	// A session answers, as itself, what it reads and is not the operator's to answer.
	if !reachOf(tx, a).update(tx, parent) {
		return r, "", problem(403, "cannot reply for another execution")
	}
	if parent.Recipient == "operator" {
		if err := operator(a); err != nil {
			return r, "", err
		}
	}
	if parent.Kind == KindAssignmentQuestion {
		if a.Role == "worker" && executionOwner(tx, a).ID == parent.Item {
			return r, "", problem(403, "%s asked this itself: ask what else it needs as another question", parent.Item)
		}
		if err := alreadyResolved(tx, parent.ID); err != nil {
			return r, "", err
		}
	}
	if on := tx.subject(parent.Item); a.Role == "worker" {
		switch {
		case on.ID == "" || on.Kind == "repo":
			return r, "", problem(403, "a session writes on an initiative, a plan, a task or an assignment")
		case on.Deleted != nil:
			return r, "", problem(409, "%s is deleted", on.ID)
		case on.Kind == KindAssignment && !tx.goesOn(on.ID):
			return r, "", problem(409, "%s is %s: no session reads what is written there", on.ID, on.State)
		}
	}
	r.ID = parent.Item
	kind := r.Op
	if r.Op == "resolve" {
		if err := operator(a); err != nil {
			return r, "", err
		}
		if r.Body == "" {
			return r, "", problem(400, "resolution must record the decision")
		}
		if err := alreadyResolved(tx, r.ReplyTo); err != nil {
			return r, "", err
		}
		kind = "resolved"
	}
	return r, kind, nil
}

// pauseForQuestion holds the task a question stops in needs-human: the task
// asked on, or the asking task when a task's session asks on its own plan.
// It returns that asking task, which the plan question records.
func pauseForQuestion(tx *Tx, a Actor, r Request, now time.Time) (string, error) {
	id := r.ID
	if id == "" {
		return "", nil
	}
	held, asker := id, ""
	owner := executionOwner(tx, a)
	if a.Role == "worker" && owner.Kind == "task" && owner.Plan == id {
		held, asker = owner.ID, owner.ID
	} else if !workerItem(tx, a, id) {
		return "", problem(403, "a question holds the work it is asked on, so a session asks on its own: engine tell %s reaches another's", id)
	}
	item, _ := tx.Item(held)
	if item.Kind != "task" {
		return "", nil
	}
	if item.State != "running" && item.State != "in-review" && item.State != "needs-human" {
		return "", problem(409, "task is not active")
	}
	if immediate(tx, held, r) {
		return asker, nil
	}
	item.State = "needs-human"
	item.Version++
	tx.PutItem(item)
	leaveFinal(tx, a, item, "its task hit a hard stop", now)
	return asker, nil
}

// release restores each task a resolved question held to the state it had
// before needs-human, in the resolution's transaction: the question's task
// or asker, and, for a plan question, every task in the plan. It leaves a
// task alone while another question holds it, once its state changed
// meanwhile, when its execution ended (the coordinator then resumes it), or
// when no question held it.
func (s Service) release(tx *Tx, a Actor, question Update) []Update {
	ids := []string{question.Task, question.Item}
	if qi, _ := tx.Item(question.Item); qi.Kind == "plan" {
		for _, t := range tx.ItemsOfPlan(question.Item) {
			ids = append(ids, t.ID)
		}
	}
	slices.SortFunc(ids, func(x, y string) int { return Number(x) - Number(y) })
	var out []Update
	for _, id := range slices.Compact(ids) {
		item, ok := tx.Item(id)
		if !ok || item.Kind != "task" || item.State != "needs-human" || !active(tx, item) || OwnQuestion(tx, id) > 0 {
			continue
		}
		prior := heldFrom(tx, id)
		if prior == "" {
			continue
		}
		item.State = prior
		item.Version++
		tx.PutItem(item)
		out = append(out, tx.AppendUpdate(a, Request{ID: id}, "state", fmt.Sprintf("%s (version %d)", item.State, item.Version), s.now()))
	}
	return out
}

// heldFrom is the state a task held by a question had before needs-human:
// the state in its newest update snapshot that is not needs-human, provided
// a question on it, or one it asked, came after that snapshot.
func heldFrom(tx *Tx, id string) string {
	asked := false
	for u := range tx.UpdatesAboutNewestFirst(id) {
		if u.RequiresReply {
			asked = true
		}
		if u.Item != id || u.Snapshot == nil || u.Snapshot.State == "needs-human" {
			continue
		}
		if asked && (u.Snapshot.State == "running" || u.Snapshot.State == "in-review") {
			return u.Snapshot.State
		}
		return ""
	}
	return ""
}

// Actor is derived from a credential, never from a request's author field.
type Actor struct {
	Name    string `json:"name"`
	Role    string `json:"role"`
	Attempt string `json:"attempt,omitempty"`
}

// Authenticate checks a configured operator credential or an active execution credential.
func (s Service) Authenticate(token, operatorToken string) (Actor, error) {
	if token == "" {
		return Actor{}, problem(401, "credential required")
	}
	if sameSecret(token, operatorToken) && operatorToken != "" {
		return Actor{Name: "operator", Role: "operator"}, nil
	}
	var actor Actor
	err := s.Store.Read(context.Background(), func(tx *Tx) error {
		a, ok := tx.Credential(digest([]byte(token)))
		if !ok {
			return problem(401, "invalid credential")
		}
		at, _ := tx.Attempt(a.Attempt)
		// The retry of a session's own end, such as a wait, stop or move, must reach its receipt:
		// Execute refuses that ended execution everything else
		// (authorizeExecution).
		if item, _ := tx.Item(at.Item); !slices.Contains(ownEnds, at.Reason) && at.OwnMove.IsZero() && (at.State == "ended" || !tx.currentAttempt(item, at)) {
			return problem(403, "execution credential has ended")
		}
		actor = a
		return nil
	})
	return actor, err
}

// DispatchAt binds the reservation to the plan read for placement. A stop,
// conversion and restart can change the launch instructions without editing
// the task. A successful reservation itself prevents conversion.
func (s Service) DispatchAt(tx *Tx, item Item, slot LaunchSlot) (Response, error) {
	plan := Root(tx, item)
	if err := tx.Err(); err != nil {
		return Response{}, err
	}
	if plan.Version == 0 {
		return Response{}, problem(409, "missing plan at placement")
	}
	key := fmt.Sprintf("dispatch/%s/%d/%d", item.ID, item.Version, plan.Version)
	return s.Execute(Actor{Name: "coordinator", Role: "coordinator"}, Request{Op: "claim", ID: item.ID, Version: item.Version, PlanVersion: plan.Version, Body: slot.Host, State: slot.Harness, Rule: slot.Rule, Lender: slot.Lender, Seen: slot.Seen, Key: key})
}

// Dispatch reserves an attempt of item on host with harness, which
// placement rule picked (DispatchRules), and recovers the same attempt and
// credential for a retried dispatch request.
func (s Service) Dispatch(item Item, host, harness, rule, key string) (Response, error) {
	return s.Execute(Actor{Name: "coordinator", Role: "coordinator"}, Request{Op: "claim", ID: item.ID, Version: item.Version, Body: host, State: harness, Rule: rule, Key: key})
}

// OwnQuestion is the first open question that holds item id: one asked on
// it, or asked by its session on its plan. It is 0 when none is open. A
// plan's question holds the task that asked it, not the plan's other tasks.
func OwnQuestion(tx *Tx, id string) int {
	for u := range tx.QuestionsAbout(id) {
		if tx.Resolution(u.ID) == 0 {
			return u.ID
		}
	}
	return 0
}

// PlanQuestion is an open question on the plan of task id, or 0. It blocks
// only the first dispatch of a task in that plan.
func PlanQuestion(tx *Tx, id string) int {
	item, _ := tx.Item(id)
	if item.Plan == "" {
		return 0
	}
	return OwnQuestion(tx, item.Plan)
}

// Recovery marks an execution ended only after the caller has checked its host.
func (s Service) Recovery(id, evidence string) error {
	if evidence == "" {
		return fmt.Errorf("reconciliation evidence is required")
	}
	return s.SetAttempt(id, "ended", "")
}
