package control

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
)

// KindAssignmentNotice is the kind of the update that points whoever asked for
// an assignment to its end or to its question (Update.About). It wakes no one
// by itself.
const KindAssignmentNotice = "assignment-notice"

// AssignmentNotice is a pointer to an assignment's end, whose result it does not
// quote, or to a question it asked, whose start it does. An end's is out of date
// once the assignment is past Version, as that of a failure is after a retry. A
// question's is so once the question has its answer, and never by Version: its
// asker goes on, and waits, with the question open.
type AssignmentNotice struct {
	Assignment string `json:"assignment"`
	// Version and State are the assignment's when this was said.
	Version int    `json:"version"`
	State   string `json:"state"`
	// Question is the update that asks, and Correction the one by which the
	// operator changed an answer after the end; both are 0 for the end.
	Question   int `json:"question,omitempty"`
	Correction int `json:"correction,omitempty"`
	// To is who it is for, without an attempt, as a later one is the same. Its
	// kind tells a plan's planning conversation from its planner.
	To Requester `json:"to"`
}

// showCommand reads the assignment id, as a message says it.
func showCommand(id string) string { return "engine session show " + id }

// present reports whether who can still take what it asked for: its work or its
// own assignment goes on, a failed one too as it can be retried, the operator keeps its conversation open, or, for a
// planner, its plan can have one: none starts once the plan has its tasks.
func (t *Tx) present(who Requester) bool {
	switch who.Kind {
	case "planning", KindInitiative:
		k, ok := t.KeptSession(who.ID)
		return ok && k.Open && k.valid(t, t.item(k.Initiative))
	case "planner":
		plan := t.item(who.ID)
		at := t.attempt(plan.Attempt)
		return t.goesOn(who.ID) && (plan.State != "planned" || at.ID != "" && at.State != "ended")
	}
	return t.goesOn(who.ID)
}

// goesOn reports whether id, an item or an assignment, is there and not over. A
// failed one can be tried again.
func (t *Tx) goesOn(id string) bool {
	if as, ok := t.Assignment(id); ok {
		return !as.over()
	}
	item := t.item(id)
	return item.ID != "" && item.Deleted == nil && Root(t, item).Deleted == nil && !Closed(item.State) && item.State != InitiativeClosed
}

// returnTo says that as ended: a pointer on the thread of whoever asked for it,
// and, for what the operator asked for themselves or through a session, a
// message to them. Without a requester the pointer stays with the work and the
// initiative that as was for, as far as they go on, and is to no one: the
// result itself is always on as.
func (s Service) returnTo(tx *Tx, a Actor, as Assignment) {
	if (as.Requester.Kind == operatorActor.Role || as.Asked != nil) && a.Role != operatorActor.Role {
		next := showCommand(as.ID)
		if as.State == AssignmentFailed {
			next = fmt.Sprintf("engine session retry %s --version %d", as.ID, as.Version)
		}
		detail := as.Reason
		if as.Result != nil {
			detail = as.Result.Text
		}
		tx.AppendMessage(coordinatorActor, Request{ID: as.ID, Recipient: "operator"}, "say",
			NoticeOf(NoticeGeneric, fmt.Sprintf("%s, which you asked for, is %s.", as.ID, as.State), Paragraphs(Summary(as.Objective), Summary(detail)), next), s.now())
	}
	s.pointBack(tx, as, 0, tx.isRequester(a, as), fmt.Sprintf("%s is %s: %s", as.ID, as.State, Summary(as.Objective)))
}

// corrected says to whoever asked for as, which has ended, that the operator
// changed an answer or a decision it rested on, in the update u.
func (s Service) corrected(tx *Tx, as Assignment, u Update) {
	s.pointBack(tx, as, u.ID, false, fmt.Sprintf("The operator corrected an answer or a decision on %s, which is %s: %s", as.ID, as.State, Summary(u.Body)))
}

// pointBack puts a pointer that says text on the thread of whoever asked for
// as, or of the work it was for. known says that they know of it.
func (s Service) pointBack(tx *Tx, as Assignment, correction int, known bool, text string) {
	notice := AssignmentNotice{Assignment: as.ID, Version: as.Version, State: as.State, Correction: correction, To: as.Requester}
	on := []string{as.Requester.ID}
	if !tx.present(as.Requester) {
		on, known = append(append(on, as.Work...), as.Initiative), true
		on = slices.DeleteFunc(on, func(id string) bool { return !tx.goesOn(id) })
	}
	slices.Sort(on)
	for _, id := range slices.Compact(on) {
		s.point(tx, notice, Update{Item: id, Told: known, Body: text + "\n\nRead it with " + showCommand(as.ID)})
	}
}

// point puts notice on the thread of as.Item, with its body, and as told when
// who it is for has no need to be woken for it. It is the coordinator's: whoever
// ended the assignment wrote nothing on that thread.
func (s Service) point(tx *Tx, notice AssignmentNotice, as Update) {
	if as.Item == "" {
		return // the operator's own, who got a message
	}
	notice.To.Attempt = ""
	u := tx.AppendUpdate(coordinatorActor, Request{ID: as.Item}, KindAssignmentNotice, as.Body, s.now())
	u.About, u.Told = &notice, as.Told
	tx.PutUpdate(u)
}

// isRequester reports whether a is the session that asked for as, in whichever
// attempt.
func (t *Tx) isRequester(a Actor, as Assignment) bool {
	if a.Role != "worker" {
		return false
	}
	by := requesterOf(t, a)
	return by.Kind == as.Requester.Kind && by.ID == as.Requester.ID
}

// askedFor is where the operator asked the session a, in the words of quote, for
// what it now delegates: in a verified message typed in its conversation, or one
// they wrote on its thread, in an earlier attempt too. A planning conversation's
// thread is its plan's, as its initiative's is the main session's. No quote is no
// such claim.
func askedFor(tx *Tx, a Actor, quote string) (*HumanRequest, error) {
	quote = strings.TrimSpace(quote)
	if quote == "" {
		return nil, nil
	}
	if a.Role != "worker" {
		return nil, problem(400, "a quote is for a session that passes on the operator's request")
	}
	at := tx.attempt(a.Attempt)
	thread := cmp.Or(at.Planning, at.Item)
	for _, id := range slices.Compact([]string{at.Item, thread}) {
		for u := range tx.UpdatesAboutNewestFirst(id) {
			typed := u.Kind == KindPaneMessage && u.Pane != nil && u.Pane.Vouched && !isHarnessCommand(u.Body) && tx.attempt(u.Author).sessionKey() == at.sessionKey()
			wrote := id == thread && u.Author == operatorActor.Name && (u.Kind == "say" || u.Kind == "reply") && u.Recipient != "operator"
			if (typed || wrote) && hasQuote(u.Body, quote) {
				return &HumanRequest{Update: u.ID, Attempt: a.Attempt}, nil
			}
		}
	}
	return nil, &Problem{Status: 409, Reason: ReasonNoQuote, Message: "no message of the operator to this session holds that quote: give their own words, from one message, or leave the quote out"}
}
