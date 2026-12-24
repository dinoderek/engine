package cli

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

// seedProgress gives s a day of two hosts' work before now: tasks finished,
// running and waiting to merge, with steps, review and gates, an open
// question, slots empty for a reason, and a task finished four days ago.
func seedProgress(t *testing.T, s *controlStack) {
	t.Helper()
	now := s.clock.now()
	ago := func(h float64) time.Time { return now.Add(-time.Duration(h * float64(time.Hour))) }
	coordinator := control.Actor{Name: "coordinator", Role: "coordinator"}
	err := s.service.Store.Write(t.Context(), func(tx *control.Tx) error {
		tx.PutItem(control.Item{ID: "r101", Kind: "repo", Slug: "owner/demo", Title: "Demo"})
		tx.PutItem(control.Item{ID: "p102", Kind: "plan", Repo: "r101", Title: "Merge low-risk work without testing it again", State: "running", Version: 1})
		// The updates are numbered in the order of their times.
		type posted struct {
			at         time.Time
			task, kind string
			body       string
		}
		var posts []posted
		for i, w := range []struct {
			title, host string
			start, end  float64 // hours ago; an end of 0 is still running
		}{
			{"Settle old questions", "mac", 100, 97}, {"Queue clean heads first", "mac", 23, 17}, {"Say why a head was tested again", "devbox", 21, 18.5},
			{"Skip the gate of a clean head", "mac", 16, 9}, {"Record what was skipped", "devbox", 12, 11.8}, {"Show it on the page", "mac", 6, 0},
		} {
			id, attempt := fmt.Sprintf("t%d", 110+i), fmt.Sprintf("a%d", 120+i)
			item := control.Item{ID: id, Kind: "task", Repo: "r101", Plan: "p102", Title: w.title, State: "running", Attempt: attempt, Version: 1}
			at := control.Attempt{ID: attempt, Item: id, Host: w.host, Harness: "claude", State: "running", Started: ago(w.start)}
			span := func(kind string, from, to float64) {
				tx.AppendTimeline(control.TimelineEvent{Task: id, Source: control.SourceRun, SourceID: fmt.Sprintf("%s/%v", kind, from), At: ago(from), End: ago(to), Kind: kind, Attempt: attempt})
			}
			long := w.start - w.end
			span(control.EventGate, w.start-long*0.4, w.start-long*0.5)
			span(control.EventReviewer, w.start-long*0.55, w.start-long*0.75)
			posts = append(posts, posted{ago(w.start - long*0.1), id, control.KindStep, "Reading the queue"})
			if w.end > 0 {
				item.State, item.Result = "done", w.title+", done"
				at.State, at.Ended = "ended", ago(w.end)
				posts = append(posts, posted{ago(w.start - long*0.8), id, "merge-request", ""}, posted{ago(w.end), id, control.MergeMerged, ""})
			}
			tx.PutItem(item)
			tx.PutAttempt(at)
		}
		for len(posts) > 0 {
			first := 0
			for i, p := range posts {
				if p.at.Before(posts[first].at) {
					first = i
				}
			}
			p := posts[first]
			posts = append(posts[:first], posts[first+1:]...)
			tx.AppendUpdate(coordinator, control.Request{ID: p.task}, p.kind, p.body, p.at)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range []struct {
		ago  float64
		uses []control.SlotUse
	}{
		{15, []control.SlotUse{{Host: "devbox", Slots: 1, Idle: &control.SlotIdle{Code: control.IdleNothingReady}}, {Host: "mac", Slots: 2, Busy: 1, Idle: &control.SlotIdle{Code: control.IdleNoHeavySlot, Detail: "t115 needs one"}}}},
		{5, []control.SlotUse{{Host: "devbox", Slots: 1, Paused: true, Idle: &control.SlotIdle{Code: control.IdlePaused}}, {Host: "mac", Slots: 2, Busy: 1, Idle: &control.SlotIdle{Code: control.IdleNothingReady}}}},
	} {
		then := s.service
		then.Now = func() time.Time { return ago(u.ago) }
		if err := then.SawSlots(u.uses); err != nil {
			t.Fatal(err)
		}
	}
}

// TestProgressPageInBrowser shows the Progress page over the real server in
// both themes, at a desktop's and a phone's width, changes its period, opens a
// task from its bar and switches the steps on.
func TestProgressPageInBrowser(t *testing.T) {
	t.Parallel()
	path, ok := findBrowser()
	if !ok {
		t.Skip("no Chromium-family browser is installed")
	}
	s := newControlStack(t)
	seedProgress(t, s)
	d := startDashboard(t, s)
	b := launchBrowser(t, path)
	shots := os.Getenv(screenshotsVar)
	if shots == "" {
		shots = t.TempDir()
	}
	const ready = "document.querySelectorAll('.slot-bar').length === 5"
	b.viewport(1280, 900, false)
	b.navigate(d.base + "/#/progress")
	defer scheme(b, "")
	view := ledgerView{name: "progress"}
	for _, size := range []struct {
		name          string
		width, height int
		phone         bool
	}{{"desktop", 1280, 900, false}, {"phone", 390, 844, true}} {
		b.viewport(size.width, size.height, size.phone)
		for _, theme := range []string{"light", "dark"} {
			scheme(b, theme)
			at := "progress, " + theme + ", " + size.name
			b.waitFor(at, fmt.Sprintf("%s && getComputedStyle(document.body).backgroundColor === %q", ready, rgbOf(ledgerRoles[theme]["ground"])))
			report(t, ledgerProblems(at, theme, size.phone, view, audit(b, theme)))
			for _, phase := range []string{"working", "reviewing", "gating"} {
				var fill string
				b.value(fmt.Sprintf("getComputedStyle(document.querySelector('.slot-bar .fill-%s')).fill", phase), &fill)
				if want := rgbOf(ledgerRoles[theme]["phase-"+phase]); fill != want {
					t.Errorf("%s: %s is drawn in %s, want %s", at, phase, fill, want)
				}
			}
			if size.phone {
				b.do("Runtime.evaluate", map[string]any{"expression": "document.querySelectorAll('#progress details').forEach((d) => { d.open = true; })"})
				b.waitFor("the table", "document.querySelectorAll('#progress tbody tr').length > 5")
				fitsAPhone(t, b, at)
				var inner bool
				b.value("document.getElementById('slot-scroll').scrollWidth > document.getElementById('slot-scroll').clientWidth", &inner)
				if !inner {
					t.Errorf("%s: the timeline does not scroll inside itself", at)
				}
			}
			b.screenshot(shots, "progress-"+size.name+"-"+theme)
		}
	}
	scheme(b, "light")
	b.viewport(1280, 900, false)
	page := text(b, "#progress-results")
	for _, want := range []string{"4 tasks finished: 4 on main", "Queue clean heads first, done", "nothing ready", "paused", "is not recorded before"} {
		if !strings.Contains(page, want) {
			t.Errorf("the page lacks %q: %s", want, page)
		}
	}
	b.do("Runtime.evaluate", map[string]any{"expression": `{ const s = document.getElementById("progress-steps"); s.click(); }`})
	b.waitFor("the steps", "document.querySelectorAll('.slot-step').length === 5 && location.hash === '#/progress?steps=1'")
	b.screenshot(shots, "progress-steps")
	b.do("Runtime.evaluate", map[string]any{"expression": `{ const s = document.getElementById("progress-period"); s.value = "7d"; s.dispatchEvent(new Event("change")); }`})
	b.waitFor("the week", "document.querySelectorAll('.slot-bar').length === 6 && document.getElementById('progress-results').innerText.includes('5 tasks finished') && location.hash === '#/progress?period=7d&steps=1'")
	tapUntil(b, `[data-key="slot-a125"]`, "the task of the bar", "location.hash === '#/progress?period=7d&steps=1&panel=t115' && document.getElementById('panel-title').innerText.includes('Show it on the page')")
	b.screenshot(shots, "progress-panel")
	reload(b)
	b.waitFor("the link kept", "document.querySelectorAll('.slot-bar').length === 6 && document.getElementById('progress-period').value === '7d' && !document.getElementById('panel').hidden")
}
