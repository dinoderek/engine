package control

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

var slotsFrom = time.Date(2026, 11, 7, 0, 0, 0, 0, time.UTC)

// hour is h hours into a test's ten-hour period.
func hour(h float64) time.Time { return slotsFrom.Add(time.Duration(h * float64(time.Hour))) }

// ran is a session from from to to.
func ran(id string, from, to float64) ProgressSession {
	return ProgressSession{Attempt: id, Started: hour(from), From: hour(max(from, 0)), To: hour(min(to, 10))}
}

// drawn is a host's rows as text: each row's sessions, then its empty
// stretches with their reasons, in hours.
func drawn(h ProgressHost) []string {
	at := func(t time.Time) string { return fmt.Sprint(t.Sub(slotsFrom).Hours()) }
	var out []string
	for _, r := range h.Rows {
		var parts []string
		for _, s := range r.Sessions {
			parts = append(parts, s.Attempt)
		}
		for _, e := range r.Empty {
			parts = append(parts, at(e.From)+"-"+at(e.To)+":"+e.Code)
		}
		if r.Extra {
			parts = append([]string{"+"}, parts...)
		}
		out = append(out, strings.Join(parts, " "))
	}
	return out
}

func drawHost(sessions []ProgressSession, used []SlotUse) []string {
	p := &periodReport{from: hour(0), to: hour(10)}
	hosts := p.hosts(map[string][]ProgressSession{"mac": sessions}, map[string][]SlotUse{"mac": used})
	if len(hosts) == 0 {
		return nil
	}
	return drawn(hosts[0])
}

func idleAt(at float64, slots int, code string) SlotUse {
	u := SlotUse{Host: "mac", At: hour(at), Slots: slots}
	if code != "" {
		u.Idle = &SlotIdle{Code: code}
	}
	return u
}

func TestSessionsTakeTheFirstFreeRowOfTheirHost(t *testing.T) {
	t.Parallel()
	two := []SlotUse{idleAt(-1, 2, IdleNothingReady)}
	for _, tt := range []struct {
		name     string
		sessions []ProgressSession
		used     []SlotUse
		want     []string
	}{
		{"back to back share a row", []ProgressSession{ran("a1", 0, 4), ran("a2", 4, 10)}, two,
			[]string{"a1 a2", "0-10:nothing-ready"}},
		{"overlapping take two", []ProgressSession{ran("a1", 0, 5), ran("a2", 4, 8), ran("a3", 6, 10)}, two,
			[]string{"a1 a3 5-6:nothing-ready", "a2 0-4:nothing-ready 8-10:nothing-ready"}},
		{"a session past the slots takes an extra row, which is never empty for a reason",
			[]ProgressSession{ran("a1", 0, 9), ran("a2", 1, 9), ran("a3", 2, 3)}, two,
			[]string{"a1 9-10:nothing-ready", "a2 0-1:nothing-ready 9-10:nothing-ready", "+ a3"}},
		{"one crossing both ends fills its row", []ProgressSession{ran("a1", -5, 20)}, []SlotUse{idleAt(-1, 1, "")},
			[]string{"a1"}},
		{"no history leaves every reason unrecorded", []ProgressSession{ran("a1", 2, 4)}, nil,
			[]string{"a1 0-2:unrecorded 4-10:unrecorded"}},
		{"history that starts in the period", []ProgressSession{ran("a1", 1, 2)}, []SlotUse{idleAt(5, 1, IdleUsageLimit)},
			[]string{"a1 0-1:unrecorded 2-5:unrecorded 5-10:usage-limit"}},
		{"every reason, each until the next", nil, []SlotUse{idleAt(-1, 1, IdleNothingReady), idleAt(2, 1, IdleNoHeavySlot), idleAt(3, 1, IdleUsageLimit),
			idleAt(4, 1, IdlePaused), idleAt(5, 1, IdleUnreachable), idleAt(6, 1, IdleOther), idleAt(7, 1, "")},
			[]string{"0-2:nothing-ready 2-3:no-heavy-slot 3-4:usage-limit 4-5:paused 5-6:unreachable 6-7:other 7-10:in-use"}},
		{"a reason that holds across records is one stretch", nil, []SlotUse{idleAt(0, 1, IdlePaused), idleAt(3, 1, IdlePaused)},
			[]string{"0-10:paused"}},
		{"slots added and taken away", nil, []SlotUse{idleAt(0, 1, IdleNothingReady), idleAt(4, 2, IdleNothingReady), idleAt(8, 1, IdleNothingReady)},
			[]string{"0-10:nothing-ready", "0-4:no-slot 4-8:nothing-ready 8-10:no-slot"}},
		{"an unread host whose slots are unknown keeps its reason", []ProgressSession{ran("a1", 0, 1)},
			[]SlotUse{{At: hour(-1), Unread: true, Idle: &SlotIdle{Code: IdleOther}}, idleAt(6, 1, IdlePaused)},
			[]string{"a1 1-6:other 6-10:paused"}},
		{"a host with no slot and no session is left out", nil, []SlotUse{idleAt(0, 0, IdlePaused)}, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := drawHost(tt.sessions, tt.used); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func phasesText(phases []ProgressPhase) string {
	var out []string
	for _, p := range phases {
		s := fmt.Sprintf("%s %g-%g", p.Phase, p.From.Sub(slotsFrom).Hours(), p.To.Sub(slotsFrom).Hours())
		if p.Waiting {
			s += " waiting"
		}
		out = append(out, s)
	}
	return strings.Join(out, ", ")
}

func TestASessionWaitingToMergeHoldsNoSlot(t *testing.T) {
	t.Parallel()
	at := func(kind string, from, to float64) TimelineEvent {
		return TimelineEvent{Source: SourceUpdate, Kind: kind, At: hour(from), End: hour(to)}
	}
	for _, tt := range []struct {
		name     string
		events   []TimelineEvent
		from, to float64
		want     string
	}{
		{"its queue, and CI during it", []TimelineEvent{at(EventDispatch, 0, 9), at(EventCI, 2, 4), at("merge-request", 3, 6)}, 0, 9,
			"working 0-2, ci 2-3, ci 3-4 waiting, queued 4-6 waiting, working 6-9"},
		{"a review or a question during the wait has its slot", []TimelineEvent{at(EventDispatch, 0, 9), at(KindIntegrateRequest, 1, 8), at(EventReview, 2, 3), at(EventQuestion, 5, 6)}, 0, 9,
			"working 0-1, queued 1-2 waiting, reviewing 2-3, queued 3-5 waiting, operator 5-6, queued 6-8 waiting, working 8-9"},
		{"a finalisation turn is waited for in its slot", []TimelineEvent{at(EventDispatch, 0, 5), at(KindFinalAsk, 1, 4)}, 0, 5,
			"working 0-1, queued 1-4, working 4-5"},
		{"clipped to the session", []TimelineEvent{at(EventDispatch, 0, 9), at("merge-request", 1, 8)}, 2, 7, "queued 2-7 waiting"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			SortEvents(tt.events)
			tl := Timeline{Events: tt.events, Phases: Phases(tt.events, true, time.Time{}, hour(10))}
			if got := phasesText(sessionPhases(tl, hour(tt.from), hour(tt.to))); got != tt.want {
				t.Errorf("got  %s\nwant %s", got, tt.want)
			}
		})
	}
	// An open request waits until now.
	open := []TimelineEvent{{Source: SourceAttempt, Kind: EventDispatch, At: hour(0), Open: true}, {Source: SourceUpdate, Kind: "merge-request", At: hour(1), Open: true}}
	tl := Timeline{Events: open, Phases: Phases(open, false, time.Time{}, hour(10))}
	if got := phasesText(sessionPhases(tl, hour(0), hour(10))); got != "working 0-1, queued 1-10 waiting" {
		t.Error(got)
	}
}

// A report too large to send is drawn coarser, never cut: its rows still
// cover the same time.
func TestATooLargeReportIsDrawnCoarser(t *testing.T) {
	t.Parallel()
	s := ran("a1", 0, 10)
	for m := range 600 {
		phase, from := PhaseWorking, hour(0).Add(time.Duration(m)*time.Minute)
		if m%2 == 1 {
			phase = PhaseGating
		}
		s.Phases = append(s.Phases, ProgressPhase{Phase: phase, From: from, To: from.Add(time.Minute)})
		s.Steps = append(s.Steps, ProgressStep{At: from, Text: strings.Repeat("s", 80)})
	}
	r := ProgressReport{From: hour(0), To: hour(10), Hosts: []ProgressHost{{Host: "mac", Slots: 1, Rows: []ProgressRow{{Sessions: []ProgressSession{s}}}}}}
	whole := r
	if whole.coarsen(1 << 20); whole.Coarse != 0 || len(whole.Hosts[0].Rows[0].Sessions[0].Phases) != 600 {
		t.Fatalf("a report that fits was drawn coarser: %d", whole.Coarse)
	}
	const limit = 12 << 10
	r.coarsen(limit)
	got := r.Hosts[0].Rows[0].Sessions[0]
	if size := len(Encode(r)); size > limit || r.Coarse == 0 || len(got.Phases) == 0 || len(got.Steps) == 0 {
		t.Fatalf("%d bytes, coarse %d, %d phases, %d steps", size, r.Coarse, len(got.Phases), len(got.Steps))
	}
	if !got.Phases[0].From.Equal(hour(0)) || !got.Phases[len(got.Phases)-1].To.Equal(hour(10)) ||
		!slices.IsSortedFunc(got.Phases, func(a, b ProgressPhase) int { return a.To.Compare(b.From) }) {
		t.Errorf("the phases no longer cover the session: %s", phasesText(got.Phases))
	}
}

func TestJoinKeepsTheLongerStretchsName(t *testing.T) {
	t.Parallel()
	in := []ProgressPhase{{Phase: "a", From: hour(0), To: hour(1)}, {Phase: "b", From: hour(1), To: hour(4)}, {Phase: "c", From: hour(4), To: hour(4.5)}, {Phase: "d", From: hour(5), To: hour(9)}}
	if got := phasesText(join(in, 2*time.Hour)); got != "b 0-4.5, d 5-9" {
		t.Error(got)
	}
}
