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
// hook posts with the pane-input op: an answer resolves the open question
// that holds the session's item; a message, sent while none did, resolves
// nothing.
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
}

// PaneMessage is what the prompt hook signs for the operator's text in the
// session of attempt, posted under request key with what vouch says, its
// signature aside: a resend under another key, time or claim fails.
func PaneMessage(attempt, key string, vouch PaneInput, text string) []byte {
	return fmt.Appendf(nil, "engine pane input\n%s\n%s\n%s\n%t\n%s", attempt, key, vouch.At.UTC().Format(time.RFC3339Nano), vouch.Transcript, text)
}

// Started records the opened window and branch, along with the hex-encoded
// public pane key, if the run has one.
func (s Service) Started(id, window, paneKey, branch string) error {
	return s.setAttempt(id, "running", window, paneKey, branch)
}

// paneInput records the text the operator typed into the pane of the
// calling session, verbatim, for the session's own item. It resolves the
// open question it answers (paneQuestion), if any, restoring the held tasks
// as a resolution does; one that offers a merge approval stays open, and the
// session is told where the operator can answer it. A post the hook did not vouch for (an absent or invalid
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
	r.ID, r.Recipient, r.ReplyTo, r.RequiresReply, r.Pane = item, "", 0, false, nil
	kind, question := KindPaneMessage, 0
	if !harnessCommand.MatchString(strings.TrimSpace(r.Body)) {
		question = paneQuestion(tx, a, item, vouch.At)
	}
	// This text arrives on the session's credential, which can forge it, so
	// it never answers a question that offers a merge approval.
	offered := 0
	if tx.update(question).Offers != nil {
		offered, question = question, 0
	}
	if question > 0 {
		kind, r.ID, r.ReplyTo = KindPaneAnswer, tx.update(question).Item, question
	}
	u := tx.AppendUpdate(a, r, kind, r.Body, s.now())
	out := Response{Updates: []Update{u}}
	if question > 0 {
		out.Updates = append(out.Updates, s.release(tx, a, tx.update(question))...)
	}
	if offered > 0 {
		out.Updates = append(out.Updates, tx.AppendUpdate(coordinatorActor, Request{ID: item, ReplyTo: offered}, KindPaneRefused, fmt.Sprintf(
			"The text typed in this session's pane (update %d) answered nothing: question %d offers to approve a merge, and only the operator's own credential can answer it. "+
				"It is still open. Tell the operator to answer it on the dashboard, in Telegram, or with engine resolve %d %q in their own terminal, then end your turn. Never run that yourself.",
			u.ID, offered, offered, ChoiceMergeHead), s.now()))
	}
	if doubts := paneDoubts(at, r.Key, r.Body, vouch); len(doubts) > 0 {
		outcome := "resolved nothing"
		if question > 0 {
			outcome = fmt.Sprintf("resolved question %d", question)
		}
		stop := "engine task stop " + item
		if tx.item(item).Kind == "plan" {
			stop = "engine plan stop " + item + " --version <n>"
		}
		note := NoticeOf(NoticeWarning,
			fmt.Sprintf("Pane input %d on %s may not be the operator's. It is recorded and %s.", u.ID, item, outcome),
			fmt.Sprintf("%s. If you did not type it, stop it or tell its session your answer (engine tell %s).", strings.Join(doubts, ", and "), item), stop)
		out.Updates = append(out.Updates, tx.AppendMessage(Actor{Name: "coordinator", Role: "coordinator"}, Request{ID: item, Recipient: "operator"}, "say", note, s.now()))
	}
	return out, nil
}

// harnessCommand is a harness's own command, such as /compact or /model x,
// which answers no question; a path such as /tmp/x is not one.
var harnessCommand = regexp.MustCompile(`^/[A-Za-z][A-Za-z0-9_:-]*(\s|$)`)

// clockSkew is how far a host's clock may run behind the server's: a
// question asked up to this long after a text's submission time may still
// be the one it answers.
const clockSkew = 30 * time.Second

// paneQuestion is the open question a pane input submitted at at answers,
// or 0: of the open questions that hold item and were asked before at, the
// oldest the session asked itself, else the oldest. A plan's planner never
// answers a question one of its tasks asked on the plan. A question asked after
// the text was typed is not its answer. A zero at bounds nothing.
func paneQuestion(tx *Tx, a Actor, item string, at time.Time) int {
	other := 0
	for u := range tx.QuestionsAbout(item) {
		if u.Task != "" && u.Task != item || tx.Resolution(u.ID) > 0 {
			continue // a task's question on its plan holds that task, not the plan's planner
		}
		if !at.IsZero() && u.At.After(at.Add(clockSkew)) {
			continue
		}
		if u.Author == a.Name {
			return u.ID
		}
		if other == 0 {
			other = u.ID
		}
	}
	return other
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
