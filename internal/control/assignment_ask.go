package control

import (
	"cmp"
	"database/sql"
	"fmt"
	"strconv"
	"strings"
)

// KindAssignmentQuestion is the kind of a question that an assignment's session
// asks whoever asked for it. It is no ask: it is never the operator's to settle,
// holds no work, and no default or decider answers it. Any reply to it is its
// answer, and only that of the one who wrote it.
const KindAssignmentQuestion = "assignment-question"

// RecipientRequester is the recipient of such a question.
const RecipientRequester = "requester"

// asksRequester is the assignment whose session a asks r, and whether the
// question goes to its requester. It goes to the operator when the session says
// so, when it is of a hard-stop class, which only a human settles, and when no
// one else is there to answer.
func asksRequester(tx *Tx, a Actor, r Request) (Assignment, bool) {
	if a.Role != "worker" || r.Op != "ask" {
		return Assignment{}, false
	}
	as, ok := tx.Assignment(executionOwner(tx, a).ID)
	human := r.Recipient == "operator" || r.Class != "" || r.Reserved != "" || r.MergeHead != ""
	return as, ok && as.ID == r.ID && !human && as.Requester.ID != "" && tx.present(as.Requester)
}

// askRequester records the question r of as on its own thread, and points its
// requester to it.
func (s Service) askRequester(tx *Tx, a Actor, r Request, as Assignment) (Response, error) {
	if err := composed(a, &r); err != nil {
		return Response{}, err
	}
	r.Recipient, r.RequiresReply, r.ReplyTo = RecipientRequester, true, 0
	u := tx.AppendUpdate(a, r, KindAssignmentQuestion, r.Body, s.now())
	u.Undo = r.Undo
	tx.PutUpdate(u)
	notice := AssignmentNotice{Assignment: as.ID, Version: as.Version, State: as.State, Question: u.ID, To: as.Requester}
	offers := ""
	if len(r.Choices) > 0 {
		offers = "\n\nIts choices: " + strings.Join(r.Choices, "; ")
	}
	s.point(tx, notice, Update{Item: as.Requester.ID,
		Body: fmt.Sprintf("%s asks: %s%s\n\nRead all of it with %s, then answer it with engine reply %d <text>", as.ID, Summary(r.Body), offers, showCommand(as.ID), u.ID)})
	return Response{Updates: []Update{u}, Next: fmt.Sprintf("the %s session of %s answers this, not the operator. Go on with what does not need it, or wait for it: engine session wait %s --for %d --version %d",
		as.Requester.Kind, as.Requester.ID, as.ID, u.ID, as.Version)}, nil
}

// answer is the update that answers question q, or 0: a reply answers a question
// to a requester, and only a decision one to the operator.
func (t *Tx) answer(q Update) int {
	if q.Kind == KindAssignmentQuestion {
		return t.reply(q.ID, "'reply',"+resolvedKinds)
	}
	return t.Resolution(q.ID)
}

// holds is the answer to q that holds now, or 0 while q is open, and how many
// it got. The operator's word is over any session's: their decision, or what
// they put in place of one when they overturned it, then their latest reply.
// Of sessions' replies the latest holds.
func (t *Tx) holds(q Update) (id, answers int) {
	if q.Kind == KindAssignmentQuestion {
		id, answers = t.replied(q.ID)
	}
	if decided := t.Resolution(q.ID); decided != 0 {
		id, answers = cmp.Or(t.reply(decided, "'overturned'"), decided), answers+1
	}
	return id, answers
}

// replied is the latest reply to question id, of the operator's if there is
// one, and how many there are.
func (t *Tx) replied(id int) (latest, n int) {
	t.rows(func(rows *sql.Rows) error {
		var theirs int
		err := rows.Scan(&n, &latest, &theirs)
		latest = cmp.Or(theirs, latest)
		return err
	}, "SELECT COUNT(*), COALESCE(MAX(id), 0), COALESCE(MAX(CASE WHEN author='operator' THEN id END), 0) FROM updates WHERE reply_to=? AND kind='reply'", id)
	return latest, n
}

// asks are the open questions of the assignment id to its requester.
func (t *Tx) asks(id string) (open []int) {
	for q := range t.QuestionsAbout(id) {
		if q.Kind == KindAssignmentQuestion && t.answer(q) == 0 {
			open = append(open, q.ID)
		}
	}
	return open
}

// waitsFor checks what as would wait for, each an assignment that its session
// asked for or a question that it asked, so that no two can wait for each
// other, and returns those that are settled: what came before the wait, which
// then must not begin.
func waitsFor(tx *Tx, as Assignment, refs []string) (settled []string, err error) {
	if len(refs) > assignmentWorkMax {
		return nil, problem(400, "a wait is for at most %d assignments and questions", assignmentWorkMax)
	}
	for _, ref := range refs {
		done, ok := tx.settled(as, ref)
		if !ok {
			return nil, problem(400, "%s does not wait for %q: name an assignment that it asked for, or the number of a question that it asked", as.ID, ref)
		}
		if done {
			settled = append(settled, ref)
		}
	}
	return settled, nil
}

// unheard reports whether q, which as asked, is open to a requester that is
// gone: no one is left to answer it, and its session can ask the operator.
func (t *Tx) unheard(as Assignment, q Update) bool {
	return q.Kind == KindAssignmentQuestion && t.answer(q) == 0 && !t.present(as.Requester)
}

// settled reports whether ref, a child of as or a question it asked, needs no
// more waiting: the child ended or asks something itself, or the question has
// its answer or is unheard. ok is false for anything else.
func (t *Tx) settled(as Assignment, ref string) (done, ok bool) {
	if child, found := t.Assignment(ref); found {
		return !child.live() || len(t.asks(child.ID)) > 0, child.Parent == as.ID
	}
	n, err := strconv.Atoi(ref)
	if err != nil {
		return false, false
	}
	q := t.update(n)
	return t.answer(q) != 0 || t.unheard(as, q), q.RequiresReply && q.Item == as.ID
}
