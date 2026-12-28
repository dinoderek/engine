package reconcile

import (
	"strings"
	"testing"
	"time"
)

func TestDecideKept(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 7, 9, 0, 0, 0, time.UTC)
	ago := func(d time.Duration) time.Time { return now.Add(-d) }
	// A window that opened an hour ago and is gone now.
	gone := Kept{Host: "devbox", Want: "devbox", Known: true, Opened: ago(time.Hour)}
	for name, c := range map[string]struct {
		change func(k *Kept)
		want   KeptStep
	}{
		"alive":                          {func(k *Kept) { k.Alive = true }, KeptStep{Do: KeptNothing}},
		"alive, whatever else":           {func(k *Kept) { k.Alive, k.Halted, k.Held, k.DirGone = true, true, true, true }, KeptStep{Do: KeptNothing}},
		"unread":                         {func(k *Kept) { k.Unread, k.Alive = "no answer", true }, KeptStep{Do: KeptWait, Why: "no answer"}},
		"unread, never opened":           {func(k *Kept) { k.Unread, k.Known, k.Opened = "no answer", false, time.Time{} }, KeptStep{Do: KeptWait, Why: "no answer"}},
		"too old an engine":              {func(k *Kept) { k.Outdated, k.Unread = true, "no op" }, KeptStep{Do: KeptWait, Notify: true, Why: "too old"}},
		"held":                           {func(k *Kept) { k.Held = true }, KeptStep{Do: KeptWait, Why: "paused, held or being upgraded"}},
		"halted":                         {func(k *Kept) { k.Halted = true }, KeptStep{Do: KeptWait, Why: "keep ending"}},
		"at a usage limit":               {func(k *Kept) { k.ResetsAt = now.Add(time.Minute) }, KeptStep{Do: KeptWait, Why: "resets at 07 Nov 09:01 UTC"}},
		"past a usage limit":             {func(k *Kept) { k.ResetsAt = now }, KeptStep{Do: KeptResume, Lasted: true}},
		"never opened":                   {func(k *Kept) { k.Known, k.Opened = false, time.Time{} }, KeptStep{Do: KeptOpen}},
		"never answered":                 {func(k *Kept) { k.Pending, k.Opened = true, time.Time{} }, KeptStep{Do: KeptOpen}},
		"a resume never answered":        {func(k *Kept) { k.Pending, k.Resuming, k.Short = true, true, 1 }, KeptStep{Do: KeptResume, Short: 1}},
		"gone after an hour":             {func(*Kept) {}, KeptStep{Do: KeptResume, Lasted: true}},
		"gone soon after it began":       {func(k *Kept) { k.Opened = ago(time.Minute) }, KeptStep{Do: KeptResume}},
		"gone soon after a resume":       {func(k *Kept) { k.Opened, k.Resumed = ago(KeptShort-time.Second), true }, KeptStep{Do: KeptResume, Short: 1}},
		"a refused resume, counted once": {func(k *Kept) { k.Opened, k.Short = ago(time.Minute), 1 }, KeptStep{Do: KeptResume, Short: 1}},
		"a resume that lasted":           {func(k *Kept) { k.Opened, k.Resumed, k.Short = ago(KeptShort), true, 1 }, KeptStep{Do: KeptResume, Lasted: true}},
		"two short resumes":              {func(k *Kept) { k.Opened, k.Resumed, k.Short = ago(time.Minute), true, 1 }, KeptStep{Do: KeptReplace, Notify: true, Why: "2 times in a row"}},
		"two short resumes, replaced":    {func(k *Kept) { k.Opened, k.Resumed, k.Short, k.Replaced = ago(time.Minute), true, 1, true }, KeptStep{Do: KeptHalt, Notify: true, Why: "2 times in a row"}},
		"the host forgot it":             {func(k *Kept) { k.Known = false }, KeptStep{Do: KeptReplace, Notify: true, Why: "no longer knows"}},
		"the host forgot a replaced one that lasted": {func(k *Kept) { k.Known, k.Replaced = false, true }, KeptStep{Do: KeptReplace, Notify: true, Why: "no longer knows"}},
		"its copied directory is gone":               {func(k *Kept) { k.DirGone, k.Copied = true, true }, KeptStep{Do: KeptReplace, Notify: true, Why: "directory is gone"}},
		"its own worktree is gone":                   {func(k *Kept) { k.DirGone = true }, KeptStep{Do: KeptResume, Lasted: true}},
		"a changed host":                             {func(k *Kept) { k.Want = "mac" }, KeptStep{Do: KeptResume, Lasted: true}},
		"a changed host, to apply":                   {func(k *Kept) { k.Want, k.Moves, k.Alive = "mac", true, true }, KeptStep{Do: KeptMove, Why: "moved from devbox to mac"}},
		"a copy, asked to move":                      {func(k *Kept) { k.Want, k.Moves, k.Copied, k.Alive = "mac", true, true, true }, KeptStep{Do: KeptNothing}},
		"asked to move, to where it is":              {func(k *Kept) { k.Moves, k.Alive = true, true }, KeptStep{Do: KeptNothing}},
	} {
		k := gone
		k.Now = now
		c.change(&k)
		got := DecideKept(k)
		if (got.Why == "") != (c.want.Why == "") || !strings.Contains(got.Why, c.want.Why) {
			t.Errorf("%s: the reason is %q, want %q", name, got.Why, c.want.Why)
		}
		got.Why, c.want.Why = "", ""
		if got.Do == KeptReplace || got.Do == KeptHalt {
			got.Short, got.Lasted = 0, false
		}
		if got != c.want {
			t.Errorf("%s: %+v, want %+v", name, got, c.want)
		}
	}
}
