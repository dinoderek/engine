package telegram

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

// digestHour is when the daily digest of decisions goes out, in the server
// host's time zone.
const digestHour = 9

// deciders says who took a decision, by its author.
var deciders = map[string]string{
	control.DeciderRecommendation: "the asker’s recommendation",
	control.DeciderAgent:          "the agent decider",
	"operator-assistant":          "your assistant",
}

// decisionDigest sends, once a day at digestHour or at the first pass after
// it, the decisions taken since the last digest; the first covers one day.
// With none, or only overturned ones, it sends nothing that day.
//
// The day is taken before the send, so a restart never sends it twice. Only
// a send known to have failed gives it back, for the next pass to retry; one
// whose outcome is unknown is never repeated, and the next digest says so.
func (l *Loop) decisionDigest(ctx context.Context, now time.Time) error {
	day := now.Format(time.DateOnly)
	if now.Hour() < digestHour {
		return nil
	}
	last, err := l.Service.Store.DecisionDigest()
	if err != nil || day <= last.Day {
		return err
	}
	taken, newest, err := l.decisionsAfter(last, now)
	if err != nil {
		return err
	}
	next := control.DecisionDigest{Day: day, Cursor: newest, Unconfirmed: last.Unconfirmed}
	if len(taken) == 0 {
		return l.Service.Store.SaveDecisionDigest(next)
	}
	next.Unconfirmed = true
	if err = l.Service.Store.SaveDecisionDigest(next); err != nil {
		return err
	}
	_, err = l.send(ctx, decisionMessage(taken, l.Dashboard, last.Unconfirmed), keyboard{Rows: [][]button{}}, true)
	// A 5xx may come from in front of Telegram, after it took the message.
	var refused *apiError
	if errors.As(err, &refused) && refused.Code < 500 || errors.Is(err, errUnreached) {
		return errors.Join(err, l.Service.Store.SaveDecisionDigest(last))
	}
	if err != nil {
		return err
	}
	next.Unconfirmed = false
	return l.Service.Store.SaveDecisionDigest(next)
}

// decisionsAfter are the standing decisions since the last digest, newest
// first, and the newest of all. Review rulings, which their tasks already
// sent, are not among them.
func (l *Loop) decisionsAfter(last control.DecisionDigest, now time.Time) ([]control.Decision, int, error) {
	r := control.Request{Op: "decisions"}
	var since time.Time
	if last.Day == "" {
		since = now.AddDate(0, 0, -1)
	}
	var out []control.Decision
	newest := last.Cursor
	for {
		page, err := l.Service.Execute(operator, r)
		if err != nil {
			return nil, 0, err
		}
		for _, d := range page.Decisions {
			newest = max(newest, d.ID)
			if d.ID <= last.Cursor || d.At.Before(since) {
				return out, newest, nil
			}
			if d.Kind == "decision" && d.Overturn == nil {
				out = append(out, d)
			}
		}
		if page.DecisionBefore == 0 {
			return out, newest, nil
		}
		r.Before = page.DecisionBefore
	}
}

// decisionMessage is the digest of taken: each decision's number, item,
// question, choice, decider and cost to undo, as many as fit, then how many
// are left out and how to overturn one.
func decisionMessage(taken []control.Decision, dashboard string, unconfirmed bool) string {
	title := "1 decision taken for you"
	if len(taken) != 1 {
		title = fmt.Sprintf("%d decisions taken for you", len(taken))
	}
	sections := []section{{open: iconInfo + " <b>", text: title, close: "</b>"}}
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
	used := visible(more(len(taken)))
	for _, s := range append(end, sections...) {
		used += visible(s)
	}
	for i, d := range taken {
		entry := decisionEntry(d)
		for _, s := range entry {
			used += visible(s)
		}
		if used > MessageLimit {
			sections = append(sections, more(len(taken)-i))
			break
		}
		sections = append(sections, entry...)
	}
	return join(append(sections, end...))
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
