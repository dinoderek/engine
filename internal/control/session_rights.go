package control

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"
)

// SessionStop is an approved plan's stop by its initiative's session, which
// alone lets that session run it again. Any other run or stop ends it. After
// are the plans and tasks the plan then waited on, which it waits on again.
type SessionStop struct {
	Planning   string    `json:"planning,omitempty"`
	Initiative string    `json:"initiative"`
	At         time.Time `json:"at"`
	After      []string  `json:"after,omitempty"`
}

// sessionRights are the operations an initiative's own session may run, each
// with the check of what it may run it on; apply refuses it every other one.
// A read is bounded by what the session may read (readable).
var sessionRights = map[string]func(tx *Tx, own Item, r Request) error{
	OpPlanningOpen: unchecked, OpPlanningClose: unchecked,
	"get": unchecked, "list": unchecked, "updates": unchecked, "plan-view": unchecked, OpInitiative: unchecked, OpBrief: unchecked, OpLoad: unchecked, OpOutcomes: unchecked,
	"attempts": ofWork, "reviews": ofWork, "timeline": ofWork, "timeline-floor": ofWork, "merge-queue": ofWork,
	"say": tells, KindStep: itself, OpFinding: itself, OpFindingClose: itself, "pane-input": inPane,
	OpFilePut: itself, OpFileGet: itself, OpFileList: itself, OpFileRemove: itself,
	OpMeasureAdd: itself, OpMeasureList: itself, OpMeasureTarget: itself,
	OpRoundSaved: itself, OpRoundReady: itself, OpPage: itself, OpPageEdit: itself, OpRules: itself,
	// The operation itself holds a session to its own hold.
	OpHostQuiet: unchecked, OpHostQuietEnd: unchecked, OpHostQuietShow: unchecked,
	"create": createsOwn, "edit": editsOwn, "drop": dropsOwn, "stop": stopsOwn, "run": stopsOwn, "approve": approvesOwn,
	"task-stop": tasksOwn, "task-resume": tasksOwn, "task-move": tasksOwn,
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
// which ownSession let run this very request.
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
		if initiativeRef.MatchString(id) && id != own.ID {
			return problem(403, "%s is outside this execution's scope", id)
		}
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

// createsOwn allows a plan or idea of the initiative, and a card of an open
// plan of its.
func createsOwn(tx *Tx, own Item, r Request) error {
	i := r.Item
	if card := (Item{Kind: i.Kind, Repo: i.Repo, Plan: i.Plan, Word: i.Word, Title: i.Title, Body: i.Body, Depends: i.Depends, Requires: i.Requires,
		Tier: i.Tier, Initiative: i.Initiative}); !reflect.DeepEqual(i, card) {
		return problem(403, "the session of %s sets only what a card says, its place, tier, needs and dependencies", own.ID)
	}
	switch link := r.Item.Initiative; {
	case r.Item.Kind == "plan" && link != nil && link.ID == own.ID && r.Item.Repo == own.Repo:
		return nil
	case r.Item.Kind == "task" && link == nil:
		return addsCard(tx, own, r.Item)
	}
	return problem(403, "the session of %s creates only plans and ideas of %s, and their cards", own.ID, own.ID)
}

// editsOwn allows the initiative's brief, how a plan of its ended, and what an
// open plan or a card of one says, and its place, but neither may leave.
func editsOwn(tx *Tx, own Item, r Request) error {
	if r.ID == own.ID {
		if !slices.Equal(r.Set, []string{"body"}) {
			return problem(403, "the session of %s edits only its brief", own.ID)
		}
		return nil
	}
	if recordsOutcome(r) {
		// link refuses it on a plan that has not ended.
		_, err := planOf(tx, own, r.ID)
		return err
	}
	plan, err := changeable(tx, own, r.ID)
	if err != nil {
		return err
	}
	// An edit that names no fields replaces them all, the key too.
	if old := tx.item(r.ID); slices.Contains(r.Set, "api_key_name") || editedFields(r, old).APIKeyName != old.APIKeyName {
		return problem(403, "only the operator chooses a card's API key")
	}
	link := r.Item.Initiative
	if slices.Contains(r.Set, "plan") || slices.Contains(r.Set, "alone") || (slices.Contains(r.Set, fieldInitiative) || link != nil && link.ID != "") && (link == nil || link.ID != own.ID) {
		return problem(403, "only the operator moves a plan out of %s, or a card to another plan", own.ID)
	}
	if !begun(plan) {
		return nil
	}
	old := tx.item(r.ID)
	body := editedFields(r, old).Body
	if err := keepsOverrides(old, r); err != nil || old.Kind != "task" || body == old.Body {
		return err
	}
	return soleOwner(tx, Item{ID: old.ID, Plan: old.Plan, Body: body})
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

// dropsOwn allows what is not approved yet, and, with a reason, a card of an
// approved plan, but not that plan.
func dropsOwn(tx *Tx, own Item, r Request) error {
	for _, id := range append(slices.Clone(r.IDs), r.ID) {
		if id == "" {
			continue
		}
		plan, err := changeable(tx, own, id)
		switch {
		case err != nil:
			return err
		case !begun(plan):
			continue
		case id == plan.ID || plan.OneShot:
			return problem(403, "%s is %s: only the operator drops an approved plan, and engine plan stop stops it", plan.ID, stands(plan))
		case strings.TrimSpace(r.Body) == "":
			return problem(400, "say why with --why: the operator is told")
		}
	}
	return nil
}

// approvesOwn allows a plan of its that is not approved, whose approval rests
// on the operator's words (approveQuoted).
func approvesOwn(tx *Tx, own Item, r Request) error {
	if tx.item(r.ID).Kind != "plan" || !reflect.DeepEqual(r.Item, Item{Kind: r.Item.Kind}) {
		return problem(403, "the session of %s approves a plan, and nothing else with it", own.ID)
	}
	return unapproved(tx, own, r.ID)
}

func stopsOwn(tx *Tx, own Item, r Request) error {
	plan, err := planOf(tx, own, r.ID)
	if err != nil {
		return err
	}
	if plan.ID != r.ID || !reflect.DeepEqual(r.Item, Item{Kind: r.Item.Kind}) {
		return problem(403, "the session of %s stops a plan, or runs one it stopped, and nothing else with it", own.ID)
	}
	return nil
}

// sessionIntent is the stop of an approved plan by its initiative's session,
// whose reason the operator is told, or its run of a plan that it stopped
// itself, which goes on as it was. It never starts a plan that anyone else
// stopped, or that the operator has not run.
func (s Service) sessionIntent(tx *Tx, a Actor, own Item, plan *Item, r Request) (string, error) {
	at := tx.attempt(a.Attempt)
	if r.Op == "run" {
		stop := plan.SessionStop
		if stop == nil || stop.Initiative != own.ID || stop.Planning != at.Planning {
			return "", problem(403, "%s was not stopped by this session: only the operator runs it", plan.ID)
		}
		return "", s.coordinate(tx, plan, r.Op, stop.After)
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
	stop := &SessionStop{Planning: at.Planning, Initiative: own.ID, At: s.now(), After: plan.After}
	if err := s.coordinate(tx, plan, r.Op, nil); err != nil {
		return "", err
	}
	plan.SessionStop = stop
	tx.AppendMessage(coordinatorActor, Request{ID: plan.ID, Recipient: "operator"}, "say", NoticeOf(NoticeSession,
		fmt.Sprintf("The session of %s stopped plan %s.", sessionName(tx, a), plan.ID),
		Paragraphs("Why: "+strings.TrimSpace(why), stillRunning(tx, plan.ID)), "engine run "+plan.ID), s.now())
	return why, nil
}
