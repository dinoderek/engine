package control

import (
	"cmp"
	"slices"
	"time"
)

// ProgressHost is one host's timeline: a row for each of its slots, the most
// it had in the period, then as many more as its sessions need.
type ProgressHost struct {
	Host  string        `json:"host"`
	Slots int           `json:"slots"`
	Rows  []ProgressRow `json:"rows"`
}

// ProgressRow is one row of a host. Extra is a row past its slots: a session
// waiting to merge holds no slot, so another may have started in its place.
type ProgressRow struct {
	Extra    bool              `json:"extra,omitempty"`
	Sessions []ProgressSession `json:"sessions"`
	// Empty are the stretches of a slot's row with no session, and why.
	Empty []ProgressEmpty `json:"empty,omitempty"`
}

// ProgressSession is a session's stretch in the period. Started is when it
// was dispatched, before From when that was before the period; Open is one
// still running at the period's end.
type ProgressSession struct {
	Attempt string          `json:"attempt"`
	Item    string          `json:"item"`
	Name    string          `json:"name"`
	Title   string          `json:"title"`
	Harness string          `json:"harness"`
	Started time.Time       `json:"started"`
	From    time.Time       `json:"from"`
	To      time.Time       `json:"to"`
	Open    bool            `json:"open,omitempty"`
	Phases  []ProgressPhase `json:"phases"`
	Steps   []ProgressStep  `json:"steps,omitempty"`
}

// ProgressPhase is a session's stretch in one phase of its task's timeline.
// Waiting is set while its request waits to merge: it then holds no slot.
type ProgressPhase struct {
	Phase   string    `json:"phase"`
	From    time.Time `json:"from"`
	To      time.Time `json:"to"`
	Waiting bool      `json:"waiting,omitempty"`
}

func (s ProgressPhase) span() (time.Time, time.Time) { return s.From, s.To }
func (s ProgressPhase) over(from, to time.Time) ProgressPhase {
	s.From, s.To = from, to
	return s
}
func (s ProgressPhase) same(o ProgressPhase) bool {
	return s.Phase == o.Phase && s.Waiting == o.Waiting
}

// ProgressStep is a line a session posted on what it was doing.
type ProgressStep struct {
	At   time.Time `json:"at"`
	Text string    `json:"text"`
}

// ProgressEmpty is a stretch of a slot with no session: why is a SlotIdle's
// code and detail, or one of the codes below.
type ProgressEmpty struct {
	From   time.Time `json:"from"`
	To     time.Time `json:"to"`
	Code   string    `json:"code"`
	Detail string    `json:"detail,omitempty"`
}

func (s ProgressEmpty) span() (time.Time, time.Time) { return s.From, s.To }
func (s ProgressEmpty) over(from, to time.Time) ProgressEmpty {
	s.From, s.To = from, to
	return s
}
func (s ProgressEmpty) same(o ProgressEmpty) bool { return s.Code == o.Code && s.Detail == o.Detail }

// The other reasons a row is empty: nothing recorded says why, every slot was
// in use though a session on another row had this one, and the host had fewer
// slots then.
const (
	EmptyUnrecorded = "unrecorded"
	EmptyInUse      = "in-use"
	EmptyNoSlot     = "no-slot"
)

// parkingKinds are the requests a session waits on without a slot.
var parkingKinds = []string{"merge-request", KindIntegrateRequest}

// sessions are the sessions of the period, by the host they ran on, each in
// the order they started. A dispatch that never launched was none (everRan).
func (p *periodReport) sessions() map[string][]ProgressSession {
	out := map[string][]ProgressSession{}
	attempts := slices.DeleteFunc(slices.Clone(p.attempts), func(at Attempt) bool {
		return at.Host == "" || !everRan(at) || at.Started.IsZero() || !at.Started.Before(p.to)
	})
	p.readTimelines(attempts)
	for _, at := range attempts {
		s := ProgressSession{Attempt: at.ID, Item: at.Item, Name: p.name(p.item(at.Item)), Title: p.item(at.Item).Title, Harness: at.Harness,
			Started: at.Started, From: latest(at.Started, p.from), To: at.Ended, Phases: []ProgressPhase{}}
		if s.Open = at.State != "ended" || at.Ended.After(p.to); s.Open {
			s.To = p.to
		}
		if !s.To.After(s.From) {
			continue
		}
		tl := p.timelines[at.Item]
		s.Phases = withTail(sessionPhases(tl, s.From, s.To), p.item(at.Item), s.From, s.To)
		for _, e := range tl.Events {
			if e.Kind == KindStep && !e.At.Before(s.From) && e.At.Before(s.To) {
				s.Steps = append(s.Steps, ProgressStep{At: e.At, Text: e.Detail})
			}
		}
		out[at.Host] = append(out[at.Host], s)
	}
	for _, all := range out {
		slices.SortStableFunc(all, func(a, b ProgressSession) int {
			return cmp.Or(a.Started.Compare(b.Started), compareIDs(a.Attempt, b.Attempt))
		})
	}
	return out
}

// everRan reports whether at had a session: its host neither refused it nor
// confirmed that it never opened a window.
func everRan(at Attempt) bool {
	return at.State != "dispatching" && at.Reason != EndRefused && (at.Reason != EndVanished || at.Window != "")
}

// mergeWaits are the spans, up to to, in which a task's request to merge
// waited.
func mergeWaits(tl Timeline, to time.Time) []span {
	var out []span
	for _, e := range tl.Events {
		if !slices.Contains(parkingKinds, e.Kind) {
			continue
		}
		if e.Open {
			out = append(out, span{from: e.At, to: to})
		} else if e.End.After(e.At) {
			out = append(out, span{from: e.At, to: e.End})
		}
	}
	return out
}

// sessionPhases are the timeline's phases from from to to, cut where a wait
// to merge starts or ends. Only its own queue, or CI, leaves a session
// without a slot in that wait: it works in every other phase.
func sessionPhases(tl Timeline, from, to time.Time) []ProgressPhase {
	waits := mergeWaits(tl, to)
	out := []ProgressPhase{}
	for _, ph := range tl.Phases {
		start, end := latest(ph.From, from), earliest(ph.To, to)
		if !end.After(start) {
			continue
		}
		var parked []span
		if ph.Phase == PhaseQueued || ph.Phase == PhaseCI {
			parked = waits
		}
		cuts := cutsAt(parked, start, end)
		for i := 1; i < len(cuts); i++ {
			covers := func(w span) bool { return !w.from.After(cuts[i-1]) && !w.to.Before(cuts[i]) }
			out = append(out, ProgressPhase{Phase: ph.Phase, From: cuts[i-1], To: cuts[i], Waiting: slices.ContainsFunc(parked, covers)})
		}
	}
	return join(out, 0)
}

// withTail is phases, of a session of it from from to to, run on to its end:
// the timeline of a closed or failed task stops at its last event, though its
// session may stay, holding its slot.
func withTail(phases []ProgressPhase, it Item, from, to time.Time) []ProgressPhase {
	if n := len(phases); n > 0 {
		from = phases[n-1].To
	}
	if !to.After(from) {
		return phases
	}
	tail := ProgressPhase{Phase: PhaseGap, From: from, To: to}
	if Closed(it.State) {
		tail.Phase = PhaseCleanup
	}
	return join(append(phases, tail), 0)
}

// cutsAt are start, end and every bound of spans between them, in order.
func cutsAt(spans []span, start, end time.Time) []time.Time {
	cuts := []time.Time{start, end}
	for _, w := range spans {
		for _, cut := range []time.Time{w.from, w.to} {
			if cut.After(start) && cut.Before(end) {
				cuts = append(cuts, cut)
			}
		}
	}
	slices.SortFunc(cuts, time.Time.Compare)
	return slices.CompactFunc(cuts, time.Time.Equal)
}

func earliest(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}
	return a
}

// slotUses are the slot records in force in the period of every host that has
// one, or a session in it.
func (p *periodReport) slotUses(sessions map[string][]ProgressSession) map[string][]SlotUse {
	out := map[string][]SlotUse{}
	for host := range sessions {
		out[host] = nil
	}
	for _, host := range p.tx.slotHosts(p.from, p.to) {
		out[host] = nil
	}
	for host := range out {
		out[host] = slices.DeleteFunc(p.tx.SlotUses(host, p.from, p.to), func(u SlotUse) bool { return !u.At.Before(p.to) })
	}
	return out
}

// hosts are the period's timelines, by host name.
func (p *periodReport) hosts(sessions map[string][]ProgressSession, uses map[string][]SlotUse) []ProgressHost {
	out := []ProgressHost{}
	for host, used := range uses {
		h := ProgressHost{Host: host, Rows: assignRows(sessions[host])}
		for _, u := range used {
			h.Slots = max(h.Slots, u.Slots)
		}
		for len(h.Rows) < h.Slots {
			h.Rows = append(h.Rows, ProgressRow{Sessions: []ProgressSession{}})
		}
		if len(h.Rows) == 0 {
			continue
		}
		for i := range h.Rows {
			if len(used) > 0 && i >= h.Slots {
				h.Rows[i].Extra = true
				continue
			}
			h.Rows[i].Empty = emptyStretches(h.Rows[i], i, used, p.from, p.to)
		}
		out = append(out, h)
	}
	slices.SortFunc(out, func(a, b ProgressHost) int { return cmp.Compare(a.Host, b.Host) })
	return out
}

// assignRows gives each session, in the order they started, the first row
// free when it starts, and keeps it there to its end. So the same sessions
// always take the same rows.
func assignRows(sessions []ProgressSession) []ProgressRow {
	var rows []ProgressRow
	for _, s := range sessions {
		i := slices.IndexFunc(rows, func(r ProgressRow) bool { return !r.Sessions[len(r.Sessions)-1].To.After(s.From) })
		if i < 0 {
			i, rows = len(rows), append(rows, ProgressRow{})
		}
		rows[i].Sessions = append(rows[i].Sessions, s)
	}
	return rows
}

// emptyStretches are the parts of row, the host's slot numbered slot from 0,
// with no session, cut where the reason used records changes.
func emptyStretches(row ProgressRow, slot int, used []SlotUse, from, to time.Time) []ProgressEmpty {
	var out []ProgressEmpty
	at := from
	for _, s := range row.Sessions {
		out = append(out, whyEmpty(slot, used, at, s.From)...)
		at = s.To
	}
	return join(append(out, whyEmpty(slot, used, at, to)...), 0)
}

// whyEmpty is why slot was empty from from to to.
func whyEmpty(slot int, used []SlotUse, from, to time.Time) []ProgressEmpty {
	var out []ProgressEmpty
	add := func(until time.Time, e ProgressEmpty) {
		if until = earliest(until, to); until.After(from) {
			out = append(out, e.over(from, until))
			from = until
		}
	}
	if len(used) > 0 {
		add(used[0].At, ProgressEmpty{Code: EmptyUnrecorded})
	} else {
		add(to, ProgressEmpty{Code: EmptyUnrecorded})
	}
	for i, u := range used {
		until := to
		if i+1 < len(used) {
			until = used[i+1].At
		}
		e := ProgressEmpty{Code: EmptyInUse}
		switch {
		case slot >= u.Slots && (u.Slots > 0 || !u.Unreachable && !u.Unread):
			e.Code = EmptyNoSlot
		case u.Idle != nil:
			e.Code, e.Detail = u.Idle.Code, u.Idle.Detail
		}
		add(until, e)
	}
	return out
}
