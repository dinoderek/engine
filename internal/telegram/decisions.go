package telegram

import (
	"cmp"
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

// deciders says who took a decision, by its author.
var deciders = map[string]string{
	control.DeciderRecommendation: "the asker’s recommendation",
	control.DeciderAgent:          "the agent decider",
	"operator-assistant":          "your assistant",
}

// decisionDigest sends the decisions taken since the last digest in a message
// of their own, once they are owed and no progress report took them in. With none, or only overturned ones, it sends
// nothing that day.
func (l *Loop) decisionDigest(ctx context.Context, was control.ReportState, now time.Time) error {
	day, owed := digestOwed(was, now)
	if !owed {
		return nil
	}
	taken, newest, err := l.decisionsAfter(was.Digest)
	if err != nil {
		return err
	}
	sending := was
	sending.Digest = control.DecisionDigest{Day: day, Cursor: newest, Unconfirmed: was.Digest.Unconfirmed}
	if len(taken) == 0 {
		return l.saveReports(ctx, sending)
	}
	text, _ := decisionSections(taken, l.Dashboard, was.Digest.Unconfirmed)
	o := outgoing{was: was, sending: sending, sent: sending, text: join(text), keys: noKeys}
	o.sending.Digest.Unconfirmed, o.sent.Digest.Unconfirmed = true, false
	_, err = l.once(ctx, o)
	return err
}

// firstDigest is where the digests start, when none was ever taken: today's is
// owed, and covers what was decided in the day before now, and since.
func (l *Loop) firstDigest(now time.Time) (control.DecisionDigest, error) {
	since := now.AddDate(0, 0, -1)
	digest := control.DecisionDigest{Day: since.Format(time.DateOnly)}
	err := l.eachDecision(func(d control.Decision) bool {
		if d.At.Before(since) {
			digest.Cursor = d.ID
		}
		return digest.Cursor == 0
	})
	return digest, err
}

// decisionsAfter are the standing decisions since the last digest, newest
// first, and the newest of all. Review rulings, which their tasks already
// sent, are not among them.
func (l *Loop) decisionsAfter(last control.DecisionDigest) (out []control.Decision, newest int, err error) {
	newest = last.Cursor
	err = l.eachDecision(func(d control.Decision) bool {
		if d.ID <= last.Cursor {
			return false
		}
		newest = max(newest, d.ID)
		if d.Kind == "decision" && d.Overturn == nil {
			out = append(out, d)
		}
		return true
	})
	return out, newest, err
}

// eachDecision calls more with each decision, newest first, while it returns
// true.
func (l *Loop) eachDecision(more func(control.Decision) bool) error {
	r := control.Request{Op: "decisions"}
	for {
		page, err := l.Service.Execute(operator, r)
		if err != nil {
			return err
		}
		for _, d := range page.Decisions {
			if !more(d) {
				return nil
			}
		}
		if page.DecisionBefore == 0 {
			return nil
		}
		r.Before = page.DecisionBefore
	}
}

// decisionSections is the digest of taken: each decision's number, item,
// question, choice, decider and cost to undo, as many as fit in one message,
// then how many are left out and how to overturn one. whole is whether none is.
func decisionSections(taken []control.Decision, dashboard string, unconfirmed bool) (sections []section, whole bool) {
	title := "1 decision taken for you"
	if len(taken) != 1 {
		title = fmt.Sprintf("%d decisions taken for you", len(taken))
	}
	sections = []section{{open: iconInfo + " <b>", text: title, close: "</b>"}}
	where := ""
	if dashboard != "" {
		where = ", or on the dashboard: " + dashboard
	}
	end := []section{{sep: "\n\n", text: "To overturn one: `engine overturn <number> \"<new decision>\"`" + where}}
	if unconfirmed {
		end = append(end, section{sep: "\n\n", text: "An earlier digest may not have arrived. `engine decisions` lists every decision."})
	}
	more := func(n int) section {
		return section{sep: "\n\n", text: fmt.Sprintf("%d more: `engine decisions` lists them.", n)}
	}
	used, whole := visible(more(len(taken)))+size(end)+size(sections), true
	for i, d := range taken {
		entry := decisionEntry(d)
		used += size(entry)
		if used > MessageLimit {
			sections, whole = append(sections, more(len(taken)-i)), false
			break
		}
		sections = append(sections, entry...)
	}
	return append(sections, end...), whole
}

// decisionEntry is one decision of the digest, each text on one line and cut
// to entryRunes.
func decisionEntry(d control.Decision) []section {
	const entryRunes = 240
	line := func(text string) string { return clip(strings.Join(strings.Fields(text), " "), entryRunes) }
	question := ""
	if d.Question != nil {
		question = cmp.Or(d.Question.Lead, d.Question.Body)
	}
	who := deciders[d.Author]
	if who == "" {
		who = d.Author
	}
	about := cmp.Or(d.Task, d.Item)
	if s := d.Snapshot; s != nil && d.Task == "" {
		about = strings.TrimSpace(cmp.Or(s.DisplayName, s.Name, s.ID) + " " + s.Title)
	}
	return []section{
		{sep: "\n\n", open: "<b>", text: fmt.Sprintf("%d · %s", d.ID, line(about)), close: "</b>"},
		{sep: "\n", text: line(question)},
		{sep: "\n", open: "<b>Decided:</b> ", text: line(d.Body) + " (" + who + ")"},
		{sep: "\n", open: "<b>To undo:</b> ", text: line(cmp.Or(d.Undo, "not stated"))},
	}
}

// unseen are the decisions the operator was not sent, while no digest goes out:
// a report they ask for tells them. It is empty with routine messages on.
type unseen struct {
	taken []control.Decision
	last  control.DecisionDigest
	// newest is the last decision once taken are told.
	newest int
}

func (l *Loop) unseenDecisions(ctx context.Context, now time.Time) (unseen, error) {
	var out unseen
	routine := false
	err := l.Service.Store.Read(ctx, func(tx *control.Tx) error {
		out.last, routine = tx.ReportState().Digest, tx.ReportSettings().Routine()
		return nil
	})
	if err != nil || routine {
		return unseen{}, err
	}
	if out.last.Day == "" {
		if out.last, err = l.firstDigest(now); err != nil {
			return unseen{}, err
		}
	}
	out.taken, out.newest, err = l.decisionsAfter(out.last)
	return out, err
}

// line says in a status how many wait, or is empty.
func (u unseen) line() []section {
	if len(u.taken) == 0 {
		return nil
	}
	return []section{{sep: "\n\n", text: plural(len(u.taken), "decision") + " taken for you: /" + askProgress + " lists what you have not seen"}}
}

// seen records that u's decisions reached the operator.
func (l *Loop) seenDecisions(ctx context.Context, u unseen) error {
	if len(u.taken) == 0 {
		return nil
	}
	return l.Service.Store.Write(ctx, func(tx *control.Tx) error {
		s := tx.ReportState()
		s.Digest = control.DecisionDigest{Day: u.last.Day, Cursor: u.newest}
		tx.SaveReportState(s)
		return nil
	})
}
