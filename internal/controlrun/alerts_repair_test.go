package controlrun

import (
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/recovery"
	"github.com/dinoderek/engine/internal/remote"
	"github.com/dinoderek/engine/internal/session"
)

// A session that still waits once its harness is signed in is an alert of its
// own, which says what it waits for now, and none once it works, whatever
// recovery made of the wait.
func TestASessionThatOutwaitsItsSignInSaysWhatItWaitsFor(t *testing.T) {
	t.Parallel()
	for _, mode := range []recovery.Mode{recovery.Legacy, recovery.Advise, recovery.Auto} {
		t.Run(string(mode), func(t *testing.T) {
			t.Parallel()
			c, h, now, start := signedOutSessions(t, mode)
			for i := range 30 {
				passAt(t, c, now, start, time.Duration(i)*time.Minute)
			}
			h.status.SignedOut = nil
			for i := range 3 {
				passAt(t, c, now, start, time.Duration(30+i)*time.Minute)
				waitForInput(t, alertsNow(t, c))
			}
			h.status.Windows[0].State = session.StateWorking
			h.status.Windows[1].State = session.StateWorking
			scans := scanned(t, c, func(got []control.Alert) {
				if len(got) > 2 || len(got) > 0 && got[0].ID == "cause/signed-out/devbox/claude" {
					t.Errorf("as they work: %+v", got)
				}
			})
			for i := range 3 {
				h.status.Windows[0].LastActivity, h.status.Windows[1].LastActivity = now.Unix(), now.Unix()
				passAt(t, c, now, start, time.Duration(33+i)*time.Minute)
			}
			if got := alertsNow(t, c); len(got) != 0 {
				t.Errorf("both work, after %d scans: %+v", *scans, got)
			}
		})
	}
}

// waitForInput checks that got is an alert for each of two sessions, which says
// that it waits for input and how to reach it.
func waitForInput(t *testing.T, got []control.Alert) {
	t.Helper()
	if len(got) != 2 {
		t.Fatalf("signed in: %+v", got)
	}
	for _, a := range got {
		e := a.Entries[0]
		if !a.Owed() || strings.Contains(e.Text, "signed out") || !strings.Contains(e.Text, "waits for input") || e.Next != "engine attach "+e.Item {
			t.Errorf("signed in: %+v", e)
		}
	}
}

// scanned has each host call of c's passes, which run between the plans' turns
// as well, read the alerts first, as Telegram's scans do beside them. It is how
// many did.
func scanned(t *testing.T, c *Coordinator, see func([]control.Alert)) *int {
	t.Helper()
	n, client := new(int), c.Client
	c.Client = func(h hosts.Host) remote.Client {
		*n++
		see(alertsNow(t, c))
		return client(h)
	}
	return n
}

// A repair that starts the tasks of several plans raises no alert on the way,
// before recovery closes what it gave up on.
func TestARepairRaisesNoAlertOnItsWay(t *testing.T) {
	t.Parallel()
	for _, mode := range []recovery.Mode{recovery.Legacy, recovery.Advise, recovery.Auto} {
		for name, broken := range map[string]struct {
			breaks func(*host)
			id     string
		}{
			"signed out": {func(h *host) { h.status.SignedOut = []string{"claude"} }, "cause/signed-out/devbox/claude"},
			"no binary":  {func(h *host) { h.status.Unlaunchable = map[string]string{"claude": noClaude} }, "cause/refused/devbox/claude"},
		} {
			t.Run(string(mode)+"/"+name, func(t *testing.T) {
				t.Parallel()
				c, h, repo, plan, task := setup(t)
				now, start := fixedClock(c)
				priorityTask(t, c, plan, "", task.ID, priorityTask(t, c, plan, "").ID)
				second := priorityPlan(t, c, repo.ID, "")
				one := priorityTask(t, c, second, "")
				priorityTask(t, c, second, "", one.ID, priorityTask(t, c, second, "").ID)
				execute(t, c.Service, control.Request{Op: "run", ID: second.ID})
				c.Recovery = []RecoveryClass{DispatchRecovery()}
				c.Config.Recovery = recovery.Effective(recovery.Settings{Mode: mode})
				broken.breaks(h)
				passes := func(from, to int) {
					for i := from; i < to; i++ {
						passAt(t, c, now, start, time.Duration(i)*30*time.Second)
					}
				}
				passes(0, 10)
				if got := onlyAlert(t, c, broken.id); len(got) != 1 || len(got[0].Entries) != 4 {
					t.Fatalf("alerts %+v", got)
				}
				scans := scanned(t, c, func(got []control.Alert) {
					if len(got) > 1 || len(got) == 1 && got[0].ID != broken.id {
						t.Errorf("on the way: %+v", got)
					}
				})
				h.status.SignedOut, h.status.Unlaunchable = nil, nil
				passes(10, 13)
				if got := alertsNow(t, c); len(got) != 0 || *scans < 4 || len(h.launches) == 0 {
					t.Errorf("repaired: %+v after %d scans and %d launches", got, *scans, len(h.launches))
				}
			})
		}
	}
}
