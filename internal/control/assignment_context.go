package control

import (
	"strings"
	"unicode/utf8"
)

const (
	// contextRows is the most children, questions, messages and files of a context.
	contextRows = 20
	// contextText is the most characters of each text of one.
	contextText = 4000
	// contextReply is the most characters of each message, answer, and question
	// that has one.
	contextReply = 1000
)

// AssignmentContext is what a fresh reader of an assignment starts from, its own
// session's next conversation above all: bounded, and with nothing that was
// typed in a conversation. What is left out is named, with where to read it.
type AssignmentContext struct {
	// Assignment has each long text cut to contextText. Cut names those.
	Assignment Assignment `json:"assignment"`
	Cut        []string   `json:"cut,omitempty"`
	// Initiative and Work are what it belongs to and is for, as they stand.
	Initiative *ContextLink  `json:"initiative,omitempty"`
	Work       []ContextLink `json:"work,omitempty"`
	// Children are those not ended first, and Questions its open ones first,
	// each with the latest before.
	Children      []ContextChild    `json:"children,omitempty"`
	MoreChildren  bool              `json:"more_children,omitempty"`
	Questions     []ContextQuestion `json:"questions,omitempty"`
	MoreQuestions bool              `json:"more_questions,omitempty"`
	// RequesterGone says that no one is left to answer a question to them.
	RequesterGone bool `json:"requester_gone,omitempty"`
	// Messages are what others wrote to its session, the latest first.
	Messages     []ContextMessage `json:"messages,omitempty"`
	MoreMessages bool             `json:"more_messages,omitempty"`
	// Settled are those of Assignment.WaitFor that need no more waiting.
	Settled   []string         `json:"settled,omitempty"`
	Files     []InitiativeFile `json:"files,omitempty"`
	MoreFiles bool             `json:"more_files,omitempty"`
}

// ContextLink is work that an assignment refers to.
type ContextLink struct {
	ID      string `json:"id"`
	Kind    string `json:"kind"`
	Title   string `json:"title,omitempty"`
	State   string `json:"state,omitempty"`
	Version int    `json:"version,omitempty"`
}

// ContextChild is an assignment that its session asked for, and the questions
// of it that are open.
type ContextChild struct {
	ID        string `json:"id"`
	Role      string `json:"role"`
	Objective string `json:"objective"`
	State     string `json:"state"`
	Reason    string `json:"reason,omitempty"`
	Version   int    `json:"version"`
	Asks      []int  `json:"asks,omitempty"`
}

// ContextQuestion is a question that it asked, and its answer.
type ContextQuestion struct {
	ID int `json:"id"`
	// To is the requester or the operator.
	To          string   `json:"to"`
	Class       string   `json:"class,omitempty"`
	Text        string   `json:"text"`
	Choices     []string `json:"choices,omitempty"`
	Recommended *int     `json:"recommended,omitempty"`
	// Cut says that the question or its answer goes on: the assignment's updates
	// have both whole.
	Cut bool `json:"cut,omitempty"`
	// Answer is the update that answers it, or 0 while it is open, and By whose
	// word it is, as a session's is never the operator's. Of several
	// Answers it is the one that holds (Tx.holds).
	Answer   int    `json:"answer,omitempty"`
	By       string `json:"by,omitempty"`
	Answered string `json:"answered,omitempty"`
	Answers  int    `json:"answers,omitempty"`
}

// ContextMessage is a message to an assignment's session, and whether it goes on.
type ContextMessage struct {
	ID   int    `json:"id"`
	By   string `json:"by"`
	Text string `json:"text"`
	Cut  bool   `json:"cut,omitempty"`
}

func contextOf(tx *Tx, a Actor, as Assignment) *AssignmentContext {
	out := &AssignmentContext{}
	cut := func(name, text string) string {
		short, over := cutRunes(text, contextText)
		if over {
			out.Cut = append(out.Cut, name)
		}
		return short
	}
	as.Deliverable, as.Constraints, as.Brief = cut("deliverable", as.Deliverable), cut("constraints", as.Constraints), cut("brief", as.Brief)
	for _, n := range []struct {
		name string
		note **AssignmentNote
	}{{"checkpoint", &as.Checkpoint}, {"result", &as.Result}} {
		if *n.note != nil {
			note := **n.note
			note.Text = cut(n.name, note.Text)
			*n.note = &note
		}
	}
	out.Assignment = as
	if link := tx.linkTo(as.Initiative); link.ID != "" {
		out.Initiative = &link
	}
	for _, id := range as.Work {
		if link := tx.linkTo(id); link.ID != "" {
			out.Work = append(out.Work, link)
		}
	}
	children := tx.childrenOf(as.ID, contextRows+1)
	children, out.MoreChildren = firstRows(children)
	for _, c := range children {
		child := ContextChild{ID: c.ID, Role: c.Role, Objective: Summary(c.Objective), State: c.State, Reason: Summary(c.Reason), Version: c.Version}
		if c.live() {
			child.Asks = tx.asks(c.ID)
		}
		out.Children = append(out.Children, child)
	}
	out.Questions, out.MoreQuestions = questionsOf(tx, reachOf(tx, a), as.ID)
	out.RequesterGone = as.Requester.ID != "" && !tx.present(as.Requester)
	out.Messages, out.MoreMessages = firstRows(tx.messagesTo(as.ID, contextRows+1))
	for _, ref := range as.WaitFor {
		if done, _ := tx.settled(as, ref); done {
			out.Settled = append(out.Settled, ref)
		}
	}
	out.Files, out.MoreFiles = firstRows(tx.latestFiles(as.ID, contextRows+1))
	return out
}

// cutRunes is text, or its first limit characters and whether it has more.
func cutRunes(text string, limit int) (string, bool) {
	if utf8.RuneCountInString(text) <= limit {
		return text, false
	}
	return strings.TrimSpace(string([]rune(text)[:limit])) + "…", true
}

func firstRows[T any](rows []T) ([]T, bool) {
	if len(rows) > contextRows {
		return rows[:contextRows], true
	}
	return rows, false
}

// linkTo is the item or the assignment id as it stands, unless it is deleted.
func (t *Tx) linkTo(id string) ContextLink {
	if as, ok := t.Assignment(id); ok {
		return ContextLink{ID: as.ID, Kind: KindAssignment, Title: Summary(as.Objective), State: as.State, Version: as.Version}
	}
	item := t.item(id)
	if item.Deleted != nil || Root(t, item).Deleted != nil {
		return ContextLink{}
	}
	return ContextLink{ID: item.ID, Kind: item.Kind, Title: item.Title, State: StateWord(item.State), Version: item.Version}
}

// messagesTo are the latest limit messages to the session of the assignment id,
// a remark or a correction of the operator's among them: none of its own, none
// to the operator, and no answer that its questions show.
func (t *Tx) messagesTo(id string, limit int) (out []ContextMessage) {
	for u := range t.said(id) {
		to := t.update(u.ReplyTo)
		answers := u.Kind == "reply" && to.Kind == KindAssignmentQuestion || u.Kind == "overturned" && to.Kind == "decision"
		if u.Recipient == "operator" || t.attempt(u.Author).Item == id || answers {
			continue
		}
		m := ContextMessage{ID: u.ID, By: u.Author}
		m.Text, m.Cut = cutRunes(u.Body, contextReply)
		if out = append(out, m); len(out) == limit {
			break
		}
	}
	return out
}

// questionsOf are what the assignment id asked, the open ones first, then the
// latest answered.
func questionsOf(tx *Tx, reads reach, id string) ([]ContextQuestion, bool) {
	var open, answered []ContextQuestion
	for q := range tx.QuestionsAbout(id) {
		row := ContextQuestion{ID: q.ID, To: q.Recipient, Class: q.Class, Choices: q.Choices, Recommended: q.Recommended}
		if row.Answer, row.Answers = tx.holds(q); row.Answer == 0 {
			row.Text, row.Cut = cutRunes(q.Body, contextText)
			open = append(open, row)
			continue
		}
		row.Text, row.Cut = cutRunes(q.Body, contextReply)
		if u := tx.update(row.Answer); reads.update(tx, u) {
			decided, _, _ := strings.Cut(u.Body, typedWords)
			over := false
			row.By = u.Author
			row.Answered, over = cutRunes(decided, contextReply)
			row.Cut = row.Cut || over
			if u.Kind == KindPaneAnswer {
				row.By = operatorActor.Name // picked in the session's own pane
			}
		}
		answered = append([]ContextQuestion{row}, answered...)
		answered = answered[:min(len(answered), contextRows+1)]
	}
	return firstRows(append(open, answered...))
}
