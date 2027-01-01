package control

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ReasonNoQuote is answered's refusal of a quote that no vouched pane
// message typed after the question holds.
const ReasonNoQuote = "quote-not-found"

var operatorActor = Actor{Name: "operator", Role: "operator"}

// PaneQuote is where a resolution the asking session recorded (the answered
// op), or an approval by an initiative's session (approveQuoted), took the
// operator's decision from: their words, the pane message that holds them,
// and the attempt that recorded it.
type PaneQuote struct {
	Text    string `json:"text"`
	Message int    `json:"message"`
	Attempt string `json:"attempt"`
}

// typedWords parts a decision from the words typed in a pane that it rests on.
const typedWords = "\n\nThe operator's words, in pane message "

// quoteField refuses a quote on any operation but answered and, by a session,
// approve: the operator's own credential needs none.
func quoteField(a Actor, r Request) error {
	if r.Quote != "" && r.Op != "answered" && (r.Op != "approve" || a.Role != "worker") {
		return problem(400, "only answered, and an approval by an initiative's session, take a quote")
	}
	return nil
}

// answered records the operator's decision on a question the calling session
// asked, which they gave in other words in its pane: r.Body is the decision
// and r.Quote their words, which a vouched pane message must hold. The
// resolution is the operator's. It never answers a question that offers a
// merge, since the words arrived on the session's credential.
func (s Service) answered(tx *Tx, a Actor, r Request) (Response, error) {
	if a.Role != "worker" {
		return Response{}, problem(403, "answered is for the session that asked: the operator uses engine resolve")
	}
	question, ok := tx.Update(r.ReplyTo)
	switch {
	case !ok || !question.RequiresReply:
		return Response{}, problem(404, "update %d is not a question", r.ReplyTo)
	case question.Author != a.Name:
		return Response{}, problem(403, "question %d is not this session's own", question.ID)
	case question.Offers != nil:
		return Response{}, problem(403, "question %d offers to approve a merge: only the operator's own credential can answer it, on the dashboard, in Telegram or with engine resolve in their terminal", question.ID)
	}
	if err := alreadyResolved(tx, question.ID); err != nil {
		return Response{}, err
	}
	decision, quote := strings.TrimSpace(r.Body), strings.TrimSpace(r.Quote)
	if decision == "" || quote == "" {
		return Response{}, problem(400, "answered takes the decision and, with --quote, the operator's words for it")
	}
	message := quoted(tx, a, question, quote)
	if message.ID == 0 {
		return Response{}, &Problem{Status: 409, Reason: ReasonNoQuote, Message: fmt.Sprintf(
			"no verified message typed in this session's pane after question %d holds that quote; it is still open. "+
				"Quote the operator word for word, from one message. One typed in the last minute may still be on its way: try again shortly", question.ID)}
	}
	body := fmt.Sprintf("%s"+typedWords+"%d: “%s”", decision, message.ID, cutEnds(message.Body, quote))
	u := tx.AppendUpdate(operatorActor, Request{ID: question.Item, ReplyTo: question.ID}, "resolved", body, s.now())
	u.Quote = &PaneQuote{Text: quote, Message: message.ID, Attempt: a.Attempt}
	tx.PutUpdate(u)
	return Response{Updates: append([]Update{u}, s.release(tx, operatorActor, question)...)}, nil
}

// quoted is the first message typed in the calling session's pane after
// question that its prompt hook vouched for and that holds quote, or none. One
// recorded before the question came before it, whatever the clocks say.
func quoted(tx *Tx, a Actor, question Update, quote string) Update {
	for u := range tx.UpdatesAfter(question.ID, tx.attempt(a.Attempt).Item) {
		if u.Kind == KindPaneMessage && u.Author == a.Name && u.Pane != nil && u.Pane.Vouched && !u.Pane.At.IsZero() &&
			typedAfter(question, u.Pane.At) && !isHarnessCommand(u.Body) && hasQuote(u.Body, quote) {
			return u
		}
	}
	return Update{}
}

// cutEnds is quote with an ellipsis at each end where message goes on, so
// that "go ahead" cut from "do not go ahead" does not read as all they said.
func cutEnds(message, quote string) string {
	message, quote = strings.Join(strings.Fields(message), " "), strings.Join(strings.Fields(quote), " ")
	if message != quote && strings.HasPrefix(message, quote) {
		return quote + "…" // it may end with the same words too
	}
	if !strings.HasPrefix(message, quote) {
		quote = "…" + quote
	}
	if !strings.HasSuffix(message, strings.TrimPrefix(quote, "…")) {
		quote += "…"
	}
	return quote
}

// hasQuote reports whether message holds the whole of quote, word for word: any
// run of white space or line breaks matches any other, and nothing else may
// differ. It starts and ends at word boundaries, so "go" is not in "ago".
func hasQuote(message, quote string) bool {
	message, quote = strings.Join(strings.Fields(message), " "), strings.Join(strings.Fields(quote), " ")
	if !strings.ContainsFunc(quote, inWord) {
		return false // no words, so no evidence
	}
	first, _ := utf8.DecodeRuneInString(quote)
	last, _ := utf8.DecodeLastRuneInString(quote)
	for from := 0; ; {
		i := strings.Index(message[from:], quote)
		if i < 0 {
			return false
		}
		start := from + i
		end := start + len(quote)
		before, _ := utf8.DecodeLastRuneInString(message[:start])
		after, _ := utf8.DecodeRuneInString(message[end:])
		if cut := inWord(first) && inWord(before) || inWord(last) && inWord(after); !cut {
			return true
		}
		_, size := utf8.DecodeRuneInString(message[start:])
		from = start + size
	}
}

func inWord(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }

// askNext tells the session a, whose message was an ask, what closes its
// question, so that it takes no other text typed in its pane for an answer. It
// is empty for any other message or caller.
func askNext(a Actor, question Update) string {
	if question.Kind != "ask" || a.Role != "worker" {
		return ""
	}
	const chat = "Any other text in your pane is chat: the question stays open, so reply to it and do not act as if it were answered."
	if question.Offers != nil {
		return "No text in your pane closes this question: it offers a merge, which the operator approves on the dashboard, in Telegram or with engine resolve. Reply to what they type and do not act as if it were answered."
	}
	picks := "This question has no choices, so no text typed in your pane closes it."
	if len(question.Choices) > 0 {
		named := make([]string, len(question.Choices))
		for i, c := range question.Choices {
			named[i] = fmt.Sprintf("%d %q", i+1, c)
		}
		yes := ""
		if question.Recommended != nil {
			yes = ", or a bare " + strings.Join(assents, ", ") + " for the recommended one"
		}
		picks = fmt.Sprintf("In your pane, only a pick closes this question: a choice's text or number (%s)%s.", strings.Join(named, ", "), yes)
	}
	return picks + " " + chat + fmt.Sprintf(
		" Once their words settle it, run engine answered %d \"<decision>\" --quote \"<their words>\"; if they are unclear, ask what they meant.", question.ID)
}
