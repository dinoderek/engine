package watch

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/recovery"
)

// heard is each message sent, by its first words, after "♪ " when it rang.
func (r *rig) heard() []string {
	out := []string{}
	for i, text := range r.sent {
		text = strings.NewReplacer("<b>", "", "</b>", "").Replace(text)
		text, _, _ = strings.Cut(text, " · ")
		if !r.silent[i] {
			text = "♪ " + text
		}
		out = append(out, text)
	}
	return out
}

func (r *rig) heardOnly(t *testing.T, when string, want ...string) {
	t.Helper()
	if got := r.heard(); !slices.Equal(got, want) {
		t.Fatalf("%s: heard %q, want %q", when, got, want)
	}
}

// An outage that recovery starts, or recommends a start for, rings once and
// clears without a sound; with every message on, each step rings.
func TestAnOutageRingsOnceUnlessEveryMessageIsOn(t *testing.T) {
	const down, up = "♪ 🚨 Engine server down", "✅ Engine server answers again"
	for _, tc := range []struct {
		notify string
		mode   recovery.Mode
		want   []string
	}{
		{control.NotifyActions, recovery.Auto, []string{down, up}},
		{control.NotifyActions, recovery.Advise, []string{down, up}},
		{control.NotifyAll, recovery.Auto, []string{down, "♪ 🔧 Engine server unit started", "♪ " + up}},
		{control.NotifyAll, recovery.Advise, []string{down, "♪ 💡 Engine server recovery recommends a start", "♪ " + up}},
	} {
		t.Run(tc.notify+"/"+string(tc.mode), func(t *testing.T) {
			r, f := recoveryRig(t, tc.mode)
			r.notify = tc.notify
			r.up = true
			r.passesOK(t, 1) // the setting as it is when the server is lost
			r.up = false
			f.answers = []string{answer(recovery.StartService, 5)}
			f.onStart = func() { r.up = true }
			r.passesOK(t, 2)
			r.restart(f)
			r.up = true
			r.passesOK(t, 3)
			r.heardOnly(t, "the outage over", tc.want...)
		})
	}
}

// Recovery that gives up still rings, once, with only what needs the operator.
func TestAnEscalationRingsWithRoutineMessagesOff(t *testing.T) {
	r, f := recoveryRig(t, recovery.Auto)
	r.up, r.notify = true, control.NotifyActions
	r.passesOK(t, 1)
	r.up = false
	f.answers = []string{answer(recovery.StartService, 5)}
	f.startErr = errors.New("start refused")
	r.passesOK(t, 60)
	rang := 0
	for _, text := range r.heard() {
		if !strings.HasPrefix(text, "♪ ") || strings.Contains(text, "unit started") || strings.Contains(text, "recommends") {
			t.Errorf("sent %q", text)
		}
		if !strings.Contains(text, "Engine server down") {
			rang++
		}
	}
	if len(r.sentWith("Engine server down")) != 1 || rang != 1 {
		t.Errorf("sent %q, want one alarm and one escalation", r.heard())
	}
}

// The watcher keeps the last setting it read, through failed reads, an outage
// and a restart, and reads none while the server is down.
func TestTheWatcherKeepsTheLastSettingItRead(t *testing.T) {
	r := newRig(t)
	r.passesOK(t, 1)
	r.setErr = errors.New("busy")
	if err := r.pass(t); err == nil || !strings.Contains(err.Error(), "read the report settings: busy") {
		t.Fatalf("a failed read: %v", err)
	}
	r.up = false
	w := *r.w
	r.w = &w
	r.passes(t, 2)
	r.up = true
	_ = r.pass(t)
	r.heardOnly(t, "the setting unread", "♪ 🚨 Engine server down", "♪ ✅ Engine server answers again")
	r.setErr, r.notify = nil, control.NotifyActions
	r.passesOK(t, 1)
	r.up = false
	r.passes(t, 2)
	r.up = true
	r.passesOK(t, 1)
	if got := r.heard(); got[3] != "✅ Engine server answers again" {
		t.Errorf("the changed setting: heard %q", got)
	}
}

// Without a setting to read, the watcher sends only what needs the operator.
func TestAWatcherWithoutSettingsIsQuiet(t *testing.T) {
	r := newRig(t)
	r.w.Settings = nil
	r.up = false
	r.passes(t, 2)
	r.up = true
	r.passesOK(t, 1)
	r.heardOnly(t, "back", "♪ 🚨 Engine server down", "✅ Engine server answers again")
}
