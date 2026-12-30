package telegram

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

// The detail a long status report drops, each with those before it.
const (
	statusNoSteps    = iota + 1 // what each session is doing
	statusNoSessions            // sessions fold into their plans
	statusNames                 // stuck and next work, down to its names
	statusNoPlans               // plans fold into their count
	statusNoSlots
)

type statusReport struct {
	control.StatusReport
	queue string
}

// statusPage draws a status report. Without ages it leaves out what changes
// by itself as time passes.
type statusPage struct {
	r     statusReport
	stamp string
	ages  bool
	drop  int
}

// statusMessage is r as the operator asked for it, its time in zone.
func statusMessage(r statusReport, dashboard string, zone *time.Location) string {
	return statusText(r, dashboard, r.At.In(zone).Format("15:04"), true)
}

func statusText(r statusReport, dashboard, stamp string, ages bool) string {
	return join(shorten(statusNoSlots, shortened(page(dashboard, "now"), "engine report status"), func(drop int) []section {
		p := statusPage{r: r, stamp: stamp, ages: ages, drop: drop}
		return slices.Concat(p.head(), p.stuck(), p.waiting(), p.running(), p.next(), p.slots())
	}))
}

func (p statusPage) age(since time.Time) string {
	if !p.ages {
		return ""
	}
	return lasted(max(0, p.r.At.Sub(since)))
}

func (p statusPage) head() []section {
	title := section{open: iconInfo + " <b>Status</b>"}
	if p.stamp != "" {
		title.text = " · " + p.stamp
	}
	usable := ""
	if len(p.r.Next) > 0 {
		usable = plural(p.r.Next[0].Usable, "slot") + " the next task can use"
	}
	waiting := ""
	if n := len(p.r.Waiting); n > 0 {
		waiting = fmt.Sprintf("%d waiting for you", n)
	}
	head := []section{title, line(dotted(plural(p.r.Sessions, "session")+" running", usable, fmt.Sprintf("%d stuck", len(p.r.Stuck)), waiting))}
	if p.r.queue != "" {
		head = append(head, line(p.r.queue))
	}
	return head
}

func (p statusPage) stuck() []section {
	if len(p.r.Stuck) == 0 {
		return nil
	}
	out := []section{heading("Stuck")}
	var names []string
	for _, s := range p.r.Stuck {
		name := cmp.Or(s.Name, s.Item)
		names = append(names, name)
		out = append(out, line("⚠️ "+dotted(name+" "+brief(s.Title), brief(s.Text), p.age(s.Since))))
	}
	if p.drop >= statusNames {
		return []section{out[0], line(brief(strings.Join(names, ", ")))}
	}
	return out
}

// waiting are the rounds that wait for the operator, which are not stuck.
func (p statusPage) waiting() []section {
	if len(p.r.Waiting) == 0 {
		return nil
	}
	out := []section{heading("Waiting for you")}
	var names []string
	for _, r := range p.r.Waiting {
		names = append(names, r.Initiative.Name)
		out = append(out, line(dotted(r.Initiative.Name+" "+brief(r.Initiative.Title), brief(r.Text), p.age(r.Since))))
	}
	if p.drop >= statusNames {
		return []section{out[0], line(brief(strings.Join(slices.Compact(names), ", ")))}
	}
	return out
}

// initiativeLine heads the plans of one initiative, which are indented.
func initiativeLine(in *control.InitiativeRef) section {
	return section{sep: "\n", open: "<i>", text: "Initiative " + in.Name + " · " + brief(in.Title), close: "</i>"}
}

const planIndent = "    "

func (p statusPage) running() []section {
	if len(p.r.Running) == 0 {
		return nil
	}
	if p.drop >= statusNoPlans {
		return []section{line(plural(len(p.r.Running), "plan") + " and one-shots at work")}
	}
	out := []section{heading("Running")}
	for _, g := range control.GroupPlans(p.r.Running, control.SummaryPlan.InInitiative) {
		indent := ""
		if g.Initiative != nil {
			out, indent = append(out, initiativeLine(g.Initiative)), planIndent
		}
		for _, plan := range g.Plans {
			out = append(out, p.plan(plan, indent)...)
		}
	}
	return out
}

func (p statusPage) plan(plan control.SummaryPlan, indent string) []section {
	text := fmt.Sprintf(" %d of %d", plan.Done, plan.Total)
	if plan.Integrated > 0 {
		text += fmt.Sprintf(" (%d on the plan branch only)", plan.Integrated)
	}
	if p.drop >= statusNoSessions {
		text += " · " + plural(len(plan.Sessions), "session")
	}
	out := []section{{sep: "\n", open: indent + "<b>", text: cmp.Or(plan.Name, plan.ID), close: "</b>"}, {text: text + " · " + brief(plan.Title)}}
	if p.drop >= statusNoSessions {
		return out
	}
	for _, s := range plan.Sessions {
		out = append(out, line(indent+"● "+dotted(cmp.Or(s.Name, s.ID), s.Host, p.age(s.Started), s.Observed, p.doing(s))))
	}
	return out
}

// doing is a session's step with its age, or its task's title with none.
func (p statusPage) doing(s control.SummarySession) string {
	switch {
	case p.drop >= statusNoSteps:
		return ""
	case s.Step == nil:
		return brief(s.Title)
	case !p.ages:
		return brief(s.Step.Summary)
	}
	return brief(s.Step.Summary) + " (" + p.age(s.Step.At) + " ago)"
}

func (p statusPage) next() []section {
	if len(p.r.Next) == 0 {
		return nil
	}
	if p.drop >= statusNames {
		return []section{line(plural(len(p.r.Next)+p.r.More, "task") + " ready to start")}
	}
	out := []section{heading("Next")}
	for i, n := range p.r.Next {
		out = append(out, line(fmt.Sprintf("%d. %s %s", i+1, n.ID, dotted(brief(n.Title), brief(n.Reason)))))
	}
	if p.r.More > 0 {
		out = append(out, line(fmt.Sprintf("and %d more", p.r.More)))
	}
	return out
}

func (p statusPage) slots() []section {
	if p.drop >= statusNoSlots {
		return nil
	}
	if p.r.HostsAt.IsZero() {
		return []section{heading("Slots in use"), line("The hosts are not read yet")}
	}
	var names, rows []string
	for _, h := range p.r.Hosts {
		names = append(names, clip(h.Name, hostRunes))
	}
	var notes []section
	for i, h := range p.r.Hosts {
		busy := "unreachable"
		if h.Unreachable == "" {
			busy = fmt.Sprintf("%-5s  heavy %d/%d", fmt.Sprintf("%d/%d", h.Slots-h.FreeSlots, h.Slots), h.HeavyBusy, h.HeavySlots)
		}
		rows = append(rows, fmt.Sprintf("%-*s  %s", widest(names), names[i], busy))
		if note := hostNote(h); note != "" {
			notes = append(notes, line(h.Name+": "+note))
		}
	}
	out := slices.Concat([]section{heading("Slots in use")}, preformatted(rows), notes)
	// While they are read, on every pass, their age says nothing.
	if old := p.r.At.Sub(p.r.HostsAt); old >= 5*time.Minute {
		out = append(out, line(joined(" ", "The hosts were last read", p.age(p.r.HostsAt), "ago")))
	}
	return out
}

// hostNote is what a host's row does not say: what its free slots take, what
// keeps it from work, its sessions by harness, and its usage.
func hostNote(h control.StatusHost) string {
	if h.Unreachable != "" {
		return brief(h.Unreachable)
	}
	var out []string
	say := func(when bool, text string) {
		if when {
			out = append(out, brief(text))
		}
	}
	say(h.Paused && !h.PauseSubscriptionsOnly, "paused")
	say(h.PauseSubscriptionsOnly, "subscriptions paused")
	say(h.Upgrade != nil, "held by an upgrade")
	if h.Quiet != nil {
		say(true, h.Quiet.Text())
	}
	say(h.Unready != "", h.Unready)
	say(h.RunsError != "", "its sessions cannot be read")
	if h.FreeSlots > 0 && !h.Paused && h.Upgrade == nil && h.Quiet == nil && h.Unready == "" && !h.Broken {
		free := fmt.Sprintf("%d free", h.FreeSlots)
		if h.FreeHeavySlots == 0 {
			free += ", light work only"
		}
		out = append(out, free)
	}
	for _, name := range slices.Sorted(maps.Keys(h.Unlaunchable)) {
		say(true, "cannot launch "+name)
	}
	for _, name := range slices.Sorted(maps.Keys(h.Sessions)) {
		say(true, fmt.Sprintf("%s × %d", name, h.Sessions[name]))
	}
	say(len(h.SignedOut) > 0, "signed out: "+strings.Join(h.SignedOut, ", "))
	say(len(h.Limited) > 0, "at a usage limit: "+strings.Join(h.Limited, ", "))
	for _, q := range h.Quota {
		say(true, joined(" ", q.Harness, q.Length(), fmt.Sprintf("%.0f%%", q.Used)))
	}
	return dotted(out...)
}
