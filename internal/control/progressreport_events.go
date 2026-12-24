package control

import (
	"cmp"
	"slices"
	"strings"
	"time"
)

// The kinds of ProgressEvent. An upgrade and the server being down are the
// report's headlines, with the plans and one-shots its Delivered completes.
const (
	ProgressUpgrade     = "upgrade"
	ProgressServerDown  = "server-down"
	ProgressPlanStarted = "plan-started"
	ProgressTaskFailed  = "task-failed"
	ProgressQuestion    = "question"
	ProgressDecision    = "decision"
	ProgressUnreachable = "host-unreachable"
	ProgressPaused      = "host-paused"
	ProgressLimit       = "usage-limit"
	ProgressDied        = "session-died"
	ProgressMoved       = "session-moved"
)

// ProgressEvent is one event worth a line. End is when it ended, for one that
// lasts; Open is one that had not. Earlier is one already under way when the
// period started: At is then its start, or From when that is not known.
type ProgressEvent struct {
	Kind     string    `json:"kind"`
	Headline bool      `json:"headline,omitempty"`
	At       time.Time `json:"at"`
	End      time.Time `json:"end,omitzero"`
	Open     bool      `json:"open,omitempty"`
	Earlier  bool      `json:"earlier,omitempty"`
	// Item is the plan or task it is about, if any, and Update the update that
	// records it.
	Item   string `json:"item,omitempty"`
	Name   string `json:"name,omitempty"`
	Title  string `json:"title,omitempty"`
	Update int    `json:"update,omitempty"`
	Host   string `json:"host,omitempty"`
	// Harness is the one at a usage limit, or a session's.
	Harness string `json:"harness,omitempty"`
	// Question is a question's lead, or the one a decision answers, and Text
	// the decision, or why a task failed or a session died.
	Question string `json:"question,omitempty"`
	// Unanswered is a question the coordinator closed, as it no longer
	// mattered, and nobody answered.
	Unanswered bool   `json:"unanswered,omitempty"`
	Text       string `json:"text,omitempty"`
	// Upgrade is what an upgrade changed, and Down, in seconds, how long the
	// server was down for it.
	Upgrade *UpgradeRun `json:"upgrade,omitempty"`
	Down    int         `json:"down,omitempty"`
}

// events are the period's events, in order.
func (p *periodReport) events(sessions map[string][]ProgressSession, uses map[string][]SlotUse) []ProgressEvent {
	out := p.serverEvents()
	out = append(out, p.updateEvents()...)
	out = append(out, p.sessionEvents()...)
	for host, used := range uses {
		out = append(out, p.hostEvents(host, used)...)
	}
	slices.SortStableFunc(out, func(a, b ProgressEvent) int {
		return cmp.Or(a.At.Compare(b.At), cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Host, b.Host), cmp.Compare(a.Harness, b.Harness), a.Update-b.Update, compareIDs(a.Item, b.Item))
	})
	return out
}

// about is an event on item.
func (p *periodReport) about(kind string, at time.Time, id string) ProgressEvent {
	it := p.item(id)
	return ProgressEvent{Kind: kind, At: at, Item: it.ID, Name: p.name(it), Title: it.Title}
}

// lasting sets e's end, or that it had none by the period's.
func (p *periodReport) lasting(e ProgressEvent, end time.Time) ProgressEvent {
	e.Earlier = e.At.Before(p.from)
	if e.Open = end.IsZero() || end.After(p.to); !e.Open {
		e.End = end
	}
	return e
}

// serverEvents are the upgrades, each with the time the server was down for
// it, and the outages no upgrade explains.
func (p *periodReport) serverEvents() []ProgressEvent {
	out := []ProgressEvent{}
	down := map[int64]time.Duration{}
	for _, o := range p.outages {
		if !o.Upgrade.IsZero() {
			down[o.Upgrade.UnixNano()] += o.End.Sub(o.Start)
			continue
		}
		out = append(out, p.lasting(ProgressEvent{Kind: ProgressServerDown, Headline: true, At: o.Start}, o.End))
	}
	for _, u := range p.upgrades {
		e := ProgressEvent{Kind: ProgressUpgrade, Headline: true, At: u.Start, Upgrade: &u, Down: int(down[u.Start.UnixNano()].Seconds()), Earlier: u.Start.Before(p.from)}
		if !u.End.IsZero() {
			e = p.lasting(e, u.End)
		}
		out = append(out, e)
	}
	return out
}

// updateEvents are the plans started, tasks failed, questions asked and
// decisions taken for the operator.
func (p *periodReport) updateEvents() []ProgressEvent {
	var out []ProgressEvent
	failed := map[string]bool{}
	for _, u := range p.updates {
		switch u.Kind {
		case "run":
			if startsPlan(u) && !p.item(u.Item).OneShot && !p.tx.runBefore(u.Item, u.ID) {
				out = append(out, p.about(ProgressPlanStarted, u.At, u.Item))
			}
		case "state", "execution-ended":
			if p.fails(u, failed) {
				out = append(out, p.failure(u))
			}
		case "ask":
			if u.RequiresReply && u.Recipient == "operator" {
				out = append(out, p.question(u))
			}
		case "decision":
			if u.Author != "operator" {
				e := p.about(ProgressDecision, u.At, cmp.Or(u.Task, u.Item))
				e.Update, e.Question, e.Text = u.ID, PartsOf(p.tx.update(u.ReplyTo)).Lead, PartsOf(u).Lead
				out = append(out, e)
			}
		}
	}
	return out
}

// fails reports whether update u is what failed its task, and keeps in failed
// whether each task has. A task's failure may end its session too: that is one
// event.
func (p *periodReport) fails(u Update, failed map[string]bool) bool {
	now := u.Snapshot != nil && u.Snapshot.Kind == "task" && u.Snapshot.State == "failed"
	was, seen := failed[u.Item]
	if now && !seen {
		was = p.tx.failedBefore(u.Item, u.ID)
	}
	failed[u.Item] = now
	return now && !was
}

// failure is the failure of a task that update u tells.
func (p *periodReport) failure(u Update) ProgressEvent {
	e := p.about(ProgressTaskFailed, u.At, u.Item)
	e.Update = u.ID
	if u.Kind != "state" { // which says no more than the state
		e.Text = strings.TrimPrefix(PartsOf(u).Lead, EndFailed+": ")
	}
	return e
}

// question is the operator's question that update u asks, until its end.
func (p *periodReport) question(u Update) ProgressEvent {
	e := p.about(ProgressQuestion, u.At, cmp.Or(u.Task, u.Item))
	e.Update, e.Question, e.Host = u.ID, PartsOf(u).Lead, u.Host
	end, _ := resolution(p.tx, u.ID)
	e.Unanswered = end.Kind == "resolved" && end.Author == coordinatorActor.Name && end.At.Before(p.to)
	return p.lasting(e, end.At)
}

// sessionEvents are the sessions that died and were moved. A task its
// session's death failed is a failure, told once.
func (p *periodReport) sessionEvents() []ProgressEvent {
	var out []ProgressEvent
	for _, at := range p.attempts {
		kind := ""
		switch {
		case at.Reason == EndMoved:
			kind = ProgressMoved
		case at.Reason == EndVanished, at.Reason == EndEarlyDeath, at.Reason == EndFailed && p.item(at.Item).Kind == "plan":
			kind = ProgressDied
		}
		if kind == "" || !everRan(at) || !p.in(at.Ended) {
			continue
		}
		e := p.about(kind, at.Ended, at.Item)
		e.Host, e.Harness = at.Host, at.Harness
		if kind == ProgressDied {
			e.Text = whyDied(at)
		}
		out = append(out, e)
	}
	return out
}

// whyDied is what at's record says ended it, or nothing.
func whyDied(at Attempt) string {
	switch {
	case at.OOM:
		return "out of memory"
	case at.Limited:
		return "at a usage limit"
	case at.HostLost:
		return "its host lost every session"
	case at.Upgraded:
		return "during an upgrade"
	case at.Early:
		return "before it started work"
	}
	return ""
}

// hostEvents are host's spells unreachable, paused and at a usage limit, as
// its slot records show them. A record nothing was read for, as while nothing
// is coordinated, changes none, unless the host has left hosts.toml. Every
// upgrade holds its hosts, which is no pause of its own.
func (p *periodReport) hostEvents(host string, used []SlotUse) []ProgressEvent {
	if n := len(used); n > 0 {
		// What held at the period's start may be from before a record that says
		// nothing of it.
		used = slices.Concat(p.tx.slotUsesHeard(host, used[0].At), used)
	}
	unread := func(u SlotUse) bool { return u.Unread && (u.Idle == nil || u.Idle.Code != IdleOther) }
	silent := func(u SlotUse) bool { return u.Unreachable || unread(u) }
	out := p.spells(used, ProgressEvent{Kind: ProgressUnreachable, Host: host}, func(u SlotUse) bool { return u.Unreachable }, unread)
	for _, e := range p.spells(used, ProgressEvent{Kind: ProgressPaused, Host: host}, func(u SlotUse) bool { return u.Paused }, unread) {
		if !slices.ContainsFunc(p.upgrades, func(u UpgradeRun) bool { return !e.At.Before(u.Start) && !e.At.After(u.until()) }) {
			out = append(out, e)
		}
	}
	var harnesses []string
	for _, u := range used {
		harnesses = append(harnesses, u.Limited...)
	}
	slices.Sort(harnesses)
	for _, harness := range slices.Compact(harnesses) {
		out = append(out, p.spells(used, ProgressEvent{Kind: ProgressLimit, Host: host, Harness: harness},
			func(u SlotUse) bool { return slices.Contains(u.Limited, harness) }, silent)...)
	}
	return out
}

// spells are the stretches of used in which on holds, each as e. A record
// that is silent on it changes nothing.
func (p *periodReport) spells(used []SlotUse, e ProgressEvent, on, silent func(SlotUse) bool) []ProgressEvent {
	var out []ProgressEvent
	running := false
	for _, u := range used {
		if silent(u) || on(u) == running {
			continue
		}
		if running = !running; running {
			e.At, e.Earlier, e.Open, e.End = latest(u.At, p.from), !u.At.After(p.from), true, time.Time{}
			out = append(out, e)
			continue
		}
		last := &out[len(out)-1]
		last.Open, last.End = false, u.At
	}
	return out
}
