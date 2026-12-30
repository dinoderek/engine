package reconcile

import (
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
)

func TestDecideAssist(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 7, 9, 0, 0, 0, time.UTC)
	hour, old := now.Add(-time.Hour), now.Add(-control.AssistIdleLimit)
	open := control.Assist{ID: "h1", Host: "devbox", Asked: hour, Opened: hour}
	pending := control.Assist{ID: "h1", Host: "devbox", Placed: now, Asked: now, Pending: true}
	alive := hostops.SessionReport{Known: true, Attempt: "assist-h1", Alive: true}
	dead := hostops.SessionReport{Known: true, Attempt: "assist-h1"}
	other := hostops.SessionReport{Known: true, Attempt: "a7", Alive: true}
	with := func(h control.Assist, change func(*control.Assist)) control.Assist { change(&h); return h }
	idle := func(h *control.Assist) { h.Idle = old }
	tried := func(h *control.Assist) { h.Placed = now.Add(-control.AssistTry) }
	resolved := func(h *control.Assist) { h.Resolved = now }
	closing := func(h *control.Assist) { h.Closing = now }
	dirty, broken, back := alive, alive, alive
	back.LastActivity = now.Add(-5 * time.Second).Unix()
	dirty.Changes, broken.WorktreeError = "uncommitted changes: 1", "git failed"
	for name, c := range map[string]struct {
		h       control.Assist
		report  hostops.SessionReport
		unread  string
		resting bool
		want    AssistStep
	}{
		"alive":                               {h: open, report: alive, want: AssistStep{Do: AssistSee}},
		"alive, its problem ended":            {h: with(open, resolved), report: alive, want: AssistStep{Do: AssistSee}},
		"unread":                              {h: open, unread: "no answer", want: AssistStep{AssistWait, "no answer"}},
		"unread while it closes":              {h: with(open, closing), unread: "no answer", want: AssistStep{AssistWait, "no answer"}},
		"never confirmed":                     {h: pending, want: AssistStep{Do: AssistAsk}},
		"never confirmed, half opened":        {h: pending, report: dead, want: AssistStep{Do: AssistAsk}},
		"asked for long, may still open":      {h: with(pending, tried), want: AssistStep{AssistWait, "may still"}},
		"asked for long, for a reason":        {h: with(pending, func(h *control.Assist) { tried(h); h.Waiting = "no space" }), want: AssistStep{AssistWait, "no space"}},
		"asked for long, cannot open":         {h: with(pending, func(h *control.Assist) { h.Placed, h.Asked = hour, hour }), want: AssistStep{Do: AssistGiveUp}},
		"asked for long, open after all":      {h: with(pending, func(h *control.Assist) { h.Placed, h.Asked = hour, hour }), report: alive, want: AssistStep{Do: AssistSee}},
		"never confirmed, open after all":     {h: pending, report: alive, want: AssistStep{Do: AssistSee}},
		"open as its problem ended":           {h: with(pending, resolved), report: alive, want: AssistStep{Do: AssistSee}},
		"its problem ended, may still open":   {h: with(pending, resolved), want: AssistStep{AssistWait, "may still be opening"}},
		"closed, may still open":              {h: with(pending, closing), want: AssistStep{AssistWait, "may still be opening"}},
		"closed, cannot open any more":        {h: with(pending, func(h *control.Assist) { h.Closing, h.Asked = now, now.Add(-control.AssistSettle) }), want: AssistStep{AssistEnd, ""}},
		"closed, open":                        {h: with(open, closing), report: alive, want: AssistStep{AssistEnd, ""}},
		"its window ended":                    {h: open, report: dead, want: AssistStep{AssistEnd, "its window ended"}},
		"forgotten by its host":               {h: open, want: AssistStep{AssistEnd, "does not know it"}},
		"another session under its name":      {h: open, report: other, want: AssistStep{AssistEnd, "does not know it"}},
		"abandoned":                           {h: with(open, idle), report: alive, resting: true, want: AssistStep{AssistAbandon, "idle for 24 hours"}},
		"abandoned, with a turn just ended":   {h: with(open, idle), report: back, resting: true, want: AssistStep{Do: AssistSee}},
		"abandoned until it worked again":     {h: with(open, idle), report: alive, want: AssistStep{Do: AssistSee}},
		"abandoned with work in it":           {h: with(open, idle), report: dirty, resting: true, want: AssistStep{AssistKeep, "uncommitted changes: 1"}},
		"abandoned with an unreadable tree":   {h: with(open, idle), report: broken, resting: true, want: AssistStep{AssistKeep, "git failed"}},
		"idle for a while, with a clean tree": {h: with(open, func(h *control.Assist) { h.Idle = hour }), report: alive, resting: true, want: AssistStep{Do: AssistSee}},
	} {
		got := DecideAssist(c.h, c.report, c.unread, c.resting, now)
		if got.Do != c.want.Do || !strings.Contains(got.Why, c.want.Why) {
			t.Errorf("%s: %+v, want %+v", name, got, c.want)
		}
	}
}

func TestAHelperIsNoProbeOfAUsageLimit(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 7, 9, 0, 0, 0, time.UTC)
	f := Fleet{Now: now, Caps: map[string]int{"h": 0}, Hosts: []HostLoad{{Name: "a", Harnesses: []string{"h"}, FreeSlots: 1}, {Name: "b", Harnesses: []string{"h"}, FreeSlots: 3}}}
	on := func(string) string { return "h" }
	if got := f.PlaceAssist(control.Assist{}, on); got.Host != "b" {
		t.Errorf("with no affected host: %+v", got)
	}
	if got := f.PlaceAssist(control.Assist{Affected: "a"}, on); got.Host != "a" {
		t.Errorf("with an affected host: %+v", got)
	}
	f.Limits = []control.HarnessLimit{{Host: "a", Harness: "h", Ended: now.Add(-ProbeEvery)}, {Host: "b", Harness: "h", Ended: now}}
	if got := f.PlaceAssist(control.Assist{Affected: "a"}, on); got.Host != "" || got.Failed || !strings.Contains(got.Why, "h on a is at a usage limit") {
		t.Errorf("at a usage limit: %+v", got)
	}
	if got := (Fleet{}).PlaceAssist(control.Assist{}, on); !got.Failed || got.Why == "" {
		t.Errorf("with no host: %+v", got)
	}
}
