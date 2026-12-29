package reconcile

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

// Causes are what a pass over v finds that leaves its items stuck, for
// control.Service.SawCauses: the conditions Decide tells as NoticeStuck,
// each for as long as it lasts rather than once, but those recovery still
// handles, whose notice one of handled replaces: of these those that
// recovery may give up on (followed) are kept, as Handled. So a cause and its notice
// share one test and one limit. had are those the last pass recorded, some of
// which a host that gave no answer keeps (kept).
func Causes(v View, handled []Sighting, had []control.Cause) []control.Cause {
	var out []control.Cause
	now := v.unmarked()
	acts := Decide(now)
	for _, a := range slices.Concat(acts, now.sighted(acts, handled)) {
		replaced := len(Suppress([]Action{a}, handled)) == 0
		if a.Stuck == "" || replaced && !followed(a) {
			continue
		}
		c := control.Cause{Item: a.Item, Reason: a.Stuck, Key: a.Key, Attempt: a.Attempt, Since: a.Stalled,
			Text: cmp.Or(a.Why, a.Parts.Lead), Next: a.Parts.Next, Ways: a.Ways, Handled: replaced}
		if c.Next == "" {
			c.Next = "engine attach " + a.Item
		}
		if a.Unread {
			// One that stood before the host went unread still does.
			c.After = control.RefusedWaitLimit
			if i := slices.IndexFunc(had, func(o control.Cause) bool { return sameCause(o, c) }); i >= 0 {
				c.After = had[i].After
			}
		}
		if t, ok := v.recoveryItem(a.Item); ok && t.Kind == "task" {
			c.Landed = !t.open()
		}
		out = append(out, c)
	}
	out = append(out, leftBehind(v)...)
	return append(out, v.kept(out, had, handled)...)
}

// sighted are the held starts that recovery handles though acts, the pass's own,
// do not tell them yet, as in the pass that plans the tasks.
func (v View) sighted(acts []Action, handled []Sighting) []Action {
	if len(handled) == 0 {
		return nil
	}
	var out []Action
	cands, placed := placements(v)
	for i, p := range placed {
		a := v.unplaceable(cands[i], p)
		told := slices.ContainsFunc(acts, func(o Action) bool { return o.Item == a.Item && o.Key == a.Key })
		if p.Notify && !told && len(Suppress([]Action{a}, handled)) == 0 {
			out = append(out, a)
		}
	}
	return out
}

// followed reports whether a says what an incident is about that names no cause
// itself: a start held, or a session's wait.
func followed(a Action) bool {
	return a.Stuck == control.StuckWaiting || strings.HasPrefix(a.Key, "placement/")
}

// leftBehind are the tasks recovery moved whose old session left work
// origin lacks: they resume nowhere else until the operator moves them
// (MoveWait), who was told as the release found it.
func leftBehind(v View) []control.Cause {
	var out []control.Cause
	for _, t := range v.Tasks {
		at := t.Current
		if !t.open() || t.Held || at.Recovery == "" || at.MoveLeft == "" || !at.MoveReleased || v.MoveWait(t) == "" {
			continue
		}
		out = append(out, control.Cause{Item: t.ID, Reason: control.StuckBlocked, Key: "moved-left/" + at.ID,
			Text: "Recovery moved it, but its old session on host " + at.Host + " left work that origin lacks: " + control.Summary(at.MoveLeft) + ".",
			Next: "engine task move " + t.ID + " --host " + at.Host})
	}
	return out
}

// unmarked is v as if the operator had been told nothing, and with every
// task's turn come (Allowed): Decide then finds each condition that stands,
// not only those it has yet to tell or tells this turn.
func (v View) unmarked() View {
	clear := func(t Item) Item {
		if t.Session != nil {
			s := *t.Session
			s.StallNoted, s.StuckNoted = time.Time{}, false
			t.Session = &s
		}
		return t
	}
	v.Allowed, v.Root, v.Tasks = nil, clear(v.Root), slices.Clone(v.Tasks)
	for i, t := range v.Tasks {
		v.Tasks[i] = clear(t)
	}
	return v
}
