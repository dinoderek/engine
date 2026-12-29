package telegram

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

// The detail a long progress report drops, each with those before it.
const (
	progressNoResults = iota + 1 // tasks are named by their titles
	progressNoTasks              // tasks fold into their plans
	progressNoEvents             // the headlines stay
	progressNoPlans              // plans fold into their repositories
	progressNoSlots
)

// progressPage draws a progress report, its times in zone.
type progressPage struct {
	r    control.ProgressReport
	zone *time.Location
	drop int
}

func progressSections(r control.ProgressReport, dashboard string, zone *time.Location) []section {
	at := func(t time.Time) string { return t.UTC().Format(time.RFC3339) }
	pointer := shortened(progressPageLink(r, dashboard), "engine report progress --since "+at(r.From)+" --until "+at(r.To))
	return shorten(progressNoSlots, pointer, func(drop int) []section {
		p := progressPage{r: r, zone: zone, drop: drop}
		return slices.Concat(p.head(), p.delivered(), p.events(), p.counts(), p.slots())
	})
}

// clock is t as the report names it: with its day once the report covers more
// than one.
func (p progressPage) clock(t time.Time) string {
	if p.r.To.Sub(p.r.From) > 25*time.Hour {
		return t.In(p.zone).Format("2 Jan 15:04")
	}
	return t.In(p.zone).Format("15:04")
}

func (p progressPage) head() []section {
	t := p.r.Totals
	out := []section{{open: iconInfo + " <b>", text: "Last " + lasted(p.r.To.Sub(p.r.From)), close: "</b>"}, {text: " · to " + p.clock(p.r.To)}}
	if t.Finished == 0 {
		out = append(out, line("No tasks finished"))
	} else {
		where := fmt.Sprintf("%d on main", t.OnMain)
		if t.OnPlanBranch > 0 {
			where += fmt.Sprintf(", %d waiting in plan branches", t.OnPlanBranch)
		}
		if t.NoChange > 0 {
			where += fmt.Sprintf(", %d without a change", t.NoChange)
		}
		out = append(out, line(plural(t.Finished, "task")+" finished: "+where))
	}
	if done := joined(" and ", some(t.Plans, "plan"), some(t.OneShots, "one-shot")); done != "" {
		out = append(out, line(done+" completed"))
	}
	return out
}

// some is n of noun, or nothing.
func some(n int, noun string) string {
	if n == 0 {
		return ""
	}
	return plural(n, noun)
}

func (p progressPage) delivered() []section {
	if len(p.r.Delivered) == 0 {
		return nil
	}
	out := []section{heading("Delivered")}
	for _, repo := range p.r.Delivered {
		name := brief(cmp.Or(repo.Title, repo.Slug, repo.ID))
		if p.drop >= progressNoPlans {
			tasks := 0
			for _, w := range repo.Work {
				tasks += len(w.Tasks)
			}
			out = append(out, line(fmt.Sprintf("%s: %s of %s", name, plural(tasks, "task"), plural(len(repo.Work), "plan"))))
			continue
		}
		out = append(out, section{sep: "\n", open: "<i>", text: name, close: "</i>"})
		for _, g := range control.GroupPlans(repo.Work, control.ProgressWork.InInitiative) {
			indent := ""
			if g.Initiative != nil {
				out, indent = append(out, initiativeLine(g.Initiative)), planIndent
			}
			for _, w := range g.Plans {
				out = append(out, p.work(w, indent)...)
			}
		}
	}
	return out
}

func (p progressPage) work(w control.ProgressWork, indent string) []section {
	if w.OneShot && len(w.Tasks) == 1 {
		return []section{line(indent + "✓ " + p.task(w.Tasks[0]))}
	}
	text := indent + "✓ " + w.Name + " " + brief(w.Title)
	if w.Completed.IsZero() {
		text = fmt.Sprintf("%s… %s %s: %d of %d", indent, w.Name, brief(w.Title), w.Done, w.Total)
		if !w.OnMain {
			text += ", not on main yet"
		}
	}
	if p.drop >= progressNoTasks {
		return []section{line(text + " (" + plural(len(w.Tasks), "task") + ")")}
	}
	out := []section{line(text)}
	for _, t := range w.Tasks {
		out = append(out, line(indent+"    ✓ "+p.task(t)))
	}
	return out
}

// task names a task by what it delivered, or its title.
func (p progressPage) task(t control.ProgressTask) string {
	what := cmp.Or(t.Result, t.Title)
	if p.drop >= progressNoResults {
		what = clip(oneLine(t.Title), lineRunes/2)
	}
	text := t.Name + " " + brief(what)
	if t.Earlier {
		text += " (finished earlier)"
	}
	return text
}

func (p progressPage) events() []section {
	var out []section
	folded := 0
	for _, e := range p.r.Events {
		if p.drop >= progressNoEvents && !e.Headline {
			folded++
			continue
		}
		when := p.clock(e.At)
		if e.Earlier {
			when = "Earlier"
		}
		out = append(out, line(when+" "+p.event(e)))
		if u := e.Upgrade; u != nil && len(u.Titles) > 0 && p.drop < progressNoResults {
			out = append(out, line("    "+upgraded(*u)))
		}
	}
	if folded > 0 {
		out = append(out, line(plural(folded, "other event")))
	}
	if len(out) == 0 {
		return nil
	}
	return append([]section{heading("Events")}, out...)
}

// upgradeTitles is the most of an upgrade's changes a report names.
const upgradeTitles = 3

func upgraded(u control.UpgradeRun) string {
	shown := u.Titles[:min(len(u.Titles), upgradeTitles)]
	var titles []string
	for _, title := range shown {
		titles = append(titles, brief(title))
	}
	if more := u.Changes - len(shown); more > 0 {
		titles = append(titles, fmt.Sprintf("and %d more", more))
	}
	return strings.Join(titles, "; ")
}

// event is what e says, in one line.
func (p progressPage) event(e control.ProgressEvent) string {
	about := strings.TrimSpace(e.Name + " " + brief(e.Title))
	on := ""
	if where := cmp.Or(e.Name, e.Host); where != "" {
		on = " on " + where
	}
	switch e.Kind {
	case control.ProgressUpgrade:
		return upgradeEvent(e)
	case control.ProgressServerDown:
		return "Server down" + p.length(e)
	case control.ProgressPlanStarted:
		return "Started " + about
	case control.ProgressTaskFailed:
		return "Failed " + joined(": ", about, brief(e.Text))
	case control.ProgressQuestion:
		return "Asked" + on + ": " + brief(e.Question) + " " + answer(e)
	case control.ProgressDecision:
		return "Decided for you" + on + ": " + brief(e.Question) + " " + brief(e.Text)
	case control.ProgressUnreachable:
		return e.Host + " unreachable" + p.length(e)
	case control.ProgressPaused:
		return e.Host + " paused" + p.length(e)
	case control.ProgressLimit:
		return e.Harness + " at its usage limit on " + e.Host + p.length(e)
	case control.ProgressDied:
		return "Session died on " + joined(", ", e.Host, brief(e.Text)) + ": " + about
	case control.ProgressMoved:
		return "Session moved off " + e.Host + ": " + about
	}
	return strings.TrimSpace(e.Kind + " " + about)
}

func upgradeEvent(e control.ProgressEvent) string {
	text := "Engine upgraded"
	switch {
	case e.Open:
		text = "Engine upgrade still running at the end"
	case e.End.IsZero():
		text = "Engine upgrade started, its end not recorded"
	}
	changes, down := "", ""
	if e.Upgrade != nil {
		changes = some(e.Upgrade.Changes, "change")
	}
	if e.Down > 0 {
		down = "server down " + lasted(time.Duration(e.Down)*time.Second)
	}
	return joined(", ", text, changes, down)
}

// answer is how question e ended.
func answer(e control.ProgressEvent) string {
	switch {
	case e.Open:
		return "Not answered"
	case e.Unanswered:
		return "Closed unanswered after " + lasted(e.End.Sub(e.At))
	}
	return "Answered after " + lasted(e.End.Sub(e.At))
}

// length is how long e lasted, or had by the period's end.
func (p progressPage) length(e control.ProgressEvent) string {
	if e.Open {
		return " for " + lasted(p.r.To.Sub(e.At)) + " and still"
	}
	return " for " + lasted(e.End.Sub(e.At))
}

func (p progressPage) counts() []section {
	c := p.r.Counts
	recoveries, retries := some(c.Recoveries, "automatic recovery"), ""
	if c.Recoveries > 1 {
		recoveries = fmt.Sprintf("%d automatic recoveries", c.Recoveries)
	}
	if c.Retries == 1 {
		retries = "1 merge queue retry"
	} else if c.Retries > 1 {
		retries = fmt.Sprintf("%d merge queue retries", c.Retries)
	}
	also := joined(", ", some(c.Reviews, "review round"), some(c.Gates, "gate run"), recoveries, retries)
	if also == "" {
		return nil
	}
	return []section{{sep: "\n\n", text: "Also " + also}}
}
