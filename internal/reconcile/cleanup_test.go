package reconcile

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/dinoderek/engine/internal/control"
)

// cleaned is t with a cleanup report, naming left if set.
func cleaned(t Item, left string) Item {
	t.Cleaned = &control.Update{Kind: control.Cleaned, Left: left}
	return t
}

// resetPending is a session waiting on a usage limit's reset.
func resetPending() Session {
	s := waiting(0)
	s.ResetsAt = unix(time.Hour)
	return s
}

// at is s run in a worktree on a branch, as its host lists the run.
func at(s Session) Session {
	s.Worktree, s.Branch = "/w/demo-2", "task/demo-2"
	return s
}

// A merged task's session gets a turn to clean up. It is released once idle
// after reporting it, or at CleanupCap if still in a turn then; without a
// report, once idle CleanupWait after the merge or once its window is gone,
// and a turn running past CleanupCap is noticed. A done plan uses the same
// rule.
func TestAfterMerge(t *testing.T) {
	merged := func(s Session, d time.Duration) Item { return mergedAt(with(task(2, "done"), at(s)), d) }
	limited := waiting(time.Minute)
	limited.Limited = true
	for _, tc := range []struct {
		name string
		v    View
		want []string
	}{
		{"cleaned and idle: released at once", view(plan("planned"), cleaned(merged(waiting(0), time.Minute), "")), []string{"release t2 a2"}},
		{"cleaned with leftovers: released, the leftover noted on the thread", view(plan("planned"), cleaned(merged(waiting(0), time.Minute), "a volume")), []string{"notice t2 cleaned/a2", "release t2 a2"}},
		{"cleaned, still in its turn: waits", view(plan("planned"), cleaned(merged(working(), CleanupCap-time.Second), "")), nil},
		{"cleaned, still in its turn at the cap: released, telling the operator", view(plan("planned"), cleaned(merged(working(), CleanupCap), "")), []string{"release t2 a2 cleaned-busy/a2"}},
		{"cleaned, limited at the cap: released, telling the operator", view(plan("planned"), cleaned(merged(limited, CleanupCap), "")), []string{"release t2 a2 cleaned-busy/a2"}},
		{"a done plan releases a cleaned session still in its turn at the cap, then stops", view(plan("done"), cleaned(merged(working(), CleanupCap), "")), []string{"release t2 a2 cleaned-busy/a2", "stop p1"}},
		{"not cleaned, waiting on a limit reset at the wait: waits", view(plan("planned"), merged(resetPending(), CleanupWait)), nil},
		{"cleaned, window gone: released", view(plan("planned"), cleaned(merged(gone(), time.Minute), "")), []string{"release t2 a2"}},
		{"not cleaned, idle, within the wait: waits", view(plan("planned"), merged(waiting(StallWait), CleanupWait-time.Second)), nil},
		{"not cleaned, idle at the wait: released, telling the operator", view(plan("planned"), merged(waiting(0), CleanupWait)), []string{"release t2 a2 uncleaned/a2"}},
		{"not cleaned, window gone: released at once, telling the operator", view(plan("planned"), merged(gone(), 0)), []string{"release t2 a2 uncleaned/a2"}},
		{"not cleaned, in a turn before the cap: waits", view(plan("planned"), merged(working(), CleanupCap-time.Second)), nil},
		{"not cleaned, in a turn at the cap: noticed, not released", view(plan("planned"), merged(working(), CleanupCap)), []string{"notice t2 cleanup-busy/a2"}},
		{"not cleaned, limited at the cap: noticed", view(plan("planned"), merged(limited, CleanupCap)), []string{"notice t2 cleanup-busy/a2"}},
		{"released already: nothing", view(plan("planned"), ended(merged(gone(), time.Hour))), nil},
		{"unknown: nothing", view(plan("planned"), merged(Session{Unknown: true}, time.Hour)), nil},
		{"a done plan releases a cleaned session, then stops", view(plan("done"), cleaned(merged(waiting(0), time.Minute), "")), []string{"release t2 a2", "stop p1"}},
		{"a done plan waits for a merged session to clean up", view(plan("done"), merged(waiting(0), time.Minute)), nil},
		{"a done plan keeps coordinating past the cap", view(plan("done"), merged(working(), CleanupCap)), []string{"notice t2 cleanup-busy/a2"}},
		{"a done plan releases a gone merged session, then stops", view(plan("done"), merged(gone(), 0)), []string{"release t2 a2 uncleaned/a2", "stop p1"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			acts := Decide(tc.v)
			var got []string
			for _, a := range acts {
				if a.Item != "t2" && a.Kind != Stop {
					continue // the planned plan's own step once its tasks are done
				}
				line := show(a)
				if a.Kind == Release && a.Key != "" {
					line += " " + a.Key
				}
				got = append(got, line)
			}
			if strings.Join(got, "\n") != strings.Join(tc.want, "\n") {
				t.Errorf("actions:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(tc.want, "\n"))
			}
		})
	}
}

// parts is a's notice parts, failing the test when they are not a notice's:
// no kind, no lead, a lead over the limit, or a text that is not their join.
func parts(t *testing.T, a Action, kind string) control.Parts {
	t.Helper()
	p := a.Parts
	if p.Notice != kind || p.Lead == "" || utf8.RuneCountInString(p.Lead) > control.LeadRunes || a.Text != control.JoinParts(p) {
		t.Fatalf("action %+v: parts %+v, want kind %s, a lead within %d, and the text their join", a, p, kind, control.LeadRunes)
	}
	return p
}

// The operator's notices name what to look at, and a done task's release
// runs the repo's own teardown.
func TestAfterMergeTexts(t *testing.T) {
	first := func(v View) []Action { return Decide(v)[:1] }
	uncleaned := first(view(plan("planned"), mergedAt(with(task(2, "done"), at(background(0))), CleanupWait)))
	p := parts(t, uncleaned[0], control.NoticeSession)
	if !uncleaned[0].Done || p.Lead != "demo-2 was released without confirming cleanup after t2 merged." ||
		p.Detail != "host devbox, worktree /w/demo-2, branch task/demo-2\n\nA background job was still running." {
		t.Errorf("uncleaned release %+v", uncleaned)
	}
	left := first(view(plan("planned"), cleaned(mergedAt(with(task(2, "done"), waiting(0)), time.Minute), "a volume")))
	p = parts(t, left[0], control.NoticeCleanup)
	if left[0].Kind != Notice || !left[0].Thread || left[0].Key != "cleaned/a2" ||
		p.Lead != "demo-2 cleaned up after t2 merged, but left something on host devbox." || p.Detail != "a volume" {
		t.Errorf("left notice %+v", left)
	}
	busy := first(view(plan("planned"), mergedAt(with(task(2, "done"), working()), CleanupCap)))
	p = parts(t, busy[0], control.NoticeSession)
	if len(busy) != 1 || busy[0].Thread || p.Lead != "demo-2 on host devbox is still in a turn 30m0s after t2 merged, without confirming cleanup." ||
		p.Detail != "It is released once it goes idle." {
		t.Errorf("cap notice %+v", busy)
	}
	cleanedBusy := first(view(plan("planned"), cleaned(mergedAt(with(task(2, "done"), working()), CleanupCap), "")))
	p = parts(t, cleanedBusy[0], control.NoticeSession)
	if cleanedBusy[0].Kind != Release || !cleanedBusy[0].Done || p.Lead != "demo-2 was released still in a turn 30m0s after t2 merged, after reporting its cleanup." {
		t.Errorf("cap release after a report %+v", cleanedBusy)
	}
	busyLeft := Decide(view(plan("planned"), cleaned(mergedAt(with(task(2, "done"), working()), CleanupCap), "a volume")))[:2]
	if len(busyLeft) != 2 || busyLeft[0].Kind != Notice || !busyLeft[0].Thread || busyLeft[1].Key != "cleaned-busy/a2" || busyLeft[1].Thread {
		t.Fatalf("cap release with leftovers %+v", busyLeft)
	}
	if left, busy := parts(t, busyLeft[0], control.NoticeCleanup), parts(t, busyLeft[1], control.NoticeSession); left.Detail != "a volume" || strings.Contains(busy.Lead, "a volume") {
		t.Errorf("the leftover is the thread note's, not the release's: %+v, %+v", left, busy)
	}
	unknown := first(view(plan("planned"), mergedAt(with(task(2, "done"), gone()), 0)))
	if len(unknown) != 1 || !strings.Contains(unknown[0].Text, "worktree unknown, branch unknown") {
		t.Errorf("a release with no run listed %+v", unknown)
	}
	headed := mergedAt(with(task(2, "done"), at(waiting(0))), time.Minute)
	headed.MergedHead = "3f2c"
	if got := first(view(plan("planned"), cleaned(headed, ""))); len(got) != 1 || got[0].Kind != Release || got[0].Head != "3f2c" {
		t.Errorf("a done task's release %+v, want it to carry the merged head", got)
	}
	planner := first(view(with(plan("done"), waiting(0))))
	if len(planner) != 1 || planner[0].Kind != Release || planner[0].Done {
		t.Errorf("the planner's release %+v, want one that is not a done task's", planner)
	}
}

// A cleanup turn stopped on a usage limit is resumed after its reset, in a
// planned plan and a done one, rather than waited on for ever.
func TestAfterMergeResumesALimitedTurn(t *testing.T) {
	limited := working()
	limited.Limited, limited.ResetsAt = true, unix(-time.Hour)
	waitingReset := waiting(time.Hour)
	waitingReset.ResetsAt = unix(-time.Hour)
	for name, s := range map[string]Session{"limited": limited, "waiting on a reset": waitingReset} {
		for _, root := range []string{"planned", "done"} {
			t.Run(name+" in a "+root+" plan", func(t *testing.T) {
				acts := Decide(view(plan(root), mergedAt(with(task(2, "done"), s), CleanupCap+time.Hour)))
				if len(acts) == 0 || acts[0].Kind != Resume || acts[0].Item != "t2" {
					t.Fatalf("actions:\n%s\nwant a resume of t2 first", shows(acts))
				}
				for _, a := range acts {
					if a.Kind == Release || a.Kind == Stop {
						t.Errorf("a resumed turn was released or coordination stopped:\n%s", shows(acts))
					}
				}
			})
		}
	}
}
