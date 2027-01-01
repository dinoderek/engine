package controlcmd

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

// assignmentAnswer is what `engine session` prints of out, the server's answer
// to c.
func assignmentAnswer(c assignmentCommand, out control.Response) string {
	switch {
	case c.Op == control.OpAssignmentList:
		return assignmentList(c, out)
	case out.Context != nil:
		return contextText(*out.Context)
	case out.Assignment == nil:
		return "The server sent no session.\n"
	case c.full:
		return contextText(wholeContext(*out.Assignment))
	}
	as := *out.Assignment
	var b strings.Builder
	if len(out.Settled) > 0 {
		fmt.Fprintf(&b, "No wait: %s needs none. Read what came of it with engine session show %s, then go on or wait for the rest.\n", strings.Join(out.Settled, ", "), as.ID)
	}
	for _, below := range out.Assignments {
		fmt.Fprintf(&b, "%s is %s, version %d\n", below.ID, below.State, below.Version)
	}
	fmt.Fprintf(&b, "%s is %s, version %d\n", as.ID, as.State, as.Version)
	return b.String()
}

// wholeContext is as with its texts whole, and only the IDs of what it is for.
func wholeContext(as control.Assignment) control.AssignmentContext {
	c := control.AssignmentContext{Assignment: as}
	for _, id := range as.Work {
		c.Work = append(c.Work, control.ContextLink{ID: id})
	}
	if as.Initiative != "" {
		c.Initiative = &control.ContextLink{ID: as.Initiative}
	}
	return c
}

func assignmentList(c assignmentCommand, out control.Response) string {
	if len(out.Assignments) == 0 {
		return "No sessions.\n"
	}
	var b strings.Builder
	for _, as := range out.Assignments {
		fmt.Fprintf(&b, "%s  %s  %s — %s", as.ID, as.State, as.Role, summaryText(as.Objective))
		if as.Reason != "" {
			fmt.Fprintf(&b, " (%s)", summaryText(as.Reason))
		}
		b.WriteByte('\n')
	}
	if next := out.RecordNext; next != nil {
		words := []string{"engine session list"}
		for _, w := range []string{c.ID, label("--state ", c.State), "--after " + next.Name} {
			if w != "" {
				words = append(words, w)
			}
		}
		fmt.Fprintf(&b, "More: %s\n", strings.Join(words, " "))
	}
	return b.String()
}

func label(name, value string) string {
	if value == "" {
		return ""
	}
	return name + value
}

// contextText is `engine session show`: an assignment for someone who knows
// nothing of it yet, each part left out when there is none.
func contextText(c control.AssignmentContext) string {
	as := c.Assignment
	var b strings.Builder
	fmt.Fprintf(&b, "%s  %s, %s, version %d\n", as.ID, as.Role, as.State, as.Version)
	if as.Collaborative {
		b.WriteString("The operator takes part in it.\n")
	}
	if as.Reason != "" {
		why := "Why"
		if as.State == control.AssignmentWaiting {
			why = "Waits"
		}
		fmt.Fprintf(&b, "%s: %s\n", why, summaryText(as.Reason))
	}
	for _, ref := range c.Settled {
		fmt.Fprintf(&b, "   %s needs no more waiting\n", ref)
	}
	by := cmp.Or(as.Requester.ID, "the operator")
	fmt.Fprintf(&b, "Asked for by %s (%s)", by, as.Requester.Kind)
	if as.Asked != nil {
		fmt.Fprintf(&b, ", on the operator's own request in update %d", as.Asked.Update)
	}
	if as.Parent != "" {
		fmt.Fprintf(&b, ", first in %s", as.Root)
	}
	b.WriteByte('\n')
	part := func(name, text string) {
		if text == "" {
			return
		}
		fmt.Fprintf(&b, "\n%s\n%s", name, markdownText(text))
		if slices.Contains(c.Cut, strings.ToLower(name)) {
			fmt.Fprintf(&b, "(cut: engine session show %s --full has it whole)\n", as.ID)
		}
	}
	part("Objective", as.Objective)
	part("Deliverable", as.Deliverable)
	part("Constraints", as.Constraints)
	part("Brief", as.Brief)
	for _, n := range []struct {
		name string
		note *control.AssignmentNote
	}{{"Checkpoint", as.Checkpoint}, {"Result", as.Result}} {
		if n.note != nil {
			part(n.name, n.note.Text)
			fmt.Fprintf(&b, "(by %s, %s)\n", n.note.Attempt, n.note.At.UTC().Format(time.RFC3339))
		}
	}
	contextQuestions(&b, c)
	contextLinks(&b, c)
	return b.String()
}

func contextQuestions(b *strings.Builder, c control.AssignmentContext) {
	if len(c.Questions) > 0 {
		b.WriteString("\nIts questions\n")
	}
	for _, q := range c.Questions {
		fmt.Fprintf(b, "   %d  to the %s%s: %s\n", q.ID, q.To, label(", ", q.Class), underFirst(q.Text))
		for i, choice := range q.Choices {
			recommended := ""
			if q.Recommended != nil && *q.Recommended == i {
				recommended = "  (recommended)"
			}
			fmt.Fprintf(b, "      - %s%s\n", summaryText(choice), recommended)
		}
		switch {
		case q.Answer == 0 && q.To == control.RecipientRequester && c.RequesterGone:
			b.WriteString("      open, and no requester is left to answer it: its session can ask it again with --operator\n")
		case q.Answer == 0:
			b.WriteString("      open\n")
		case q.Answered != "":
			fmt.Fprintf(b, "      %s answered in update %d: %s\n", q.By, q.Answer, underFirst(q.Answered))
			if q.Answers > 1 {
				fmt.Fprintf(b, "      of %d answers: engine updates %s\n", q.Answers, c.Assignment.ID)
			}
		default:
			fmt.Fprintf(b, "      answered in update %d\n", q.Answer)
		}
		cutAt(b, q.Cut, c.Assignment.ID, q.ID)
	}
	more(b, c.MoreQuestions, "engine updates "+c.Assignment.ID)
	if len(c.Messages) > 0 {
		b.WriteString("\nMessages to it, the latest first\n")
	}
	for _, m := range c.Messages {
		fmt.Fprintf(b, "   %d  %s: %s\n", m.ID, m.By, underFirst(m.Text))
		cutAt(b, m.Cut, c.Assignment.ID, m.ID)
	}
	more(b, c.MoreMessages, "engine updates "+c.Assignment.ID)
}

// underFirst is text with its lines under the first.
func underFirst(text string) string {
	return strings.ReplaceAll(strings.TrimSpace(markdownText(text)), "\n", "\n      ")
}

// cutAt says where the update of the session id that is cut is whole.
func cutAt(b *strings.Builder, cut bool, id string, update int) {
	if cut {
		fmt.Fprintf(b, "      (cut: engine updates %s --after %d has it whole)\n", id, update-1)
	}
}

// contextLinks are what an assignment refers to, and where its own history is.
func contextLinks(b *strings.Builder, c control.AssignmentContext) {
	id := c.Assignment.ID
	if len(c.Children) > 0 {
		b.WriteString("\nSessions it asked for\n")
	}
	for _, child := range c.Children {
		fmt.Fprintf(b, "   %s  %s  %s — %s\n", child.ID, child.State, child.Role, summaryText(child.Objective))
		if child.Reason != "" {
			fmt.Fprintf(b, "      %s\n", summaryText(child.Reason))
		}
		for _, q := range child.Asks {
			fmt.Fprintf(b, "      asks in %d: engine session show %s, then engine reply %d <text>\n", q, child.ID, q)
		}
	}
	more(b, c.MoreChildren, "engine session list "+id)
	if len(c.Files) > 0 {
		b.WriteString("\nFiles\n")
	}
	for _, f := range c.Files {
		fmt.Fprintf(b, "   %s  v%d%s\n", f.Name, f.Version, label("  ", summaryText(f.About)))
	}
	more(b, c.MoreFiles, "engine session file list "+id)
	if len(c.Work) > 0 || c.Initiative != nil {
		b.WriteString("\nFor\n")
	}
	for _, w := range c.Work {
		contextLink(b, w)
	}
	if in := c.Initiative; in != nil {
		contextLink(b, *in)
		fmt.Fprintf(b, "      its brief and documents: engine initiative load %s\n", in.ID)
	}
	fmt.Fprintf(b, "\nHistory: engine updates %s\n", id)
}

func contextLink(b *strings.Builder, w control.ContextLink) {
	if w.Kind == "" {
		fmt.Fprintf(b, "   %s\n", w.ID)
		return
	}
	fmt.Fprintf(b, "   %s  %s, %s — %s\n", w.ID, w.Kind, w.State, summaryText(w.Title))
}

func more(b *strings.Builder, cut bool, command string) {
	if cut {
		fmt.Fprintf(b, "   more: %s\n", command)
	}
}
