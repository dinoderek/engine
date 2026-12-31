package control

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"
)

// SessionStop is an approved plan's stop, or its drop, by a session on its own
// judgement, after which any session may run it again. The operator's run,
// stop or drop ends it. After and SessionAfter are the plan's from before,
// which it waits on again.
type SessionStop struct {
	By           string    `json:"by,omitempty"`
	At           time.Time `json:"at"`
	After        []string  `json:"after,omitempty"`
	SessionAfter []string  `json:"session_after,omitempty"`
	// Asked is set when the operator had just spoken to the session: only
	// they, or that session, run the plan again.
	Asked bool `json:"asked,omitempty"`
}

// sessionRights are the operations an initiative's own session may run besides
// what every session has (accessRead, sharedWork), each with the check of what it
// may run it on; apply refuses it every other one.
var sessionRights = map[string]func(tx *Tx, own Item, r Request) error{
	OpPlanningOpen: unchecked, OpPlanningClose: unchecked,
	"say": tells, "reply": unchecked, KindStep: itself, "pane-input": inPane, OpRoundSaved: itself, OpRoundReady: itself,
	// The operation itself holds a session to its own hold.
	OpHostQuiet: unchecked, OpHostQuietEnd: unchecked, OpHostQuietShow: unchecked,
	"approve": approvesOwn,
}

// initiativeSession is the initiative whose own session a is, or no item.
func initiativeSession(tx *Tx, a Actor) Item {
	if a.Role != "worker" {
		return Item{}
	}
	if owner := executionOwner(tx, a); owner.Kind == KindInitiative {
		return owner
	}
	return Item{}
}

// directs refuses anyone but the operator and the session of an initiative,
// which ownSession let run this very request: a host's hold and a planning
// conversation are theirs alone.
func directs(tx *Tx, a Actor) error {
	if initiativeSession(tx, a).ID != "" {
		return nil
	}
	return operator(a)
}

// ownSession refuses the session of the initiative own everything but its
// rights, before the operation runs.
func ownSession(tx *Tx, a Actor, own Item, r Request) error {
	if (r.Op == OpRoundSaved || r.Op == OpRoundReady) && tx.attempt(a.Attempt).Planning != "" {
		return problem(403, "only the main session prepares rounds")
	}
	check := sessionRights[r.Op]
	if check == nil {
		return problem(403, "the session of an initiative cannot %s", r.Op)
	}
	for _, id := range namedItems(tx, a, r) {
		if initiativeRef.MatchString(id) && id != own.ID && r.Op != "say" { // tells
			return problem(403, "%s is outside this execution's scope", id)
		}
	}
	if r.Op == "reply" {
		r.ReplyTo = 0 // the update it answers is checked as it is read
	}
	if r.Op != "say" && (r.Recipient != "" || r.ReplyTo != 0 || r.RequiresReply || r.Parts != (Parts{})) {
		return problem(403, "the session of an initiative writes to no one with %s: only say takes a recipient", r.Op)
	}
	return check(tx, own, r)
}

func unchecked(*Tx, Item, Request) error { return nil }

func itself(_ *Tx, own Item, r Request) error {
	if r.ID != own.ID {
		return problem(403, "the session of %s does this on %s only", own.ID, own.ID)
	}
	return nil
}

func inPane(tx *Tx, own Item, r Request) error {
	if r.ID == "" {
		return nil
	}
	return itself(tx, own, r)
}

// planOf is the plan of id, a plan or one of its tasks, when it belongs to
// the initiative own and is not deleted.
func planOf(tx *Tx, own Item, id string) (Item, error) {
	item, _ := tx.Item(id)
	plan := Root(tx, item)
	link := linkOf(tx, plan)
	if link == nil || link.ID != own.ID || plan.Deleted != nil || item.Deleted != nil {
		return Item{}, problem(403, "%s is no plan or card of %s", id, own.ID)
	}
	return plan, nil
}

// unapproved refuses id unless it is an idea, a plan not yet approved or a
// card of one, of the initiative own.
func unapproved(tx *Tx, own Item, id string) error {
	plan, err := planOf(tx, own, id)
	if err != nil {
		return err
	}
	if plan.State != "prepare" || plan.ApprovedVersion != 0 || plan.Dropped != nil {
		return problem(403, "%s is %s: only a plan not approved yet takes this", plan.ID, stands(plan))
	}
	return nil
}

// recordsOutcome reports whether edit r sets a plan's result, its lesson or both, and
// carries nothing else.
func recordsOutcome(r Request) bool {
	if len(r.Set) == 0 || r.Item.Initiative == nil || r.PinReason != "" {
		return false
	}
	link := *r.Item.Initiative
	link.Result, link.Lesson = "", ""
	return link == (InitiativeLink{}) && reflect.DeepEqual(r.Item, Item{Kind: r.Item.Kind, Initiative: r.Item.Initiative}) &&
		!slices.ContainsFunc(r.Set, func(f string) bool { return f != fieldResult && f != fieldLesson })
}

// approvesOwn allows a plan of its that is not approved, whose approval rests
// on the operator's words (approveQuoted).
func approvesOwn(tx *Tx, own Item, r Request) error {
	if tx.item(r.ID).Kind != "plan" || !reflect.DeepEqual(r.Item, Item{Kind: r.Item.Kind}) {
		return problem(403, "the session of %s approves a plan, and nothing else with it", own.ID)
	}
	return unapproved(tx, own, r.ID)
}

// sessionIntent is a session's stop of an approved plan, whose reason the
// operator is told, or its run of one. Neither ends or starts an execution of
// the session's own.
func (s Service) sessionIntent(tx *Tx, a Actor, plan *Item, r Request) (string, error) {
	if r.Op == "run" {
		return "", s.sessionRuns(tx, a, plan, r.Item.After)
	}
	why, err := stopWhy(r)
	if err != nil {
		return "", err
	}
	if why == "" {
		return "", problem(400, "say why with --why: the operator is told")
	}
	if !plan.Coordinating && len(plan.After) == 0 {
		return "", problem(409, "%s is not running", plan.ID)
	}
	stop := s.stoppedBy(a, *plan)
	stop.Asked = s.asked(tx, a)
	if err := s.coordinate(tx, plan, r.Op, r.Item.After); err != nil {
		return "", err
	}
	plan.SessionStop = stop
	tx.AppendMessage(coordinatorActor, Request{ID: plan.ID, Recipient: "operator"}, "say", NoticeOf(NoticeSession,
		fmt.Sprintf("The session of %s stopped plan %s.", sessionName(tx, a), plan.ID),
		Paragraphs("Why: "+strings.TrimSpace(why), stillRunning(tx, plan.ID)), "engine run "+plan.ID), s.now())
	return why, nil
}

// stoppedBy is the record of plan's stop by the session a, as plan is before.
func (s Service) stoppedBy(a Actor, plan Item) *SessionStop {
	return &SessionStop{By: a.Name, At: s.now(), After: plan.After, SessionAfter: plan.SessionAfter}
}

// sessionRuns runs an approved plan for a session, unless the operator stopped
// it (startable). One that a session stopped goes on as it was. With after, or
// while the plan waits, what the operator has it wait on stays.
func (s Service) sessionRuns(tx *Tx, a Actor, plan *Item, after []string) error {
	stopped, was := plan.SessionStop != nil, plan.Coordinating
	all, theirs := waitsOf(*plan)
	if len(after) == 0 && stopped && len(plan.After) == 0 {
		after = all
	}
	if err := startable(tx, a, *plan, after); err != nil {
		return err
	}
	if err := s.coordinate(tx, plan, "run", after); err != nil {
		return err
	}
	plan.SessionAfter = without(plan.After, theirs)
	if stopped || was {
		return nil
	}
	did := Parts{Lead: "ran " + plan.ID, Next: "engine plan stop " + plan.ID}
	if len(plan.After) > 0 {
		did.Detail = "It starts once these are done: " + strings.Join(plan.After, ", ") + "."
	}
	s.tellDirected(tx, a, *plan, did)
	return nil
}
