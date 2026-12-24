package reconcile

import (
	"fmt"
	"strings"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

// quiets flags each claimed task session (planners are flagged in planStep)
// that is working in a turn but has shown no activity for QuietWait, once
// per attempt and last activity time. A session that has not claimed its
// task is left to the claim stall, which keeps its mark in the same field.
// One that is idle, limited, held at a dialog, only in a background job or of
// unknown activity is never flagged.
func quiets(v View) []Action {
	var acts []Action
	for _, t := range v.Tasks {
		if t.open() && !t.Stopped && t.claimed() {
			acts = append(acts, quiet(v, t)...)
		}
	}
	return acts
}

// quiet is t's notice that its working session has gone quiet, or nothing.
// The attempt keeps the last activity it was flagged for, as it keeps a
// stall's start, so one stretch of quiet is decided once however its text
// ages, and the next one, after new activity, is told again. The key holds
// the attempt and the last activity too.
func quiet(v View, t Item) []Action {
	s := t.Session
	if s == nil || !s.Quiet(v.Now, QuietWait) || s.Flagged(s.LastActivity) {
		return nil
	}
	a := notice(t, fmt.Sprintf("quiet/%s/%d", t.Current.ID, s.LastActivity.Unix()), quietNotice(t, *s, v.Now))
	a.Attempt, a.Stalled, a.Stuck = t.Current.ID, s.LastActivity, control.StuckQuiet
	a.Why = fmt.Sprintf("%s on %s is working but shows no activity: it may be hung.", s.Name, s.Host)
	return []Action{a}
}

// quietNotice is the notice of a hung session: who, where, for how long
// (the lead), its screen and the ways out (the detail), and how to look.
// Nothing is stopped. A planner's ways out are the plan's, and a done task
// has none but the window.
func quietNotice(t Item, s Session, now time.Time) control.Parts {
	lead := fmt.Sprintf("%s (%s) on %s is working but has shown no activity for %s, since %s: it may be hung.",
		s.Name, t.ID, s.Host, now.Sub(s.LastActivity).Truncate(time.Minute), s.LastActivity.UTC().Format(time.RFC3339))
	screen := ""
	if lines := strings.TrimRight(s.Screen, "\n"); lines != "" {
		screen = "Its last screen lines:\n" + lines
	}
	ways := " Or engine task stop %[1]s, or engine task move %[1]s."
	switch {
	case t.Kind == "plan":
		ways = " Or engine plan stop %[1]s."
	case !t.open():
		ways = " Or end its turn in its window: it is released once idle."
	}
	return control.NoticeOf(control.NoticeStuck, lead, control.Paragraphs(screen,
		fmt.Sprintf("Nudge it: engine tell %[1]s <text>."+ways+" Nothing was stopped.", t.ID)), "engine attach "+t.ID)
}
