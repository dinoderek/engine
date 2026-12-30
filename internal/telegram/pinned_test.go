package telegram

import (
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

// newPinnedRig is a rig that pins a status with a running task and its step.
func newPinnedRig(t *testing.T) (*digestRig, func(string)) {
	t.Helper()
	r := newDigestRig(t)
	repo := command(t, r.l.Service, control.Request{Op: "get", ID: r.plan}).Item.Repo
	task := command(t, r.l.Service, control.Request{Op: "create", Item: control.Item{Kind: "task", Repo: repo, Plan: r.plan, Title: "Build it", Body: "## Outcome\nWorks"}}).Item.ID
	started := r.now.Add(-time.Hour)
	change(t, r.l, func(tx *control.Tx) {
		plan, _ := tx.Item(r.plan)
		plan.State, plan.Coordinating = "planned", true
		tx.PutItem(plan)
		it, _ := tx.Item(task)
		it.State, it.Attempt = "running", "a9"
		tx.PutItem(it)
		tx.PutAttempt(control.Attempt{ID: "a9", Item: task, Host: "mac", State: "running", Started: started})
	})
	r.set("pinned_status", "on")
	return r, func(step string) {
		t.Helper()
		change(t, r.l, func(tx *control.Tx) {
			tx.AppendUpdate(coordinatorActor, control.Request{ID: task}, control.KindStep, step, r.now)
		})
	}
}

// pinned runs a pass after d and fails unless its calls so far are want.
func (r *digestRig) pinned(when string, d time.Duration, want calls) {
	r.t.Helper()
	r.now = r.now.Add(d)
	r.reports()
	got := calls{r.f.count("sendMessage"), r.f.count("editMessageText"), r.f.count("pinChatMessage"), r.f.count("unpinChatMessage")}
	if got != want {
		r.t.Fatalf("%s: made %+v, want %+v", when, got, want)
	}
}

// calls counts what a rig's loop asked of Telegram.
type calls struct{ sends, edits, pins, unpins int }

func TestTheStatusIsPinnedAndEditedOnlyWhenItChanges(t *testing.T) {
	t.Parallel()
	r, step := newPinnedRig(t)
	r.pinned("the first pass", 0, calls{1, 0, 1, 0})
	sent := r.f.told(t, "sendMessage")[0]
	if !strings.HasPrefix(sent.text, "ℹ️ Status · updated 7 Nov 08:00\n1 session running") || !strings.Contains(sent.text, "mac · 1 h") || sent.keys != "r:q:new https://dashboard.test/#/now" {
		t.Errorf("sent %+v", sent)
	}
	if pin := r.f.calls["pinChatMessage"][0]; pin["disable_notification"] != true || pin["message_id"] != 11.0 || pin["chat_id"] != 99.0 {
		t.Errorf("pinned %v", pin)
	}
	r.pinned("only ages changed", 2*time.Minute, calls{1, 0, 1, 0})
	step("Reading")
	r.pinned("a step", 0, calls{1, 1, 1, 0})
	step("Writing")
	r.pinned("within a minute", 59*time.Second, calls{1, 1, 1, 0})
	r.pinned("a minute later", time.Second, calls{1, 2, 1, 0})
	r.pinned("under five minutes on", 4*time.Minute, calls{1, 2, 1, 0})
	r.restart()
	r.pinned("five minutes on, restarted", time.Minute, calls{1, 3, 1, 0})
	last := r.f.told(t, "editMessageText")[2]
	if last.message != 11 || !strings.Contains(last.text, "updated 7 Nov 08:08") || !strings.Contains(last.text, "Writing (6 min ago)") {
		t.Errorf("the last edit %+v", last)
	}
}

// With nothing at work there are no ages, and so no edits.
func TestAnIdleStatusIsNotEdited(t *testing.T) {
	t.Parallel()
	r := newDigestRig(t)
	r.set("pinned_status", "on")
	r.pinned("the first pass", 0, calls{1, 0, 1, 0})
	for range 20 {
		r.pinned("idle", 7*time.Minute, calls{1, 0, 1, 0})
	}
}

func TestADeletedPinnedStatusIsReplacedOnce(t *testing.T) {
	t.Parallel()
	r, step := newPinnedRig(t)
	r.pinned("the first pass", 0, calls{1, 0, 1, 0})
	r.f.gone = map[float64]bool{11: true}
	step("Reading")
	r.pinned("deleted", time.Minute, calls{2, 1, 2, 0})
	if r.f.calls["pinChatMessage"][1]["message_id"] != 12.0 {
		t.Errorf("pinned %v", r.f.calls["pinChatMessage"])
	}
	step("Writing")
	r.pinned("the next change", time.Minute, calls{2, 2, 2, 0})
}

func TestTurningThePinnedStatusOffUnpinsIt(t *testing.T) {
	t.Parallel()
	r, step := newPinnedRig(t)
	r.pinned("on", 0, calls{1, 0, 1, 0})
	r.set("pinned_status", "off")
	r.f.setFailures("unpinChatMessage", 1)
	if err := r.l.Reports(t.Context(), r.now); err == nil {
		t.Error("a failed unpin passed")
	}
	r.pinned("off", time.Second, calls{1, 0, 1, 2})
	step("Reading")
	r.pinned("still off", time.Hour, calls{1, 0, 1, 2})
	r.set("pinned_status", "on")
	r.pinned("on again", 0, calls{2, 0, 2, 2})
}

// A pin that fails is tried again on the same message, a send that fails no
// sooner than a minute later, and one Telegram refuses to pin is kept as is.
func TestAFailedPinOrSendIsRetried(t *testing.T) {
	t.Parallel()
	r, step := newPinnedRig(t)
	r.f.setFailures("sendMessage", 1)
	fails := func(when string) {
		t.Helper()
		if err := r.l.Reports(t.Context(), r.now); err == nil {
			t.Errorf("%s passed", when)
		}
	}
	fails("a failed send")
	r.pinned("at once", 5*time.Second, calls{1, 0, 0, 0})
	r.now = r.now.Add(time.Minute)
	r.f.setFailures("pinChatMessage", 1)
	fails("a failed pin")
	r.pinned("the next pass", 5*time.Second, calls{2, 0, 2, 0})
	r.set("pinned_status", "off")
	r.pinned("off", 0, calls{2, 0, 2, 1})
	r.set("pinned_status", "on")
	r.f.mu.Lock()
	r.f.code = 400
	r.f.mu.Unlock()
	r.f.setFailures("pinChatMessage", 1)
	r.pinned("a refused pin", time.Minute, calls{3, 0, 3, 1})
	r.f.setFailures("editMessageText", 1)
	step("Reading")
	r.now = r.now.Add(time.Minute)
	fails("a refused edit")
	r.pinned("a minute after it", time.Minute, calls{3, 2, 3, 1})
}

func TestAnotherChatGetsItsOwnPinnedStatus(t *testing.T) {
	t.Parallel()
	r, _ := newPinnedRig(t)
	r.pinned("the first chat", 0, calls{1, 0, 1, 0})
	r.l.Chat = 100
	r.pinned("the second", 0, calls{2, 0, 2, 0})
}
