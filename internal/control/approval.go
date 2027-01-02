package control

import (
	"fmt"
	"reflect"
	"strings"
	"time"
)

const (
	// approvalsShown is how long a summary shows an approval in a session,
	// and approvalsMax how many it shows.
	approvalsShown = 7 * 24 * time.Hour
	approvalsMax   = 10
	// planLeft is what a plan that is not approved keeps of a card that moved
	// to another, or of its own move between initiatives by a session.
	planLeft = "card-left"
)

// unchanging are the kinds of updates that change nothing of what a plan or a
// card says, so that the operator's words from before one still approve the
// plan as it is. Every other kind counts as a change, one this list does not
// know too. A plan's place in its initiative, and a priority the operator
// gave, are not what it says.
const unchanging = "'say','ask','reply','resolved','decision','overturned','unattended','initiative','priority','" +
	KindStep + "','" + KindPaneAnswer + "','" + KindPaneMessage + "','" + KindPaneRefused + "','" + KindAssignmentNotice + "'"

// approvalSchema indexes the approvals, which a summary reads newest first.
const approvalSchema = "CREATE INDEX IF NOT EXISTS updates_approvals ON updates(id) WHERE kind='approve';\n"

// SessionApproval is a plan's approval by a work session on
// the operator's words, for them to check.
type SessionApproval struct {
	PaneQuote
	Update     int       `json:"update"`
	Plan       string    `json:"plan"`
	Name       string    `json:"name,omitempty"`
	Title      string    `json:"title,omitempty"`
	Initiative string    `json:"initiative"`
	Source     string    `json:"source,omitempty"` // task, dispatched plan or assignment, instead of an initiative
	At         time.Time `json:"at"`
	// Shown is the quote with an ellipsis where the message goes on.
	Shown string `json:"shown"`
}

// planChanged is the last update that changed what plan or a card of it says:
// a card that was dropped, deleted or moved away counts too, and so does a
// priority that a session gave.
func (t *Tx) planChanged(plan string) Update {
	u, _ := fetch[Update](t, "SELECT data FROM updates WHERE item IN (SELECT id FROM items WHERE id=?1 OR plan=?1) AND (kind NOT IN ("+unchanging+") OR kind='priority' AND author<>?2) ORDER BY id DESC LIMIT 1", plan, operatorActor.Name)
	return u
}

// quotedPlan restricts a session to approval alone, on a live draft.
func quotedPlan(plan Item, r Request) error {
	if plan.Kind != "plan" || !reflect.DeepEqual(r.Item, Item{Kind: r.Item.Kind}) {
		return problem(403, "a session approves a plan, and nothing else with it")
	}
	if plan.State != "prepare" || plan.ApprovedVersion != 0 || plan.Dropped != nil || plan.Deleted != nil {
		return problem(403, "%s is %s: only a plan not approved yet takes this", plan.ID, stands(plan))
	}
	return nil
}

// approveQuoted approves plan and starts it on the operator's words in r.Quote.
// They must be in a verified message typed in this session after the plan and its
// cards last changed, and after the conversation began: one that was cleared
// since took what the words were about with it. A quote never approves a merge.
func (s Service) approveQuoted(tx *Tx, a Actor, own, plan Item, r Request) (Response, error) {
	quote := strings.TrimSpace(r.Quote)
	if quote == "" {
		return Response{}, problem(403, "only the operator approves %s: ask them here, then give their own words with --quote", plan.ID)
	}
	changed, since := tx.planChanged(plan.ID), fmt.Sprintf("%s or a card of it last changed", plan.ID)
	if k, _ := tx.KeptSession(tx.attempt(a.Attempt).sessionKey()); own.Kind == KindInitiative && k.Cleared > changed.ID {
		changed, since = tx.update(k.Cleared), "this conversation began"
	}
	message, unsure := approving(tx, a, own, changed, quote)
	if message.ID == 0 {
		return Response{}, &Problem{Status: 409, Reason: ReasonNoQuote, Message: fmt.Sprintf(
			"no verified message typed in this session after %s, at %s, holds that quote. Show the operator the plan as it is now and ask whether to start it, "+
				"then quote their answer word for word, from one message. One typed in the last minute may still be on its way: try again shortly%s", since, changed.At.Format(time.RFC3339), unsure)}
	}
	markApproved(&plan)
	if err := s.coordinate(tx, &plan, "run", nil); err != nil {
		return Response{}, err
	}
	plan.Version++
	tx.PutItem(plan)
	u := tx.AppendUpdate(operatorActor, Request{ID: plan.ID}, "approve", fmt.Sprintf(
		"approved (version %d) and started by the session of %s\n\nThe operator's words, in its pane message %d: “%s”", plan.Version, own.ID, message.ID, cutEnds(message.Body, quote)), s.now())
	u.Quote = &PaneQuote{Text: quote, Message: message.ID, Attempt: a.Attempt}
	tx.PutUpdate(u)
	return Response{Item: &plan, Updates: []Update{u}}, nil
}

// approving is the first message typed in the session of own after changed
// that holds quote, or none. Both clocks must say after: the server recorded
// it later, and the host's clock, when it was entered, reads later too, with
// nothing allowed for a clock that runs behind. One whose time proves nothing
// is passed over, and unsure says why.
func approving(tx *Tx, a Actor, own Item, changed Update, quote string) (message Update, unsure string) {
	for u := range tx.UpdatesAfter(changed.ID, own.ID) {
		if u.Kind != KindPaneMessage || u.Author != a.Name || u.Pane == nil || !u.Pane.Vouched || !u.At.After(changed.At) ||
			isHarnessCommand(u.Body) || !hasQuote(u.Body, quote) {
			continue
		}
		switch {
		case u.Pane.Entered.IsZero() || u.Pane.At.IsZero() || u.Pane.Entered.After(u.Pane.At):
			unsure = fmt.Sprintf(". Message %d has the words, but its host could not tell when they were typed. The operator can approve directly with engine plan approve in their own terminal", u.ID)
		case u.Pane.At.After(u.At):
			unsure = fmt.Sprintf(". Message %d has the words, but the clock of its host runs ahead of the server's, so it does not tell when they were typed: "+
				"the operator can set the clock right, or approve the plan with engine plan approve in their own terminal", u.ID)
		case u.Pane.Entered.After(changed.At):
			return u, ""
		default:
			unsure = fmt.Sprintf(". Message %d has the words, but its host has them typed at %s, before that change. "+
				"If they came after it, ask the operator to type them once more", u.ID, u.Pane.Entered.Format(time.RFC3339))
		}
	}
	return Update{}, unsure
}

// sessionApprovals are the approvals in a session of late, newest first.
func (t *Tx) sessionApprovals(now time.Time) []SessionApproval {
	var out []SessionApproval
	for _, u := range fetchAll[Update](t, "SELECT data FROM updates WHERE kind='approve' AND json_extract(data,'$.quote') IS NOT NULL AND "+liveUpdate+" ORDER BY id DESC LIMIT ?", approvalsMax) {
		if now.Sub(u.At) > approvalsShown {
			break
		}
		out = append(out, t.approvalIn(u, t.item(u.Item)))
	}
	return out
}

// approvalIn is u, the approval of plan in a session, as a report shows it.
func (t *Tx) approvalIn(u Update, plan Item) SessionApproval {
	owner := t.attempt(u.Quote.Attempt).Item
	var initiative, source string
	if initiativeRef.MatchString(owner) {
		initiative = owner
	} else {
		source = owner
	}
	return SessionApproval{PaneQuote: *u.Quote, Update: u.ID, Plan: plan.ID, Name: WorkName(t.item(plan.Repo), plan), Title: Summary(plan.Title),
		Initiative: initiative, Source: source, At: u.At, Shown: cutEnds(t.update(u.Quote.Message).Body, u.Quote.Text)}
}

// sessionApproval is the approval plan stands on, nil unless a session
// gave it on the operator's words.
func (t *Tx) sessionApproval(plan Item) *SessionApproval {
	if plan.ApprovedVersion == 0 {
		return nil
	}
	u, ok := t.LatestUpdate(plan.ID, "approve")
	if !ok || u.Quote == nil {
		return nil
	}
	out := t.approvalIn(u, plan)
	return &out
}
