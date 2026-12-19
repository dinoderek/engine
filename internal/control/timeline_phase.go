package control

import (
	"cmp"
	"slices"
	"strconv"
	"time"
)

// The phases of a task's timeline, highest precedence first: when spans
// overlap, the phase is the highest of theirs. PhaseCleanup is any span after
// the task's delivery, and PhaseGap a stretch inside the timeline no span
// covers: nothing recorded says what happened then.
const (
	PhaseOperator  = "operator"
	PhaseLimited   = "limited"
	PhaseReviewing = "reviewing"
	PhaseGating    = "gating"
	PhaseCI        = "ci"
	PhaseQueued    = "queued"
	PhaseIdle      = "idle"
	PhaseWorking   = "working"
	PhaseCleanup   = "cleanup"
	PhaseGap       = "gap"
)

// phaseOrder ranks the phases a span gives, highest first.
var phaseOrder = []string{PhaseOperator, PhaseLimited, PhaseReviewing, PhaseGating, PhaseCI, PhaseQueued, PhaseIdle, PhaseWorking}

// spanPhases are the phases of the kinds of event that are spans.
var spanPhases = map[string]string{
	EventQuestion: PhaseOperator, EventLimited: PhaseLimited, EventReview: PhaseReviewing, EventReviewer: PhaseReviewing, EventGate: PhaseGating,
	EventCI: PhaseCI, "merge-request": PhaseQueued, KindIntegrateRequest: PhaseQueued, KindFinalAsk: PhaseQueued,
	EventIdle: PhaseIdle, EventDispatch: PhaseWorking, EventRetry: PhaseWorking, EventMove: PhaseWorking,
}

// TimelinePhase is one stretch of a task's timeline in one phase. Open is
// set on the last when a span in it runs on at the time of the read.
type TimelinePhase struct {
	Phase string    `json:"phase"`
	From  time.Time `json:"from"`
	To    time.Time `json:"to"`
	Open  bool      `json:"open,omitempty"`
}

// sourceOrder orders events of one time: the server's own before what
// other sources say of them.
var sourceOrder = []string{SourceAttempt, SourceUpdate, SourceReview, SourceGitHub}

// SortEvents orders events by time, then source (sourceOrder, then by name),
// then source ID with its numbers compared as numbers.
func SortEvents(events []TimelineEvent) {
	rank := func(s string) int {
		if i := slices.Index(sourceOrder, s); i >= 0 {
			return i
		}
		return len(sourceOrder)
	}
	slices.SortStableFunc(events, func(a, b TimelineEvent) int {
		return cmp.Or(a.At.Compare(b.At), cmp.Compare(rank(a.Source), rank(b.Source)), cmp.Compare(a.Source, b.Source),
			naturalCompare(a.SourceID, b.SourceID))
	})
}

// naturalCompare compares a and b with each run of digits as a number.
func naturalCompare(a, b string) int {
	for a != "" && b != "" {
		da, db := digits(a), digits(b)
		var c int
		if da > 0 && db > 0 {
			na, _ := strconv.ParseUint(a[:da], 10, 64)
			nb, _ := strconv.ParseUint(b[:db], 10, 64)
			c = cmp.Or(cmp.Compare(na, nb), cmp.Compare(da, db))
			a, b = a[da:], b[db:]
		} else {
			c = cmp.Compare(a[0], b[0])
			a, b = a[1:], b[1:]
		}
		if c != 0 {
			return c
		}
	}
	return cmp.Compare(len(a), len(b))
}

// digits is the length of the run of digits s starts with.
func digits(s string) int {
	n := 0
	for n < len(s) && s[n] >= '0' && s[n] <= '9' {
		n++
	}
	return n
}

// span is one event's stretch in its phase; open runs to the close.
type span struct {
	phase    string
	from, to time.Time
	open     bool
}

// Phases are the stretches of a timeline, its events in order, from its
// first span's start to its close: now while the task is unfinished, else
// its last event that is not bookkeeping. An open span runs to the close. After delivered, the
// task's delivery or zero, every covered stretch is PhaseCleanup.
func Phases(events []TimelineEvent, finished bool, delivered, now time.Time) []TimelinePhase {
	spans, closeAt := spansOf(events, finished, now)
	if len(spans) == 0 {
		return nil
	}
	cuts := []time.Time{closeAt}
	start := closeAt
	for _, s := range spans {
		cuts = append(cuts, s.from, s.to)
		if s.from.Before(start) {
			start = s.from
		}
	}
	if !delivered.IsZero() {
		cuts = append(cuts, delivered)
	}
	slices.SortFunc(cuts, func(a, b time.Time) int { return a.Compare(b) })
	cuts = slices.CompactFunc(cuts, func(a, b time.Time) bool { return a.Equal(b) })
	var out []TimelinePhase
	for i := 0; i+1 < len(cuts); i++ {
		from, to := cuts[i], cuts[i+1]
		if from.Before(start) || to.After(closeAt) {
			continue
		}
		phase, open := phaseAt(spans, from, to)
		if phase != PhaseGap && !delivered.IsZero() && !from.Before(delivered) {
			phase = PhaseCleanup
		}
		if n := len(out); n > 0 && out[n-1].Phase == phase {
			out[n-1].To, out[n-1].Open = to, open
			continue
		}
		out = append(out, TimelinePhase{Phase: phase, From: from, To: to, Open: open})
	}
	return out
}

// bookkeeping are the kinds of event that record the server's own work on
// a timeline, not the task's: a finished task's timeline closes before them.
var bookkeeping = []string{EventGitHubFetched, EventGitHubFailed, EventGitHubAbandons, EventReviewAudited, EventReviewAuditFailed,
	EventArchived, EventArchivePartial, EventArchiveFailed, EventArchiveAbandoned, EventArchiveMissing, EventRunSummary}

// spansOf are the events' spans, and the timeline's close.
func spansOf(events []TimelineEvent, finished bool, now time.Time) ([]span, time.Time) {
	closeAt := now
	if finished {
		closeAt = time.Time{}
		for _, e := range events {
			if !slices.Contains(bookkeeping, e.Kind) {
				closeAt = latest(closeAt, latest(e.At, e.End))
			}
		}
	}
	var spans []span
	for _, e := range events {
		phase, ok := spanPhases[e.Kind]
		if !ok || e.At.After(closeAt) || !e.Open && e.End.IsZero() {
			continue
		}
		to := e.End
		if e.Open || to.After(closeAt) {
			to = closeAt
		}
		if to.After(e.At) {
			spans = append(spans, span{phase: phase, from: e.At, to: to, open: e.Open && !finished})
		}
	}
	return spans, closeAt
}

func latest(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

// phaseAt is the highest phase of the spans covering [from, to), or
// PhaseGap, and whether one of them is open and runs to its end.
func phaseAt(spans []span, from, to time.Time) (string, bool) {
	best, open := len(phaseOrder), false
	for _, s := range spans {
		if s.from.After(from) || s.to.Before(to) {
			continue
		}
		if r := slices.Index(phaseOrder, s.phase); r < best {
			best = r
		}
		open = open || s.open && s.to.Equal(to)
	}
	if best == len(phaseOrder) {
		return PhaseGap, false
	}
	return phaseOrder[best], open
}

// PhaseOf is the phase of the stretch that holds at, or empty outside them.
func PhaseOf(phases []TimelinePhase, at time.Time) string {
	for i, p := range phases {
		if !at.Before(p.From) && (at.Before(p.To) || i == len(phases)-1 && at.Equal(p.To)) {
			return p.Phase
		}
	}
	return ""
}
