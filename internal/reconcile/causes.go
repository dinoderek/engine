package reconcile

import (
	"cmp"
	"slices"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

// Causes are what a pass over v finds that leaves its items stuck, for
// control.Service.SawCauses: the conditions Decide tells as NoticeStuck,
// each for as long as it lasts rather than once, but those recovery still
// handles, whose notice one of handled replaces. So a cause and its notice
// share one test and one limit. A host that could not be read keeps the causes
// of had found on it: a session's, and a branch it could not push.
func Causes(v View, handled []Sighting, had []control.Cause) []control.Cause {
	var out []control.Cause
	for _, a := range Suppress(Decide(v.unmarked()), handled) {
		if a.Stuck == "" {
			continue
		}
		c := control.Cause{Item: a.Item, Reason: a.Stuck, Key: a.Key, Attempt: a.Attempt, Since: a.Stalled,
			Text: cmp.Or(a.Why, a.Parts.Lead), Next: a.Parts.Next}
		if c.Next == "" {
			c.Next = "engine attach " + a.Item
		}
		if a.Unread {
			c.After = control.RefusedWaitLimit
		}
		if t, ok := v.recoveryItem(a.Item); ok && t.Kind == "task" {
			c.Landed = !t.open()
		}
		out = append(out, c)
	}
	out = append(out, leftBehind(v)...)
	for _, c := range had {
		if t, ok := v.recoveryItem(c.Item); ok && (c.Attempt != "" && c.Attempt == t.Current.ID && t.observed().Unknown || v.unpushed(t, c)) {
			out = append(out, c)
		}
	}
	return out
}

// unpushed reports whether c says that t's work set aside is not on origin
// (control.PushCause), and t's host was not read to push it again.
func (v View) unpushed(t Item, c control.Cause) bool {
	h, configured := v.Fleet.Host(t.Current.Host)
	return c.Key == control.PushCause(t.Current.ID) && t.Current.Shelved() && !t.Current.MoveReleased &&
		configured && (h.Unreachable != "" || h.Status.RunsError != "")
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
