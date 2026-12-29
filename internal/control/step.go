package control

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// KindStep is a session's one line on what it is doing now. It is an update
// of its own kind, so nothing that acts on messages sees it: it wakes no
// session, is addressed to no one and is no item's latest message.
const KindStep = "step"

// The most characters a step and a request's result line hold.
const (
	StepMax   = 80
	ResultMax = 120
)

// step is the step op: a session's on its own task or initiative, or a
// planner's on its plan or one of its tasks.
func (s Service) step(tx *Tx, a Actor, r Request) (Response, error) {
	item, ok := tx.Item(r.ID)
	if !ok || item.Kind == "repo" {
		return Response{}, problem(404, "unknown plan, task or initiative")
	}
	if !workerItem(tx, a, item.ID) {
		return Response{}, problem(403, "a session posts steps on its own work only")
	}
	text := strings.TrimSpace(r.Body)
	if text == "" {
		return Response{}, problem(400, "a step says what is being done")
	}
	if err := shortLine("a step", text, StepMax); err != nil {
		return Response{}, err
	}
	return Response{Updates: []Update{tx.AppendUpdate(a, Request{ID: item.ID}, KindStep, text, s.now())}}, nil
}

// resultField refuses a result line on any operation but a merge or
// integration request, and one that is not a short line.
func resultField(r Request) error {
	if r.Result == "" {
		return nil
	}
	if r.Op != "merge-request" && r.Op != KindIntegrateRequest && r.Op != OpTaskFinish {
		return problem(400, "only merge-request, integrate-request and task-finish take a result")
	}
	return shortLine("a result", strings.TrimSpace(r.Result), ResultMax)
}

// shortLine refuses text, which what names, unless it is one line of at most
// limit characters.
func shortLine(what, text string, limit int) error {
	if strings.ContainsFunc(text, func(r rune) bool { return unicode.IsControl(r) || r == '\u2028' || r == '\u2029' }) {
		return problem(400, "%s is one line of plain text", what)
	}
	if n := utf8.RuneCountInString(text); n > limit {
		return problem(400, "%s is at most %d characters, not %d", what, limit, n)
	}
	return nil
}
