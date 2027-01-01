package control

import (
	"crypto/ed25519"
	"encoding/hex"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// The update kinds of the operator's pane input, which a session's prompt
// hook posts with the pane-input op: an answer picks a choice of an open
// question that holds the session's item, and resolves it; a message is
// chat, or was sent while no question was open, and resolves nothing.
const (
	KindPaneAnswer  = "pane-answer"
	KindPaneMessage = "pane-message"
)

// PaneInput is how the prompt hook vouches for a pane-input post: the
// signature, with its run's pane key, of PaneMessage, and whether the text
// was found among the prompts in the session's transcript.
type PaneInput struct {
	Signature  string `json:"signature,omitempty"`
	Transcript bool   `json:"transcript,omitempty"`
	// At is when the session submitted the text, by its host's clock.
	At time.Time `json:"at,omitzero"`
	// Entered is when the operator entered it, by that clock too, never later
	// than they did: before At for text that waited for a turn to end. It is
	// zero when the hook cannot tell.
	Entered time.Time `json:"entered,omitzero"`
}

// PaneText is what a pane answer or message records of its post: when the
// operator typed it, by the host's clock, and whether the prompt hook vouched
// for it (paneDoubts found none). Typed is an answer's text as typed, when it
// is not the choice's own.
type PaneText struct {
	At      time.Time `json:"at,omitzero"`
	Entered time.Time `json:"entered,omitzero"`
	Vouched bool      `json:"vouched,omitempty"`
	Typed   string    `json:"typed,omitempty"`
}

// PaneMessage is what the prompt hook signs for the operator's text in the
// session of attempt, posted under request key with what vouch says, its
// signature aside: a resend under another key, time or claim fails.
func PaneMessage(attempt, key string, vouch PaneInput, text string) []byte {
	entered := ""
	if !vouch.Entered.IsZero() {
		entered = " entered " + vouch.Entered.UTC().Format(time.RFC3339Nano)
	}
	return fmt.Appendf(nil, "engine pane input"+entered+"\n%s\n%s\n%s\n%t\n%s", attempt, key, vouch.At.UTC().Format(time.RFC3339Nano), vouch.Transcript, text)
}

// Started records the opened window and branch, along with the hex-encoded
// public pane key, if the run has one.
func (s Service) Started(id, window, paneKey, branch string) error {
	return s.setAttempt(id, "running", window, paneKey, branch)
}

// paneInput records the text the operator typed into the pane of the
// calling session for the session's own item. A pick (picked) resolves its
// question, restoring the held tasks as a resolution does, and records the
// choice; any other text is chat, recorded verbatim, as a reply to the open
// question when that is on the same item, and leaves it open. A pick of a question that offers a merge
// approval leaves it open too, and the session is told where the operator can
// answer it. A post the hook did not vouch for (an absent or invalid
// signature, or text missing from the transcript) is still recorded, and
// resolves alike, but raises one coordinator note to the operator.
func (s Service) paneInput(tx *Tx, a Actor, r Request) (Response, error) {
	if a.Role != "worker" {
		return Response{}, problem(403, "pane input comes only from a session's prompt hook")
	}
	if strings.TrimSpace(r.Body) == "" {
		return Response{}, problem(400, "pane input text is required")
	}
	at := tx.attempt(a.Attempt)
	item := at.Item
	if r.ID != "" && r.ID != item {
		return Response{}, problem(403, "pane input is for the session's own item, %s", item)
	}
	vouch := PaneInput{}
	if r.Pane != nil {
		vouch = *r.Pane
	}
	doubts := paneDoubts(at, r.Key, r.Body, vouch)
	question, choice := Update{}, ""
	if at.Planning == "" {
		spokenSince(tx, item)
	}
	if !isHarnessCommand(r.Body) {
		question, choice = paneQuestion(tx, a, item, r.Body, vouch.At)
		if choice != "" {
			if err := alreadyResolved(tx, question.ID); err != nil {
				return Response{}, err
			}
		}
		s.operatorSpoke(tx, at, vouch.At)
		if len(doubts) == 0 && at.Planning == "" {
			entered := vouch.Entered
			if entered.IsZero() {
				entered = vouch.At
			}
			s.invited(tx, item, entered)
		}
	}
	// This text arrives on the session's credential, which can forge it, so
	// it never answers a question that offers a merge approval.
	answers := choice != "" && question.Offers == nil
	text := PaneText{At: vouch.At, Entered: vouch.Entered, Vouched: len(doubts) == 0}
	kind, about, body := KindPaneMessage, item, r.Body
	if answers {
		kind, about, body = KindPaneAnswer, question.Item, choice
		if strings.TrimSpace(r.Body) != choice {
			text.Typed = r.Body
		}
	}
	replyTo := question.ID
	if question.Item != about {
		replyTo = 0 // chat about a question on the plan has nothing to reply to in the task's own thread
	}
	u := tx.AppendUpdate(a, Request{ID: about, ReplyTo: replyTo}, kind, body, s.now())
	u.Pane = &text
	tx.PutUpdate(u)
	out := Response{Updates: []Update{u}}
	outcome := "resolved nothing"
	switch {
	case answers:
		outcome = fmt.Sprintf("resolved question %d", question.ID)
		out.Updates = append(out.Updates, s.release(tx, a, question)...)
	case choice != "":
		out.Updates = append(out.Updates, s.refusePane(tx, item, u.ID, question.ID))
	}
	if len(doubts) > 0 {
		out.Updates = append(out.Updates, s.doubtPane(tx, at, u.ID, outcome, doubts))
	}
	return out, nil
}

// operatorSpoke records on the calling session's attempt when the operator
// last typed in its pane: at, by the host's clock, but never after now.
func (s Service) operatorSpoke(tx *Tx, attempt Attempt, at time.Time) {
	now := s.now()
	if at.IsZero() || at.After(now) {
		at = now
	}
	if at.After(attempt.OperatorSpoke) {
		attempt.OperatorSpoke = at.UTC()
		tx.PutAttempt(attempt)
	}
}

// spokenSince has a round or a restart of initiative that had saved save again:
// the operator typed in its session since. A skill they called by its command
// starts a turn as other text does, and is lost as easily.
func spokenSince(tx *Tx, initiative string) {
	if k, _ := tx.KeptSession(initiative); k.Restart != nil && !k.Restart.Saved.IsZero() {
		k.Restart.Spoken = true
		tx.PutKeptSession(k)
	}
	if r := tx.OpenRound(initiative); r != nil && !r.Saved.IsZero() {
		r.Spoken = true
		tx.putRound(*r)
	}
}

// refusePane tells item's session that pane message id picked a choice of
// question, which offers a merge approval, and so answered nothing.
func (s Service) refusePane(tx *Tx, item string, id, question int) Update {
	return tx.AppendUpdate(coordinatorActor, Request{ID: item, ReplyTo: question}, KindPaneRefused, fmt.Sprintf(
		"The text typed in this session's pane (update %d) answered nothing: question %d offers to approve a merge, and only the operator's own credential can answer it. "+
			"It is still open. Tell the operator to answer it on the dashboard, in Telegram, or with engine resolve %d %q in their own terminal, then end your turn. Never run that yourself.",
		id, question, question, ChoiceMergeHead), s.now())
}

// doubtPane notes to the operator that pane input id, with its outcome, may
// not be theirs.
func (s Service) doubtPane(tx *Tx, at Attempt, id int, outcome string, doubts []string) Update {
	item := at.Item
	stop := "engine task stop " + item
	if tx.item(item).Kind == "plan" {
		stop = "engine plan stop " + item + " --version <n>"
	}
	if tx.item(item).Kind == KindInitiative {
		stop = "engine initiative session close " + item
	}
	if assignmentRef.MatchString(item) {
		stop = "engine session stop " + item
	}
	if at.Planning != "" {
		stop = "engine plan session close " + at.Planning
	}
	note := NoticeOf(NoticeWarning,
		fmt.Sprintf("Pane input %d on %s may not be the operator's. It is recorded and %s.", id, item, outcome),
		fmt.Sprintf("%s. If you did not type it, stop it or tell its session your answer (engine tell %s).", strings.Join(doubts, ", and "), item), stop)
	return tx.AppendMessage(coordinatorActor, Request{ID: item, Recipient: "operator"}, "say", note, s.now())
}

// harnessCommand is a harness's own command, such as /compact or /model x,
// which answers no question; a path such as /tmp/x is not one.
var harnessCommand = regexp.MustCompile(`^/[A-Za-z][A-Za-z0-9_:-]*(\s|$)`)

func isHarnessCommand(text string) bool { return harnessCommand.MatchString(strings.TrimSpace(text)) }

// clockSkew is how far a host's clock may run behind the server's: a
// question asked up to this long after a text's submission time may still
// be the one it answers.
const clockSkew = 30 * time.Second

// typedAfter reports whether text submitted at at, by its host's clock, may
// answer question: it was not typed before the question was asked. A zero at
// bounds nothing.
func typedAfter(question Update, at time.Time) bool {
	return at.IsZero() || !question.At.After(at.Add(clockSkew))
}

// Keep a question that expired under an incoming pick in its original
// position. A late pick must lose to its decision, never shift to another
// question. Chat still belongs to the first open question.
func (tx *Tx) paneCandidate(q Update, text string, typed time.Time) bool {
	by := tx.Resolution(q.ID)
	if by == 0 {
		return true
	}
	if _, ok := picked(q, text); !ok && !ambiguous(text) {
		return false
	}
	if tx.expired[q.ID] {
		return true
	}
	if typed.IsZero() {
		return false
	}
	answer := tx.update(by)
	return answer.Kind == "decision" && answer.At.After(typed)
}

// paneQuestion is the open question a pane input submitted at at is about,
// and the choice text picks of it, empty for chat. The questions are those
// that hold item and were asked before at, the session's own first, then the
// oldest. A choice's text picks from the first question that has it; a number
// or a bare assent could mean any of them, so it picks only from the first.
// Chat is about the first; with no open question it is about none. A plan's
// planner never answers a question one of its tasks asked on the plan.
func paneQuestion(tx *Tx, a Actor, item, text string, at time.Time) (Update, string) {
	var own, others []Update
	for u := range tx.QuestionsAbout(item) {
		if u.Recipient == RecipientRequester || u.Task != "" && u.Task != item || !typedAfter(u, at) || !tx.paneCandidate(u, text, at) {
			continue // a task's question on its plan holds that task, not the plan's planner
		}
		if u.Author == a.Name {
			own = append(own, u)
		} else {
			others = append(others, u)
		}
	}
	open := append(own, others...)
	if len(open) == 0 {
		return Update{}, ""
	}
	if choice, ok := picked(open[0], text); ok || ambiguous(text) {
		return open[0], choice
	}
	for _, q := range open[1:] {
		if choice, ok := pickedText(q, text); ok {
			return q, choice
		}
	}
	return open[0], ""
}

// paneDoubts are the reasons a pane-input post may not have come through
// its session's prompt hook.
func paneDoubts(at Attempt, key, text string, vouch PaneInput) []string {
	var doubts []string
	switch {
	case vouch.Signature == "":
		doubts = append(doubts, "it is unsigned")
	case !validPaneSignature(at, key, text, vouch):
		doubts = append(doubts, "its signature does not match the run's pane key")
	}
	if !vouch.Transcript {
		doubts = append(doubts, "it is missing from the prompts in the session's transcript")
	}
	return doubts
}

func validPaneSignature(at Attempt, key, text string, vouch PaneInput) bool {
	pub, err := hex.DecodeString(at.PaneKey)
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return false
	}
	sig, err := hex.DecodeString(vouch.Signature)
	return err == nil && ed25519.Verify(pub, PaneMessage(at.ID, key, vouch, text), sig)
}
