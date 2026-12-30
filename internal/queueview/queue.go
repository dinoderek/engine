package queueview

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

// queuePage writes one snapshot as text, by host and then by repository.
type queuePage struct {
	strings.Builder
	blocks  []Block
	context string
	q       control.FleetQueue
	zone    *time.Location
}

// Block keeps a row with its reasons and next actions. Context identifies
// the enclosing group when the row starts a new page.
type Block struct {
	Context, Text string
}

func Text(q control.FleetQueue, zone *time.Location) string {
	var out strings.Builder
	for _, b := range Blocks(q, zone) {
		out.WriteString(b.Text)
	}
	return out.String()
}

func Blocks(q control.FleetQueue, zone *time.Location) []Block {
	p := &queuePage{q: q, zone: zone}
	p.line("Queue · %s · %s", q.At.In(zone).Format("15:04:05"), p.pass())
	if len(q.Harnesses) > 0 {
		p.start("")
		var caps []string
		for _, h := range q.Harnesses {
			text := fmt.Sprintf("%s %d/%d", h.Harness, h.Running, h.Cap)
			if h.Held > 0 {
				text += fmt.Sprintf(" (%d held for a wake)", h.Held)
			}
			caps = append(caps, text)
		}
		p.line("Session caps, on the hosts read: %s", strings.Join(caps, " · "))
	}
	if q.Tests == control.QueueUnavailable {
		p.start("")
		p.line("Local tests: unavailable, as no host reports them")
	}
	for _, h := range q.Hosts {
		p.host(h)
	}
	if p.hasRows("") {
		p.start("")
		p.line("\nNO HOST")
		p.work("", "NO HOST")
	}
	p.ready()
	p.blocked()
	for _, list := range slices.Sorted(maps.Keys(q.More)) {
		p.start("")
		p.line("and %d more in %s", q.More[list], list)
	}
	p.start("")
	return p.blocks
}

func (p *queuePage) start(context string) {
	if p.Len() > 0 {
		p.blocks = append(p.blocks, Block{Context: p.context, Text: p.String()})
		p.Reset()
	}
	p.context = context
}

func (p *queuePage) line(format string, args ...any) { fmt.Fprintf(p, format+"\n", args...) }

// ago is how long before the snapshot at was.
func (p *queuePage) ago(at time.Time) string { return lasted(p.q.At.Sub(at)) }

func (p *queuePage) clock(at time.Time) string { return at.In(p.zone).Format("02 Jan 15:04:05") }

// pass says how fresh what the coordinator saw is.
func (p *queuePage) pass() string {
	pass, read := p.q.Pass, "hosts not read since the server started"
	if !pass.Read.IsZero() {
		read = fmt.Sprintf("hosts read %s ago", p.ago(pass.Read))
	}
	switch pass.State {
	case control.QueueIdle:
		return "nothing is coordinated · " + read
	case control.QueueStale:
		read = "STALE: " + read
		if !pass.Ran.IsZero() {
			read += ", coordinator last ran " + p.clock(pass.Ran)
		}
	}
	return read
}

func (p *queuePage) host(h control.QueueHost) {
	parts := []string{strings.ToUpper(h.Name)}
	if h.State != control.QueueFresh {
		parts = append(parts, h.State)
	}
	name := strings.Join(parts, " · ")
	if c := h.Capacity; c == nil {
		parts = append(parts, "slots unknown")
	} else {
		if h.State != control.QueueFresh {
			parts = append(parts, "last read "+p.clock(h.Read))
		}
		parts = append(parts, capacityText(*c)...)
	}
	if h.Tests == control.TestsUnsupported {
		parts = append(parts, "local tests not reported: its engine is too old")
	}
	p.start("")
	p.line("\n%s", strings.Join(parts, " · "))
	for _, why := range h.Constraints {
		p.start(name)
		p.line("  ! %s", oneLine(why))
	}
	p.work(h.Name, name)
}

// capacityText leaves out the parts of a host's capacity that are zero, but
// for how much of it is busy.
func capacityText(c control.HostCapacity) []string {
	busy := c.Running + c.Reserved + c.Lent
	var split []string
	for _, part := range []struct {
		n    int
		what string
	}{{c.Running, "running"}, {c.Reserved, "reserved"}, {c.Lent, "lent"}} {
		if part.n > 0 && part.n != busy || part.n > 0 && part.what != "running" {
			split = append(split, fmt.Sprintf("%d %s", part.n, part.what))
		}
	}
	text := fmt.Sprintf("%d/%d busy", busy, c.Slots)
	if c.Unsplit {
		text += " (by what is unknown)"
	} else if len(split) > 0 {
		text += " (" + strings.Join(split, ", ") + ")"
	}
	out := []string{text, fmt.Sprintf("%d free", c.Free)}
	if c.Parked > 0 {
		out = append(out, fmt.Sprintf("%d parked", c.Parked))
	}
	if c.HeavySlots > 0 {
		out = append(out, fmt.Sprintf("heavy %d/%d busy", c.HeavyBusy, c.HeavySlots))
	}
	return out
}

func (p *queuePage) hasRows(host string) bool {
	return slices.ContainsFunc(p.q.Sessions, func(s control.QueueSession) bool { return s.Host == host }) || len(p.repos(host)) > 0
}

// repos are those with a turn or a queue on host, in order.
func (p *queuePage) repos(host string) []string {
	found := map[string]bool{}
	for _, t := range p.q.Turns {
		if t.Host == host {
			found[t.Repo] = true
		}
	}
	for _, w := range slices.Concat(p.q.Merges, p.q.Integrations) {
		if w.Host == host {
			found[w.Repo] = true
		}
	}
	return slices.Sorted(maps.Keys(found))
}

// work writes a host's rows. name is what a page that starts among them calls
// the host.
func (p *queuePage) work(host, name string) {
	for _, s := range p.q.Sessions {
		if s.Host == host {
			p.start(name)
			p.session(s)
		}
	}
	for _, repo := range p.repos(host) {
		p.start(name)
		p.line("  %s", repo)
		group := name + " · " + repo
		for _, t := range p.q.Turns {
			if t.Host == host && t.Repo == repo {
				p.start(group)
				p.line("    Turn       %s", p.turn(t))
			}
		}
		for _, w := range p.q.Merges {
			if w.Host == host && w.Repo == repo {
				p.start(group)
				p.line("    Merge      %s", p.queued(w, "merge"))
			}
		}
		for _, w := range p.q.Integrations {
			if w.Host == host && w.Repo == repo {
				p.start(group)
				p.line("    Integrate  %s", p.queued(w, "integration"))
			}
		}
	}
}

func called(r control.QueueRef) string { return cmp.Or(r.Name, r.ID) }

func (p *queuePage) session(s control.QueueSession) {
	parts := []string{s.Slot, s.Harness, s.State, "window " + s.Observed, lasted(p.q.At.Sub(s.Started))}
	if s.Role == "planner" {
		parts[2] = "planning"
	}
	if s.Wait != "" {
		parts = append(parts, "waits on engine: "+s.Wait)
	}
	if l := s.Loan; l != nil {
		text := map[string]string{control.LoanLent: "slot lent to", control.LoanRecalling: "slot recalled from", control.LoanBorrowing: "borrows the slot of",
			control.LoanRecalled: "asked to return the slot of", control.LoanYielded: "returned the slot of"}[l.State]
		parts = append(parts, strings.TrimSpace(text+" "+l.With))
	}
	p.line("  %s  %s", called(s.QueueRef), strings.Join(parts, " · "))
	for _, t := range s.Tests {
		p.line("    Local test: %s", p.test(t))
	}
	if s.Checks != nil {
		p.line("    GitHub checks: %s", p.checks(*s.Checks))
	}
	p.causes("    ", s.Causes)
}

// test is a gate a session's host reported. Its time is what was seen of it,
// so it stands still once nobody sees it run.
func (p *queuePage) test(t control.QueueTesting) string {
	gate, took, seen := "gate", lasted(time.Duration(t.Elapsed)*time.Second), p.ago(t.LastSeen)+" ago"
	if t.Stage != gate {
		gate = t.Stage + " gate"
	}
	lanes := ""
	if len(t.Lanes) > 0 {
		lanes = " · in " + strings.Join(t.Lanes, ", ")
	}
	switch t.State {
	case control.TestRunning:
		return fmt.Sprintf("%s running for %s%s · seen %s", gate, took, lanes, seen)
	case control.TestStale:
		return fmt.Sprintf("%s was running for %s%s · last seen %s, as its host was last read then", gate, took, lanes, seen)
	case control.TestLost:
		return fmt.Sprintf("%s lost after %s%s · last seen %s, and may have ended", gate, took, lanes, seen)
	}
	return fmt.Sprintf("%s %s after %s · ended %s", gate, t.State, took, seen)
}

// checks are GitHub's, whose own start engine does not know.
func (p *queuePage) checks(c control.QueueChecks) string {
	parts := []string{fmt.Sprintf("%s on PR %d at %s", c.State, control.PRNumber(c.PR), c.Head[:min(len(c.Head), 8)])}
	if !c.Since.IsZero() {
		parts = append(parts, "seen running for "+lasted(c.Checked.Sub(c.Since))+", and maybe longer")
	}
	if !c.Checked.IsZero() {
		parts = append(parts, "checked "+p.ago(c.Checked)+" ago")
	}
	return strings.Join(parts, " · ")
}

func (p *queuePage) turn(t control.QueueTurn) string {
	parts := []string{called(t.QueueRef) + " " + t.State}
	if t.Place > 0 {
		parts[0] = fmt.Sprintf("%d. %s", t.Place, parts[0])
	}
	if t.Remaining != nil {
		parts = append(parts, lasted(time.Duration(*t.Remaining)*time.Second)+" left")
	}
	if !t.Paused.IsZero() {
		parts = append(parts, "clock stopped "+p.ago(t.Paused)+" ago")
	}
	if t.Place > 0 && !t.Asked.IsZero() {
		parts = append(parts, "asked "+p.ago(t.Asked)+" ago")
	}
	if t.Why != "" {
		parts = append(parts, oneLine(t.Why))
	}
	return strings.Join(parts, " · ")
}

// queued is a row of a merge or integration queue, what.
func (p *queuePage) queued(w control.QueueWork, what string) string {
	parts := []string{called(w.QueueRef)}
	if n := control.PRNumber(w.PR); n > 0 {
		parts[0] = fmt.Sprintf("PR %d %s", n, parts[0])
	}
	if w.Head != "" {
		parts[0] += " at " + w.Head[:min(len(w.Head), 8)]
	}
	if w.Place > 0 {
		parts[0] = fmt.Sprintf("%d. %s", w.Place, parts[0])
	}
	if w.Call != nil {
		parts = append(parts, fmt.Sprintf("%s call in progress for %s", what, lasted(p.q.At.Sub(w.Call.Started))))
		if w.State == control.WorkDetached {
			parts = append(parts, w.State)
		}
	} else {
		parts = append(parts, w.State)
	}
	if w.Why != "" {
		parts = append(parts, oneLine(w.Why))
	}
	if w.Unsettled {
		parts = append(parts, "an earlier call's outcome is not known")
	}
	if !w.Deadline.IsZero() {
		parts = append(parts, "until "+p.clock(w.Deadline))
	}
	if !w.Checked.IsZero() {
		parts = append(parts, "checked "+p.ago(w.Checked)+" ago")
	}
	if !w.Since.IsZero() {
		parts = append(parts, "requested "+p.ago(w.Since)+" ago")
	}
	return strings.Join(parts, " · ")
}

func (p *queuePage) ready() {
	p.start("")
	p.line("\nREADY")
	if len(p.q.Ready) == 0 {
		p.line("None")
	}
	for i, r := range p.q.Ready {
		p.start("READY")
		p.line("%d. %s  %s", i+1, called(r.QueueRef), r.Title)
		if len(r.Hosts) == 0 {
			p.line("   %s", oneLine(r.Why))
		}
		for _, h := range r.Hosts {
			mark := ""
			if !h.Compatible {
				mark = " (cannot run it)"
			}
			p.line("   %s%s: %s", h.Host, mark, oneLine(h.Reason))
		}
		p.causes("   ", r.Causes)
	}
}

func (p *queuePage) blocked() {
	p.start("")
	p.line("\nBLOCKED")
	if len(p.q.Blocked) == 0 {
		p.line("None")
	}
	for _, b := range p.q.Blocked {
		p.start("BLOCKED")
		p.line("%s  %s", called(b.QueueRef), b.Title)
		p.causes("   ", b.Causes)
	}
}

func (p *queuePage) causes(indent string, causes []control.QueueCause) {
	for _, c := range causes {
		text := oneLine(c.Text)
		if c.Operator {
			text = "NEEDS YOU: " + text
		}
		if !c.Since.IsZero() {
			text += " (" + p.ago(c.Since) + ")"
		}
		if c.Next != "" {
			text += "  " + c.Next
		}
		p.line("%s%s", indent, text)
	}
}

func oneLine(s string) string {
	first, _, _ := strings.Cut(s, "\n")
	return strings.TrimSpace(first)
}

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
