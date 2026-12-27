package reconcile

import (
	"testing"

	"github.com/dinoderek/engine/internal/control"
)

// The next step of a drop's cleanup: every host's work is saved before the PR
// closes, and the PR is settled before a worktree goes.
func TestNextDropStep(t *testing.T) {
	t.Parallel()
	at := func(id, host, reason string, released bool) control.Attempt {
		return control.Attempt{ID: id, Host: host, Window: "@1", State: "ended", Reason: reason, MoveReleased: released}
	}
	dropped := func(c control.DropCleanup) control.Item {
		return control.Item{ID: "t3", Kind: "task", State: control.StateCancelled, PR: "pr", Dropped: &control.Drop{Cleanup: &c}}
	}
	noPR := dropped(control.DropCleanup{})
	noPR.PR = ""
	pending := control.Item{ID: "t3", Kind: "task", State: "running", Dropped: &control.Drop{Pending: true}}
	reopened := control.Item{ID: "t3", Kind: "task", State: "todo", PR: "pr"}
	stopped := at("a4", "mac", control.EndStopped, true)
	for name, c := range map[string]struct {
		task     control.Item
		attempts []control.Attempt
		kind     DropStepKind
		run      string
	}{
		"a drop still waiting":              {pending, []control.Attempt{stopped}, DropNone, ""},
		"reopened midway":                   {reopened, []control.Attempt{stopped}, DropNone, ""},
		"cleaned up":                        {dropped(control.DropCleanup{Done: true}), []control.Attempt{stopped}, DropNone, ""},
		"dropped before drops were records": {control.Item{ID: "t3", Kind: "task", State: control.StateCancelled}, nil, DropNone, ""},
		"a plan":                            {control.Item{ID: "p2", Kind: "plan", State: control.StateCancelled, Dropped: &control.Drop{}}, nil, DropNone, ""},
		"never dispatched":                  {noPR, nil, DropDone, ""},
		"no window ever opened":             {noPR, []control.Attempt{{ID: "a4", Host: "mac", State: "ended"}}, DropDone, ""},
		"a stop not released":               {dropped(control.DropCleanup{}), []control.Attempt{at("a4", "mac", control.EndStopped, false)}, DropWait, "a4"},
		"a move not released": {dropped(control.DropCleanup{}),
			[]control.Attempt{at("a4", "mac", control.EndMoved, false), at("a5", "devbox", control.EndStopped, true)}, DropWait, "a4"},
		"a stop another host went on from": {dropped(control.DropCleanup{}),
			[]control.Attempt{at("a4", "mac", control.EndStopped, false), at("a5", "devbox", control.EndStopped, true)}, DropSave, "a4"},
		"a death":                {dropped(control.DropCleanup{}), []control.Attempt{at("a4", "mac", control.EndVanished, false)}, DropSave, "a4"},
		"a death, saved":         {dropped(control.DropCleanup{Saved: []string{"mac"}}), []control.Attempt{at("a4", "mac", control.EndVanished, false)}, DropClosePR, "a4"},
		"only the newest counts": {dropped(control.DropCleanup{}), []control.Attempt{at("a10", "mac", control.EndStopped, true), at("a9", "mac", control.EndVanished, false)}, DropClosePR, "a10"},
		"released":               {dropped(control.DropCleanup{}), []control.Attempt{stopped}, DropClosePR, "a4"},
		"a PR and no session":    {dropped(control.DropCleanup{}), nil, DropClosePR, ""},
		"released, with no PR":   {noPR, []control.Attempt{stopped}, DropRemove, "a4"},
		"the PR settled":         {dropped(control.DropCleanup{PRSettled: true}), []control.Attempt{stopped}, DropRemove, "a4"},
		"one host of two removed": {dropped(control.DropCleanup{PRSettled: true, Removed: []string{"mac"}}),
			[]control.Attempt{at("a4", "mac", control.EndMoved, true), at("a5", "devbox", control.EndStopped, true)}, DropRemove, "a5"},
		"all removed":              {dropped(control.DropCleanup{PRSettled: true, Removed: []string{"mac"}}), []control.Attempt{stopped}, DropDone, ""},
		"a host gone, not awaited": {noPR, []control.Attempt{at("a4", "gone", control.EndStopped, false)}, DropRemove, "a4"},
	} {
		got := NextDropStep(c.task, c.attempts, func(host string) bool { return host != "gone" })
		if got.Kind != c.kind || got.Run.ID != c.run {
			t.Errorf("%s: %q on %q, want %q on %q", name, got.Kind, got.Run.ID, c.kind, c.run)
		}
	}
}
