package controlrun

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/recovery"
)

func alertsNow(t *testing.T, c *Coordinator) []control.Alert {
	t.Helper()
	return control.Alerts(stuckNow(t, c))
}

// Every task that one host cannot start with a harness is in one alert, from
// the pass that finds it, whatever the host's free slots, until the question
// that names them covers it.
func TestTasksThatOneHostCannotLaunchAreOneAlert(t *testing.T) {
	t.Parallel()
	c, h, _, plan, task := setup(t)
	now, start := fixedClock(c)
	priorityTask(t, c, plan, "", task.ID, priorityTask(t, c, plan, "").ID, priorityTask(t, c, plan, "").ID)
	h.status.Unlaunchable = map[string]string{"claude": noClaude}
	pass(t, c)
	pass(t, c)
	slots, heavy := h.status.FreeSlots, h.status.FreeHeavySlots
	for i, free := range []int{slots, 0, slots} {
		h.status.FreeSlots, h.status.FreeHeavySlots = free, min(free, heavy)
		passAt(t, c, now, start, time.Duration(i+1)*time.Minute)
		got := alertsNow(t, c)
		if len(got) != 1 || got[0].ID != "cause/refused/devbox/claude" || len(got[0].Entries) != 3 || !got[0].Owed() {
			t.Fatalf("%d free slots: %+v", free, got)
		}
	}
	passTo(t, c, now, start, time.Hour)
	if got := alertsNow(t, c); len(refusedAsks(c)) != 1 || len(got) != 1 || got[0].ID != "cause/refused/devbox/claude" || len(got[0].Entries) != 3 || got[0].Owed() {
		t.Errorf("asked about: %d questions, %+v", len(refusedAsks(c)), got)
	}
}

// The operator who waits on a refusal is told once something else keeps the
// task from starting: the refusal's question was not about it.
func TestAnAnsweredRefusalDoesNotCoverASignedOutHost(t *testing.T) {
	t.Parallel()
	c, h, _, _, task := setup(t)
	now, start := fixedClock(c)
	h.status.Unlaunchable = map[string]string{"claude": noClaude}
	pass(t, c)
	pass(t, c)
	passTo(t, c, now, start, 40*time.Minute)
	qs := refusedAsks(c)
	if len(qs) != 1 {
		t.Fatalf("questions %+v", qs)
	}
	execute(t, c.Service, control.Request{Op: "resolve", ReplyTo: qs[0].ID, Body: control.ChoiceWaitFix})
	passTo(t, c, now, start, 41*time.Minute)
	if got := alertsNow(t, c); len(got) != 1 || got[0].Owed() {
		t.Fatalf("answered: %+v", got)
	}
	h.status.Unlaunchable, h.status.SignedOut = nil, []string{"claude"}
	passTo(t, c, now, start, 42*time.Minute)
	got := alertsNow(t, c)
	if !slices.ContainsFunc(got, func(a control.Alert) bool {
		return a.Owed() && a.Entries[0].Item == task.ID && strings.Contains(a.Entries[0].Text, "signed out")
	}) {
		t.Errorf("signed out: %+v", got)
	}
}

// Tasks that a host refused for its own setup, each at its own launch, are one
// alert too.
func TestTasksRefusedForTheHostsSetupAreOneAlert(t *testing.T) {
	t.Parallel()
	c, h, _, plan, task := setup(t)
	now, start := fixedClock(c)
	priorityTask(t, c, plan, "", task.ID, priorityTask(t, c, plan, "").ID)
	h.refuse, h.refuseCause = "host devbox does not run claude", hostops.CauseConfig
	pass(t, c)
	pass(t, c)
	passTo(t, c, now, start, time.Hour)
	if got := alertsNow(t, c); len(got) != 1 || got[0].ID != "cause/refused/devbox/claude" || len(got[0].Entries) != 2 {
		t.Errorf("alerts %+v", got)
	}
}

// Tasks that one repair would start are in one alert in every mode of recovery,
// and at every pass: also from when recovery gives up on them until the next
// one, and while the host is not read.
func TestTasksThatOneRepairStartsAreOneAlertInEveryMode(t *testing.T) {
	t.Parallel()
	for _, mode := range []recovery.Mode{recovery.Legacy, recovery.Auto} {
		for name, tc := range map[string]struct {
			breaks func(*host)
			want   string
		}{
			"no binary":  {func(h *host) { h.status.Unlaunchable = map[string]string{"claude": noClaude} }, "cause/refused/devbox/claude"},
			"signed out": {func(h *host) { h.status.SignedOut = []string{"claude"} }, "cause/signed-out/devbox/claude"},
			"no tmux directory": {func(h *host) {
				h.status.TmuxCwdGone = &hostops.TmuxCwdGone{Pid: 7, Dir: "/gone", Reason: "tmux server 7 runs in /gone"}
			}, "cause/unready/devbox"},
		} {
			t.Run(string(mode)+"/"+name, func(t *testing.T) {
				t.Parallel()
				c, h, _, plan, task := setup(t)
				now, start := fixedClock(c)
				priorityTask(t, c, plan, "", task.ID, priorityTask(t, c, plan, "").ID, priorityTask(t, c, plan, "").ID)
				c.Recovery = []RecoveryClass{DispatchRecovery()}
				c.Config.Recovery = recovery.Effective(recovery.Settings{Mode: mode})
				tc.breaks(h)
				for i := range 40 {
					h.outage = i == 30
					passAt(t, c, now, start, time.Duration(i)*30*time.Second)
					got := alertsNow(t, c)
					if len(got) > 1 || len(got) == 1 && got[0].ID != tc.want {
						t.Fatalf("pass %d: %+v", i, got)
					}
				}
				if got := alertsNow(t, c); len(got) != 1 || len(got[0].Entries) != 3 {
					t.Errorf("alerts %+v", got)
				}
			})
		}
	}
}
