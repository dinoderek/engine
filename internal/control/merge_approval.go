package control

import (
	"cmp"
	"fmt"
	"strings"
	"time"
)

// ChoiceMergeHead is the choice the server adds to a question asked with a
// merge head. Picking it is the operator's approval, so no asker may word a
// choice of its own that way.
const ChoiceMergeHead = "Merge tested head"

// ApprovalLasts is how long an approval stands.
const ApprovalLasts = 24 * time.Hour

const (
	// KindMergeApproved records the operator's approval of one PR at one
	// head to merge while behind its base.
	KindMergeApproved = "merge-approved"
	// KindPaneRefused tells a session that text typed in its pane did not
	// answer a question that offers an approval.
	KindPaneRefused = "pane-refused"
)

// MergeApproval is the PR and head an approval covers, and the question it
// answered, if any. Its update says who approved it, when and why.
type MergeApproval struct {
	PR       string `json:"pr"`
	Head     string `json:"head"`
	Question int    `json:"question,omitempty"`
}

// MergedBehind is how a PR merged while its head was behind its base: the
// base commit the host judged, how many commits the head lacked of it, and
// the approval update or rule version that allowed it. Parent is the merge commit's first
// parent, empty when GitHub could not show it: another commit than Base
// means the base moved between the check and the merge.
type MergedBehind struct {
	Head     string `json:"head"`
	Base     string `json:"base,omitempty"`
	Commits  int    `json:"commits,omitempty"`
	Parent   string `json:"parent,omitempty"`
	Approval int    `json:"approval,omitempty"`
	Rule     int    `json:"rule,omitempty"`
}

// mergeHeadField refuses a merge head on any operation but the two that
// take one, and a choice worded as the server's own.
func mergeHeadField(r Request) error {
	if r.MergeHead != "" && r.Op != "ask" && r.Op != "merge-approve" {
		return problem(400, "only ask and merge-approve take a merge head")
	}
	for i, c := range r.Choices {
		if strings.EqualFold(strings.Join(strings.Fields(c), " "), ChoiceMergeHead) {
			return problem(400, "choice %d is the server's: ask with --merge-head <sha> to offer %q", i, ChoiceMergeHead)
		}
	}
	return nil
}

// approvable refuses an approval of head the merge queue would never use.
func approvable(tx *Tx, item Item, head string) error {
	e, queued := tx.QueueEntry(item.ID)
	switch {
	case item.Kind != "task":
		return problem(400, "only a task's PR can be approved to merge while behind")
	case !headRe.MatchString(head):
		return problem(400, "the merge head must be the full 40-character commit that was reviewed and gated")
	case !approvalState(item.State):
		return problem(409, "%s is %s: only a task under way can have its merge approved", item.ID, item.State)
	case !completionPR(item.PR, tx.item(item.Repo).Slug):
		return problem(409, "%s has no PR of its repository; record it with the in-review state first", item.ID)
	case queued && e.Head != head:
		return problem(409, "the merge queue holds %s at %s, not %s", item.ID, e.Head, head)
	}
	if plan := Root(tx, item); EffectiveDelivery(plan) == DeliveryPlan {
		return planApprovable(tx, item, plan, head)
	}
	return nil
}

// approvalState reports whether an approval can stand on a task in state.
func approvalState(state string) bool {
	return state == "running" || state == "in-review" || state == "needs-human"
}

// offerMerge makes r, an ask with a merge head, offer the approval: the
// server words the choice, last so that the asker's indexes stand, and the
// line naming the PR and head, in the lead, which every surface shows whole.
func offerMerge(tx *Tx, r *Request) (*MergeApproval, error) {
	if r.MergeHead == "" {
		return nil, nil
	}
	item := tx.item(r.ID)
	if err := approvable(tx, item, r.MergeHead); err != nil {
		return nil, err
	}
	if tx.item(item.Repo).BehindMode == relaxed {
		return nil, problem(409, "%s is relaxed, where a tested head is never offered: request the merge, and the queue makes it or says what a refresh must test", item.Repo)
	}
	if strings.TrimSpace(r.Lead) == "" {
		return nil, problem(400, "a question that offers a merge needs a lead")
	}
	r.Choices = append(append([]string{}, r.Choices...), ChoiceMergeHead)
	r.Lead = strings.TrimSpace(r.Lead) + "\n\n" + fmt.Sprintf(
		"“%s” approves merging %s at %s even while it is behind its base. Every other check still applies.", ChoiceMergeHead, item.PR, r.MergeHead)
	return &MergeApproval{PR: item.PR, Head: r.MergeHead}, nil
}

// approveMerge is the operator's merge-approve. An open question offering
// the same approval is answered with it, or it would keep holding the merge.
func (s Service) approveMerge(tx *Tx, a Actor, r Request) (Response, error) {
	if err := operator(a); err != nil {
		return Response{}, err
	}
	item, ok := tx.Item(r.ID)
	if !ok {
		return Response{}, problem(404, "unknown item %s", r.ID)
	}
	why := strings.TrimSpace(r.Body)
	if why == "" {
		return Response{}, problem(400, "say why the merge is approved with --body")
	}
	if err := approvable(tx, item, r.MergeHead); err != nil {
		return Response{}, err
	}
	approval, out := MergeApproval{PR: item.PR, Head: r.MergeHead}, Response{}
	for q := range tx.QuestionsAbout(item.ID) {
		if q.Offers == nil || q.Offers.PR != approval.PR || q.Offers.Head != approval.Head || tx.Resolution(q.ID) > 0 {
			continue
		}
		approval.Question = q.ID
		out.Updates = append(out.Updates, tx.AppendUpdate(a, Request{ID: q.Item, ReplyTo: q.ID}, "resolved", ChoiceMergeHead+"\n"+why, s.now()))
		out.Updates = append(out.Updates, s.release(tx, a, q)...)
	}
	out.Updates = append(out.Updates, s.grantMerge(tx, a, item.ID, approval, why))
	return out, nil
}

// answerOffer grants the approval question offers, when answer picks its
// choice: the answer's first line, any note after it. It runs in the
// resolution's transaction, after the holds are released. An approval that
// can no longer stand is not granted, and the operator is told why.
func (s Service) answerOffer(tx *Tx, a Actor, question Update, answer string) []Update {
	choice, note, _ := strings.Cut(answer, "\n")
	if question.Offers == nil || choice != ChoiceMergeHead {
		return nil
	}
	approval := *question.Offers
	approval.Question = question.ID
	item := tx.item(question.Item)
	err := approvable(tx, item, approval.Head)
	if err == nil && item.PR != approval.PR {
		err = problem(409, "the task's PR is now %s", item.PR)
	}
	if err != nil {
		return []Update{tx.AppendMessage(coordinatorActor, Request{ID: item.ID, ReplyTo: question.ID, Recipient: "operator"}, "say",
			NoticeOf(NoticeWarning, fmt.Sprintf("Your answer to question %d approved no merge.", question.ID), err.Error(), ""), s.now())}
	}
	return []Update{s.grantMerge(tx, a, item.ID, approval, strings.TrimSpace(note))}
}

// grantMerge records the approval, and has the merge queue call the task's
// host again on its next pass when it holds the PR at that head.
func (s Service) grantMerge(tx *Tx, a Actor, task string, approval MergeApproval, why string) Update {
	now, request := s.now(), "request it with engine task merge-ready"
	if EffectiveDelivery(Root(tx, tx.item(task))) == DeliveryPlan {
		request = "take the finalisation turn with engine task final-turn and " + request
	}
	body := fmt.Sprintf("Approved merging %s at %s while it is behind its base, until %s: %s\n\n"+
		"The merge queue makes the merge once every other check passes. If this head is not in the queue, "+request+". "+
		"The approval ends if the head changes, or the task is stopped or goes back to running. It never allows gh pr merge.",
		approval.PR, approval.Head, now.Add(ApprovalLasts).Format(time.RFC3339), cmp.Or(why, "no reason given"))
	u := tx.AppendUpdate(a, Request{ID: task, ReplyTo: approval.Question}, KindMergeApproved, body, now)
	u.Approval = &approval
	tx.PutUpdate(u)
	if e, ok := tx.QueueEntry(task); ok && e.Head == approval.Head {
		tx.PutQueueEntry(QueueEntry{Task: e.Task, Repo: e.Repo, Request: e.Request, PR: e.PR, Head: e.Head, Seq: e.Seq, Phase: QueueWaiting, PendingRule: e.PendingRule, PendingApproval: e.PendingApproval})
	}
	return u
}

// StandingApproval is the update of the operator's approval to merge task's
// PR at head while behind, or 0. It reads only the updates, so nothing is
// lost on a restart. The newest approval ends after ApprovalLasts, once a
// merge is requested at another head, and once the task leaves the states
// it can stand in or goes back to running. A question's hold is no such
// change: only the state after it counts, against the state the approval was
// given in. One given during a hold ends if the task is released to running.
func StandingApproval(tx *Tx, task Item, pr, head string, now time.Time) int {
	u, ok := tx.LatestUpdate(task.ID, KindMergeApproved)
	if !ok || u.Approval == nil || u.Approval.PR != pr || u.Approval.Head != head || now.Sub(u.At) >= ApprovalLasts ||
		u.Snapshot == nil {
		return 0
	}
	state := u.Snapshot.State
	for next := range tx.UpdatesAfter(u.ID, task.ID) {
		if next.Kind == "overturned" || next.Merge != nil && next.Merge.Head != head {
			return 0
		}
		if next.Snapshot == nil || next.Snapshot.State == state || next.Snapshot.State == "needs-human" {
			continue
		}
		if state = next.Snapshot.State; state == "running" || !approvalState(state) {
			return 0
		}
	}
	return u.ID
}
