package controlcmd

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/dinoderek/engine/internal/control"
)

const (
	// slotWidth is how many characters a slot's row is drawn in.
	slotWidth = 60
	// keyRow is how many symbols the key names on a line.
	keyRow = 4
	// longDelivery is the most tasks the delivered list shows one by one: past
	// it, a finished plan's fold into their count.
	longDelivery = 40
	// upgradeTitles is the most of an upgrade's changes the text names.
	upgradeTitles = 5
)

// progressText is r as text, its times in zone.
func progressText(r control.ProgressReport, zone *time.Location) string {
	p := progressPage{r: r, zone: zone}
	from, to := r.From.In(zone), r.To.In(zone)
	const long = "Mon 2 Jan 15:04 MST"
	p.line("%s · %s to %s", period(to.Sub(from)), from.Format(long), to.Format(long))
	p.totals()
	p.delivered()
	p.events()
	p.counts()
	p.slots()
	return p.b.String()
}

type progressPage struct {
	b    strings.Builder
	r    control.ProgressReport
	zone *time.Location
}

func (p *progressPage) line(format string, args ...any) {
	p.b.WriteString(strings.TrimRight(fmt.Sprintf(format, args...), " ") + "\n")
}

func (p *progressPage) at(t time.Time) string { return t.In(p.zone).Format("Mon 2 Jan 15:04") }

func (p *progressPage) totals() {
	t := p.r.Totals
	if t.Finished == 0 {
		p.line("No tasks finished")
	} else {
		where := fmt.Sprintf("%d on main", t.OnMain)
		if t.OnPlanBranch > 0 {
			where += fmt.Sprintf(", %d waiting in plan branches", t.OnPlanBranch)
		}
		if t.NoChange > 0 {
			where += fmt.Sprintf(", %d without a change", t.NoChange)
		}
		p.line("%s finished: %s", number(t.Finished, "task"), where)
	}
	var done []string
	for _, d := range []struct {
		n    int
		what string
	}{{t.Plans, "plan"}, {t.OneShots, "one-shot"}} {
		if d.n > 0 {
			done = append(done, number(d.n, d.what))
		}
	}
	if len(done) > 0 {
		p.line("%s completed", strings.Join(done, " and "))
	}
}

func (p *progressPage) delivered() {
	tasks := 0
	for _, repo := range p.r.Delivered {
		for _, w := range repo.Work {
			tasks += len(w.Tasks)
		}
	}
	if len(p.r.Delivered) > 0 {
		p.line("\nDELIVERED")
	}
	for _, repo := range p.r.Delivered {
		p.line("%s", summaryText(cmp.Or(repo.Title, repo.Slug, repo.ID)))
		for _, g := range control.GroupPlans(repo.Work, control.ProgressWork.InInitiative) {
			indent := ""
			if g.Initiative != nil {
				p.line("  %s", initiativeHeading(g.Initiative))
				indent = "  "
			}
			for _, w := range g.Plans {
				p.work(w, tasks > longDelivery, indent)
			}
		}
	}
}

func (p *progressPage) work(w control.ProgressWork, long bool, indent string) {
	done := !w.Completed.IsZero()
	if w.OneShot && len(w.Tasks) == 1 {
		p.line("%s  ✓ %s", indent, taskLine(w.Tasks[0]))
		return
	}
	mark, note := "✓", ""
	switch {
	case !done:
		mark, note = "…", fmt.Sprintf(": %d of %d done", w.Done, w.Total)
		if !w.OnMain {
			note += ", not on main yet"
		}
	case long:
		note = " (" + number(len(w.Tasks), "task") + ")"
	}
	p.line("%s  %s %s  %s%s", indent, mark, w.Name, summaryText(w.Title), note)
	if done && long {
		return
	}
	for _, t := range w.Tasks {
		p.line("%s      ✓ %s", indent, taskLine(t))
	}
}

// taskLine names a task by what it delivered, or its title.
func taskLine(t control.ProgressTask) string {
	line := t.Name + "  " + summaryText(cmp.Or(t.Result, t.Title))
	if t.Earlier {
		line += " (finished earlier)"
	}
	return line
}

func (p *progressPage) events() {
	if len(p.r.Events) > 0 {
		p.line("\nEVENTS")
	}
	for _, e := range p.r.Events {
		text := p.event(e)
		if e.Earlier {
			text += ", since before this period"
		}
		p.line("  %-16s  %s", p.at(e.At), text)
		if u := e.Upgrade; u != nil {
			shown := u.Titles[:min(len(u.Titles), upgradeTitles)]
			for _, title := range shown {
				p.line("  %-16s    %s", "", summaryText(title))
			}
			if more := u.Changes - len(shown); more > 0 && len(shown) > 0 {
				p.line("  %-16s    and %d more", "", more)
			}
		}
	}
}

// event is what e says, in one line.
func (p *progressPage) event(e control.ProgressEvent) string {
	about := strings.TrimSpace(e.Name + " " + summaryText(e.Title))
	switch e.Kind {
	case control.ProgressUpgrade:
		text := "Engine upgraded"
		switch {
		case e.Open:
			text = "Engine upgrade still running at the end"
		case e.End.IsZero():
			text = "Engine upgrade started, its end not recorded"
		}
		if e.Upgrade != nil && e.Upgrade.Changes > 0 {
			text += ", " + number(e.Upgrade.Changes, "change")
		}
		if e.Down > 0 {
			text += ", server down " + lasted(time.Duration(e.Down)*time.Second)
		}
		return text
	case control.ProgressServerDown:
		return "Server down" + p.length(e)
	case control.ProgressPlanStarted:
		return "Started " + about
	case control.ProgressTaskFailed:
		return "Failed " + about + prefixed(": ", summaryText(e.Text))
	case control.ProgressQuestion:
		text := "Asked" + prefixed(" on ", cmp.Or(e.Name, e.Host)) + ": " + summaryText(e.Question)
		if e.Open {
			return text + " Not answered"
		}
		if e.Unanswered {
			return text + " Closed unanswered after " + lasted(e.End.Sub(e.At))
		}
		return text + " Answered after " + lasted(e.End.Sub(e.At))
	case control.ProgressDecision:
		return "Decided for you" + prefixed(" on ", e.Name) + ": " + summaryText(e.Question) + " " + summaryText(e.Text)
	case control.ProgressUnreachable:
		return e.Host + " unreachable" + p.length(e)
	case control.ProgressPaused:
		return e.Host + " paused" + p.length(e)
	case control.ProgressLimit:
		return e.Harness + " at its usage limit on " + e.Host + p.length(e)
	case control.ProgressDied:
		return "Session died on " + e.Host + prefixed(", ", e.Text) + ": " + about
	case control.ProgressMoved:
		return "Session moved off " + e.Host + ": " + about
	}
	return e.Kind + prefixed(" ", about)
}

// length is how long e lasted, or had by the period's end.
func (p *progressPage) length(e control.ProgressEvent) string {
	if e.Open {
		return " for " + lasted(p.r.To.Sub(e.At)) + " and still"
	}
	return " for " + lasted(e.End.Sub(e.At))
}

func (p *progressPage) counts() {
	c := p.r.Counts
	var out []string
	for _, n := range []struct {
		n    int
		what string
	}{{c.Reviews, "review round"}, {c.Gates, "gate run"}, {c.Recoveries, "automatic recovery"}} {
		if n.n > 0 {
			out = append(out, number(n.n, n.what))
		}
	}
	if c.Retries > 0 {
		out = append(out, strings.Replace(number(c.Retries, "retry"), " ", " merge queue ", 1))
	}
	if len(out) > 0 {
		p.line("\nAlso %s", strings.Join(out, ", "))
	}
}

// symbol is how a slot's row draws one phase, and what its key calls it.
type symbol struct {
	draw rune
	name string
}

// The symbols of the rows, in the key's order. A character that is as much of
// two is the first of them.
var (
	symbols = []symbol{{'█', "working"}, {'R', "reviewing"}, {'G', "gates"}, {'C', "CI"}, {'?', "waiting for you"}, {'!', "usage limit"},
		{'▒', "waiting to merge, no slot"}, {'Q', "waiting for a turn"}, {'░', "idle"}, {'▂', "cleaning up"}, {'~', "nothing recorded"}, {'·', "empty"}}
	phaseSymbols = map[string]rune{control.PhaseWorking: '█', control.PhaseReviewing: 'R', control.PhaseGating: 'G', control.PhaseCI: 'C', control.PhaseOperator: '?',
		control.PhaseLimited: '!', control.PhaseQueued: 'Q', control.PhaseIdle: '░', control.PhaseCleanup: '▂', control.PhaseGap: '~'}
)

func (p *progressPage) slots() {
	if len(p.r.Hosts) == 0 {
		return
	}
	label := utf8.RuneCountInString("SLOTS")
	names := map[string][]string{}
	for _, h := range p.r.Hosts {
		for i, row := range h.Rows {
			name := fmt.Sprintf("%s %d", h.Host, i+1)
			if row.Extra {
				name = h.Host + " +"
			}
			names[h.Host] = append(names[h.Host], name)
			label = max(label, utf8.RuneCountInString(name))
		}
	}
	layout := "15:04"
	if p.r.To.Sub(p.r.From) > 25*time.Hour {
		layout = "2 Jan 15:04"
	}
	from, to := p.r.From.In(p.zone).Format(layout), p.r.To.In(p.zone).Format(layout)
	p.line("\n%-*s  %s %s %s", label, "SLOTS", from, strings.Repeat("─", slotWidth-2-len(from)-len(to)), to)
	used := map[rune]bool{}
	for _, h := range p.r.Hosts {
		for i, row := range h.Rows {
			drawn := p.row(row)
			for _, c := range drawn {
				used[c] = true
			}
			p.line("%-*s  %s", label, names[h.Host][i], drawn)
		}
	}
	var key []string
	for _, s := range symbols {
		if used[s.draw] {
			key = append(key, string(s.draw)+" "+s.name)
		}
	}
	for line := range slices.Chunk(key, keyRow) {
		p.line("%s", strings.Join(line, "   "))
	}
	p.empty()
}

// laneCells is how long each symbol fills each character of a slot's row.
type laneCells struct {
	from  time.Time
	share time.Duration
	cells [slotWidth]map[rune]time.Duration
}

// fill adds a stretch drawn as c.
func (l *laneCells) fill(from, to time.Time, c rune) {
	for i := max(0, int(from.Sub(l.from)/l.share)); i < slotWidth; i++ {
		start := l.from.Add(time.Duration(i) * l.share)
		if !start.Before(to) {
			return
		}
		end := start.Add(l.share)
		if from.After(start) {
			start = from
		}
		if to.Before(end) {
			end = to
		}
		if l.cells[i] == nil {
			l.cells[i] = map[rune]time.Duration{}
		}
		l.cells[i][c] += end.Sub(start)
	}
}

// drawn is each character as what filled most of its share.
func (l *laneCells) drawn() string {
	var out strings.Builder
	for _, cell := range l.cells {
		best := '·'
		for _, s := range symbols {
			if cell[s.draw] > cell[best] {
				best = s.draw
			}
		}
		out.WriteRune(best)
	}
	return out.String()
}

// row is row in slotWidth characters.
func (p *progressPage) row(row control.ProgressRow) string {
	l := laneCells{from: p.r.From, share: max(1, p.r.To.Sub(p.r.From)/slotWidth)}
	at := p.r.From
	for _, s := range row.Sessions {
		l.fill(at, s.From, '·')
		at = s.To
		for _, ph := range s.Phases {
			c := phaseSymbols[ph.Phase]
			if ph.Waiting {
				c = '▒'
			}
			l.fill(ph.From, ph.To, c)
		}
	}
	l.fill(at, p.r.To, '·')
	return l.drawn()
}

// emptyReasons word why a slot was empty, in the order the text lists them.
var emptyReasons = []struct{ code, text string }{
	{control.IdleNothingReady, "nothing ready"}, {control.IdleNoHeavySlot, "no heavy slot"}, {control.IdleUsageLimit, "usage limit"},
	{control.IdlePaused, "paused"}, {control.IdleUnreachable, "unreachable"}, {control.IdleOther, "other"},
	{control.EmptyInUse, "its slot in use on another row"}, {control.EmptyUnrecorded, "not recorded"},
}

// empty says, for each host, how long its slots were empty for each reason,
// and until when nothing recorded one.
func (p *progressPage) empty() {
	var lines []string
	var unrecorded time.Time
	for _, h := range p.r.Hosts {
		total := map[string]time.Duration{}
		for _, row := range h.Rows {
			for _, e := range row.Empty {
				total[e.Code] += e.To.Sub(e.From)
				if e.Code == control.EmptyUnrecorded && e.To.After(unrecorded) {
					unrecorded = e.To
				}
			}
		}
		var why []string
		for _, r := range emptyReasons {
			if total[r.code] >= time.Minute {
				why = append(why, r.text+" "+lasted(total[r.code]))
			}
		}
		if len(why) > 0 {
			lines = append(lines, fmt.Sprintf("  %s: %s", h.Host, strings.Join(why, ", ")))
		}
	}
	if len(lines) > 0 {
		p.line("\nEmpty slots, all rows together")
		slices.Sort(lines)
		p.b.WriteString(strings.Join(lines, "\n") + "\n")
	}
	switch {
	case unrecorded.IsZero():
	case unrecorded.Equal(p.r.To):
		p.line("How some slots were used, and so why they were empty, is not recorded")
	default:
		p.line("How slots were used, and so why they were empty, is not recorded before %s", p.at(unrecorded))
	}
}

// number is n of what, in the plural unless n is one.
func number(n int, what string) string {
	switch {
	case n == 1:
	case strings.HasSuffix(what, "ry"):
		what = strings.TrimSuffix(what, "y") + "ies"
	default:
		what += "s"
	}
	return fmt.Sprintf("%d %s", n, what)
}

// period is d in whole days, when it is to the minute, or as lasted has it: an
// age starts by the client's clock, and ends by the server's.
func period(d time.Duration) string {
	d = d.Round(time.Minute)
	if day := 24 * time.Hour; d%day == 0 && d > day {
		return number(int(d/day), "day")
	}
	return lasted(d)
}

// lasted is d in hours and minutes.
func lasted(d time.Duration) string {
	d = d.Round(time.Minute)
	h, m := int(d/time.Hour), int(d%time.Hour/time.Minute)
	switch {
	case d < time.Minute:
		return "under 1 min"
	case h == 0:
		return fmt.Sprintf("%d min", m)
	case m == 0:
		return fmt.Sprintf("%d h", h)
	}
	return fmt.Sprintf("%d h %d min", h, m)
}
