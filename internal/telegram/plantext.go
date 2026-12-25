package telegram

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

// plan is a plan as its messages show it, less its cancelled tasks unless it
// was cancelled itself.
type plan struct {
	id, name, title, state string
	oneShot, coordinated   bool
	tasks                  []task
}

// task is one task of a plan. host is where its session runs, if it does.
type task struct {
	id, name, title, state, host, result string
	started                              bool
	finished                             time.Time
}

// readPlan is plan it and its tasks as they stand.
func readPlan(tx *control.Tx, it control.Item) plan {
	repo, _ := tx.Item(it.Repo)
	p := plan{id: it.ID, name: control.WorkName(repo, it), title: oneLine(it.Title), state: it.State, oneShot: it.OneShot, coordinated: it.Coordinating}
	for _, t := range tx.ItemsOfPlan(it.ID) {
		if t.State == control.StateCancelled && it.State != control.StateCancelled {
			continue
		}
		at, _ := tx.Attempt(t.Attempt)
		row := task{id: t.ID, name: control.WorkName(repo, t), title: oneLine(t.Title), state: t.State, result: oneLine(t.Result), started: t.State != "todo" && t.Attempt != ""}
		if at.State != "ended" {
			row.host = at.Host
		}
		p.tasks = append(p.tasks, row)
	}
	return p
}

func oneLine(text string) string { return strings.Join(strings.Fields(text), " ") }

// single is whether p is a one-shot, told as its only task.
func (p plan) single() bool { return p.oneShot && len(p.tasks) == 1 }

// order puts the finished tasks first, in the order finished lists them.
func (p *plan) order(finished []string) {
	rank := func(t task) int {
		if i := slices.Index(finished, t.id); i >= 0 {
			return i
		}
		return len(finished)
	}
	slices.SortStableFunc(p.tasks, func(a, b task) int { return rank(a) - rank(b) })
}

// titleRunes is the most of a task's title a plan's message shows.
const titleRunes = 80

// planLines is how many finished tasks a completion shows before it folds
// the rest.
const planLines = 12

// states says, after a task's host, what a started task that is not at work
// does.
var states = map[string]string{"in-review": "in review", "needs-human": "waits for you", "failed": "failed"}

// where is a started task's host and state, each after a dot.
func (t task) where() string {
	out := ""
	for _, s := range []string{t.host, states[t.state]} {
		if s != "" {
			out += " · " + s
		}
	}
	return out
}

// text is the plan's message as it stands: what it shows while it runs, and
// once it is done its completion.
func (p plan) text(dashboard string) string {
	var done, running []section
	left := 0
	for _, t := range p.tasks {
		line := section{sep: "\n", text: t.name + " " + clip(t.title, titleRunes)}
		if p.single() { // the header names it
			line.text = ""
		}
		switch t.state {
		case "done":
			line.open = "✓ "
			switch {
			case p.single():
				line.text = cmp.Or(t.result, "Finished")
			case t.result != "":
				line.text += ": " + t.result
			}
			done = append(done, line)
		case control.StateCancelled:
		case "todo":
			left++
		default:
			line.open = "● "
			line.text = cmp.Or(strings.TrimPrefix(line.text+t.where(), " · "), "Running")
			running = append(running, line)
		}
	}
	if left > 0 {
		running = append(running, section{sep: "\n", text: fmt.Sprintf("%d left to start", left)})
	}
	return p.fitted(p.head(len(done)), done, running, dashboard)
}

// head is the message's header: what state the plan is in and how far it is.
func (p plan) head(done int) section {
	name, kind := p.name, "Plan"
	if p.single() {
		name, kind = p.tasks[0].name, "One-shot"
	}
	icon, state := iconRunning, ""
	switch {
	case p.state == "done":
		icon, state = iconDone, " complete"
	case p.state == control.StateCancelled:
		icon, state = iconStopped, " cancelled"
	case !p.coordinated:
		state = " stopped"
	}
	h := head{label: kind + " " + name + state, title: p.title}
	switch {
	case p.single():
	case p.state == "done":
		h.tail = []string{plural(len(p.tasks), "task")}
	case len(p.tasks) > 0:
		h.tail = []string{fmt.Sprintf("%d of %s finished", done, plural(len(p.tasks), "task"))}
	}
	return h.section(icon)
}

// fitted joins a plan's sections within MessageLimit: the oldest finished
// tasks are dropped first, and counted. A completion folds its finished
// tasks past planLines.
func (p plan) fitted(head section, done, rest []section, dashboard string) string {
	room := MessageLimit - visible(head)
	if dashboard != "" {
		room -= units("\n\n" + dashboard)
	}
	for _, s := range slices.Concat(done, rest) {
		room -= visible(s)
	}
	if p.state == "done" {
		room -= units("\n") // the fold's own
	}
	dropped := 0
	if room < 0 {
		room -= visible(earlier(len(done)))
	}
	for ; room < 0 && dropped < len(done); dropped++ {
		room += visible(done[dropped])
	}
	body := []section{head}
	if dropped > 0 {
		body = append(body, earlier(dropped))
	}
	done = done[dropped:]
	if p.state == "done" && len(done) > planLines {
		var more []string
		for _, s := range done[planLines:] {
			more = append(more, s.open+s.text)
		}
		rest = folded(strings.Join(more, "\n"))
		done = done[:planLines]
	}
	return whole(slices.Concat(body, done, rest), control.Update{Item: p.id}, dashboard)
}

// earlier stands for n finished tasks the message has no room for.
func earlier(n int) section {
	return section{sep: "\n", text: plural(n, "earlier finished task")}
}

// startText and finishText are the messages on one task's start and finish.
func (t task) startText(dashboard string) string {
	h := head{label: "Started", who: t.name, title: t.title}
	if t.host != "" {
		h.tail = []string{t.host}
	}
	return whole([]section{h.section(iconRunning)}, control.Update{Item: t.id}, dashboard)
}

func (t task) finishText(dashboard string) string {
	body := []section{head{label: "Finished", who: t.name, title: t.title}.section(iconDone)}
	if t.result != "" {
		body = append(body, section{sep: "\n", text: t.result})
	}
	return whole(body, control.Update{Item: t.id}, dashboard)
}
