package control

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

// minute is the time m minutes into the phase tests' day.
func minute(m int) time.Time {
	return time.Date(2026, 11, 7, 9, 0, 0, 0, time.UTC).Add(time.Duration(m) * time.Minute)
}

// spanEvent is an event of kind from minute from to minute to; a to of -1
// is still open.
func spanEvent(kind string, from, to int) TimelineEvent {
	e := TimelineEvent{Source: "test", SourceID: fmt.Sprintf("%s/%d", kind, from), Kind: kind, At: minute(from)}
	if to < 0 {
		e.Open = true
	} else {
		e.End = minute(to)
	}
	return e
}

// render is phases as "phase from-to" in minutes, open ones marked.
func render(phases []TimelinePhase) string {
	var parts []string
	for _, p := range phases {
		s := fmt.Sprintf("%s %d-%d", p.Phase, int(p.From.Sub(minute(0)).Minutes()), int(p.To.Sub(minute(0)).Minutes()))
		if p.Open {
			s += " open"
		}
		parts = append(parts, s)
	}
	return strings.Join(parts, ", ")
}

func TestPhasesTakeTheHighestOfOverlappingSpansAndShowGaps(t *testing.T) {
	t.Parallel()
	events := []TimelineEvent{
		spanEvent(EventDispatch, 0, 30), // the first session dies at 30
		spanEvent(EventIdle, 5, 10),
		spanEvent(EventGate, 12, 20),
		spanEvent(EventReview, 15, 25), // overlaps the gates: reviewing wins
		spanEvent(EventRetry, 40, 100), // nothing covers 30 to 40
		spanEvent(EventQuestion, 45, 50),
		spanEvent(EventLimited, 48, 55), // the operator outranks a limit
		spanEvent("merge-request", 60, 80),
		spanEvent(EventCI, 62, 70), // CI outranks the queue
		spanEvent(EventIdle, 61, 90),
		{Source: "test", SourceID: "merged", Kind: MergeMerged, At: minute(80)},
	}
	got := render(Phases(events, true, minute(80), minute(500)))
	want := "working 0-5, idle 5-10, working 10-12, gating 12-15, reviewing 15-25, working 25-30, gap 30-40, working 40-45, " +
		"operator 45-50, limited 50-55, working 55-60, queued 60-62, ci 62-70, queued 70-80, cleanup 80-100"
	if got != want {
		t.Fatalf("phases\n got %s\nwant %s", got, want)
	}
}

func TestOpenSpansRunToNowWhileTheTaskIsUnfinished(t *testing.T) {
	t.Parallel()
	events := []TimelineEvent{spanEvent(EventDispatch, 0, -1), spanEvent(EventReview, 10, 20), spanEvent(EventQuestion, 30, -1)}
	if got, want := render(Phases(events, false, time.Time{}, minute(40))), "working 0-10, reviewing 10-20, working 20-30, operator 30-40 open"; got != want {
		t.Fatalf("unfinished\n got %s\nwant %s", got, want)
	}
	// A finished task's open spans stop at its last event, and none is open.
	events = append(events, TimelineEvent{Source: "test", SourceID: "s", Kind: "state", At: minute(35)})
	if got, want := render(Phases(events, true, time.Time{}, minute(40))), "working 0-10, reviewing 10-20, working 20-30, operator 30-35"; got != want {
		t.Fatalf("finished\n got %s\nwant %s", got, want)
	}
}

func TestATimelineWithoutSpansHasNoPhases(t *testing.T) {
	t.Parallel()
	events := []TimelineEvent{{Source: "test", SourceID: "1", Kind: "created", At: minute(0)}, spanEvent(EventReview, 5, 5)}
	if got := Phases(events, true, time.Time{}, minute(10)); got != nil {
		t.Fatalf("phases of points: %+v", got)
	}
}

func TestEventsOfOneTimeAreOrderedBySourceThenNumberedID(t *testing.T) {
	t.Parallel()
	at := minute(1)
	ev := func(source, id string) TimelineEvent { return TimelineEvent{Source: source, SourceID: id, At: at} }
	events := []TimelineEvent{ev("summary", "lane/2"), ev(SourceGitHub, "push/9"), ev(SourceUpdate, "100"), ev("audit", "x"),
		ev(SourceUpdate, "99"), ev(SourceAttempt, "a10/session"), ev(SourceAttempt, "a9/session"), ev(SourceReview, "v3"),
		{Source: SourceUpdate, SourceID: "1", At: minute(0)}}
	SortEvents(events)
	var got []string
	for _, e := range events {
		got = append(got, e.Source+":"+e.SourceID)
	}
	want := []string{"update:1", "attempt:a9/session", "attempt:a10/session", "update:99", "update:100", "review:v3",
		"github:push/9", "audit:x", "summary:lane/2"}
	if !slices.Equal(got, want) {
		t.Fatalf("order\n got %v\nwant %v", got, want)
	}
}

func TestNaturalCompareComparesDigitRunsAsNumbers(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		a, b string
		want int
	}{
		{"a9", "a10", -1}, {"a10", "a9", 1}, {"v3.2", "v3.10", -1}, {"x", "x", 0}, {"x", "xy", -1},
		{"007", "7", 1}, {"a", "1", 1}, {"ci/5/2", "ci/5/10", -1},
	} {
		if got := naturalCompare(c.a, c.b); got != c.want {
			t.Errorf("naturalCompare(%q, %q) = %d, want %d", c.a, c.b, got, c.want)
		}
	}
}

func TestPhaseOfIsTheStretchStartingAtOrHoldingATime(t *testing.T) {
	t.Parallel()
	phases := []TimelinePhase{{Phase: PhaseWorking, From: minute(0), To: minute(10)}, {Phase: PhaseQueued, From: minute(10), To: minute(20)}}
	for at, want := range map[int]string{-1: "", 0: PhaseWorking, 9: PhaseWorking, 10: PhaseQueued, 20: PhaseQueued, 21: ""} {
		if got := PhaseOf(phases, minute(at)); got != want {
			t.Errorf("PhaseOf(%d) = %q, want %q", at, got, want)
		}
	}
}

func TestEndedSpellsAreTheSpellsAnAttemptLeft(t *testing.T) {
	t.Parallel()
	idle, limited := minute(1), minute(2)
	before := Attempt{ID: "a4", Item: "t3", IdleSince: idle, LimitedSince: limited}
	for name, c := range map[string]struct {
		after Attempt
		want  []string
	}{
		"both go on":     {Attempt{IdleSince: idle, LimitedSince: limited}, nil},
		"idle ends":      {Attempt{LimitedSince: limited}, []string{"a4/idle/" + nanos(idle)}},
		"both end":       {Attempt{}, []string{"a4/idle/" + nanos(idle), "a4/limited/" + nanos(limited)}},
		"a new spell":    {Attempt{IdleSince: minute(5), LimitedSince: limited}, []string{"a4/idle/" + nanos(idle)}},
		"none to end at": {Attempt{}, nil},
		"ended at once":  {Attempt{}, nil},
	} {
		at, now := before, minute(9)
		switch name {
		case "none to end at":
			at = Attempt{ID: "a4"}
		case "ended at once":
			now = idle
			at.LimitedSince = time.Time{}
		}
		var got []string
		for _, e := range endedSpells("t3", at, c.after, now) {
			if !e.End.Equal(now) || e.Task != "t3" || e.Attempt != "a4" {
				t.Errorf("%s: %+v", name, e)
			}
			got = append(got, e.SourceID)
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: spells %v, want %v", name, got, c.want)
		}
	}
}

func TestAFinishedTimelineClosesBeforeTheArchivesLaterEvents(t *testing.T) {
	t.Parallel()
	events := []TimelineEvent{spanEvent(EventDispatch, 0, 30)}
	for i, kind := range []string{EventArchived, EventArchivePartial, EventArchiveFailed, EventArchiveAbandoned, EventArchiveMissing, EventRunSummary} {
		events = append(events, TimelineEvent{Source: SourceArchive, SourceID: kind, Kind: kind, At: minute(60 + i)})
	}
	if got, want := render(Phases(events, true, time.Time{}, minute(500))), "working 0-30"; got != want {
		t.Fatalf("phases\n got %s\nwant %s", got, want)
	}
}
