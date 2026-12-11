package reconcile

import (
	"fmt"
	"strconv"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

// The limit timings.
const (
	// ResumeDelay is how long after its reset a limited session is told to
	// continue.
	ResumeDelay = 2 * time.Minute
	// resumeWait is how long a session may stay limited after continue
	// before the operator is told.
	resumeWait = 10 * time.Minute
	// farReset is how far off a reset is alerted instead of awaited.
	farReset = 24 * time.Hour
)

// LimitStep is what a session stopped on a usage limit calls for now.
type LimitStep int

// The limit steps.
const (
	// NoLimitStep: nothing to do.
	NoLimitStep LimitStep = iota
	// LimitResume: type continue, the reset having passed.
	LimitResume
	// LimitFar: alert once that the reset is more than a day away.
	LimitFar
	// LimitStuck: alert once that the session is still limited after continue.
	LimitStuck
)

// ResetNote names a mark kept for one reset, such as resumed-for=<resets_at>.
func ResetNote(prefix string, s Session) string {
	return prefix + "=" + strconv.FormatInt(s.ResetsAt, 10)
}

// Limit is the step, and its notice parts, that a live session at a usage limit
// calls for at now. The caller has checked the session is not at a hard
// stop. With the reset unknown, a session still limited is told to continue
// every ProbeEvery, from when it was first seen limited or its last
// continue.
func Limit(s Session, now time.Time) (LimitStep, control.Parts) {
	if !s.Live || s.Unknown || s.WindowID == "" || !s.Limited && !s.Waiting {
		return NoLimitStep, control.Parts{}
	}
	if s.ResetsAt <= 0 {
		from := s.LimitedSince
		if s.ResumeAt.After(from) {
			from = s.ResumeAt
		}
		if s.Limited && !from.IsZero() && now.Sub(from) >= ProbeEvery {
			return LimitResume, resumeNote("continue; the reset is unknown")
		}
		return NoLimitStep, control.Parts{}
	}
	reset := time.Unix(s.ResetsAt, 0)
	switch {
	case reset.Sub(now) > farReset:
		if s.FarNoted || s.LimitAsked {
			return NoLimitStep, control.Parts{}
		}
		return LimitFar, control.NoticeOf(control.NoticeSession,
			fmt.Sprintf("%s has a usage limit resetting more than 24 hours away (%s).", s.Name, reset.UTC().Format(time.RFC3339)),
			"It waits without typing.", "")
	case s.ResumeAt.IsZero() && !now.Before(reset.Add(ResumeDelay)):
		return LimitResume, resumeNote("continue; " + ResetNote("resumed-for", s))
	case s.Limited && !s.ResumeAt.IsZero() && now.Sub(s.ResumeAt) >= resumeWait && !s.StuckNoted:
		return LimitStuck, control.NoticeOf(control.NoticeSession,
			s.Name+" is still limited 10 minutes after continue.", ResetNote("resumed-for", s), "")
	}
	return NoLimitStep, control.Parts{}
}

// resumeNote is a resume's log line, in the lead of parts no one is sent.
func resumeNote(line string) control.Parts { return control.Parts{Lead: line} }
