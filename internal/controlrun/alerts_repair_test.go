package controlrun

import (
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/reconcile"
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
	var mu sync.Mutex // a pass reads its hosts all at once
	c.Client = func(h hosts.Host) remote.Client {
		mu.Lock()
		defer mu.Unlock()
		*n++
		see(alertsNow(t, c))
		return client(h)
	}
	return n
}

// A repair that starts the tasks of several plans raises no alert on the way,
// before recovery closes what it gave up on, however long they waited.
func TestARepairRaisesNoAlertOnItsWay(t *testing.T) {
	t.Parallel()
	signedOut := func(h *host) { h.status.SignedOut = []string{"claude"} }
	noBinary := func(h *host) { h.status.Unlaunchable = map[string]string{"claude": noClaude} }
	noSetup := func(h *host) { h.refuse, h.refuseCause = "it has no claude", hostops.CauseConfig }
	busy := func(h *host) { h.refuse, h.refuseCause = "try again", hostops.CauseTransient }
	for name, broken := range map[string]repairCase{
		"signed out":                   {signedOut, "cause/signed-out/devbox/claude", false, 5},
		"no binary":                    {noBinary, "cause/refused/devbox/claude", false, 5},
		"no binary, asked about":       {noBinary, "cause/refused/devbox/claude", false, 35},
		"no binary beside a full host": {noBinary, "cause/refused/devbox/claude", true, 35},
		"no binary, repaired early":    {noBinary, "cause/refused/devbox/claude", true, 12},
		"refused for its setup":        {noSetup, "cause/refused/devbox/claude", false, 35},
		"no setup, repaired early":     {noSetup, "cause/refused/devbox/claude", false, 12},
		"refused for a while":          {busy, "", false, 35},
		"refused for less":             {busy, "", false, 14},
	} {
		for _, mode := range []recovery.Mode{recovery.Legacy, recovery.Advise, recovery.Auto} {
			t.Run(name+"/"+string(mode), func(t *testing.T) {
				t.Parallel()
				broken.repair(t, mode)
			})
		}
	}
}

// repairCase is what keeps every task from starting, the one alert that tells
// it, or empty where each task has its own, whether another host has no slot,
// and the minutes until the repair.
type repairCase struct {
	breaks  func(*host)
	id      string
	full    bool
	minutes int
}

func (r repairCase) repair(t *testing.T, mode recovery.Mode) {
	c, h, repo, plan, task := setup(t)
	now, start := fixedClock(c)
	priorityTask(t, c, plan, "", task.ID, priorityTask(t, c, plan, "").ID)
	second := priorityPlan(t, c, repo.ID, "")
	one := priorityTask(t, c, second, "")
	priorityTask(t, c, second, "", one.ID, priorityTask(t, c, second, "").ID)
	execute(t, c.Service, control.Request{Op: "run", ID: second.ID})
	c.Recovery = []RecoveryClass{DispatchRecovery()}
	c.Config.Recovery = recovery.Effective(recovery.Settings{Mode: mode})
	r.breaks(h)
	if r.full {
		besideAFullHost(c)
	}
	for i := range r.minutes {
		passAt(t, c, now, start, time.Duration(i)*time.Minute)
	}
	owed := map[string]bool{}
	if r.id != "" {
		if got := onlyAlert(t, c, r.id); r.minutes != 12 && (len(got) != 1 || len(got[0].Entries) != 4) {
			t.Fatalf("alerts %+v", got)
		}
	}
	for _, a := range alertsNow(t, c) {
		owed[a.ID] = a.Owed()
	}
	if r.id == "" && len(owed) == 0 && mode != recovery.Legacy { // which tells it after half an hour
		t.Fatal("no task has an alert")
	}
	scans := scanned(t, c, func(got []control.Alert) {
		for _, a := range got {
			if a.Owed() && !owed[a.ID] || r.id != "" && a.ID != r.id {
				t.Errorf("on the way: %+v", a)
			}
		}
	})
	h.status.SignedOut, h.status.Unlaunchable, h.refuse = nil, nil, ""
	for i := range 13 {
		passAt(t, c, now, start, time.Duration(r.minutes+i)*time.Minute)
	}
	if got := alertsNow(t, c); slices.ContainsFunc(got, control.Alert.Owed) || *scans < 4 || len(h.launches) == 0 {
		t.Errorf("repaired: %+v after %d scans and %d launches", got, *scans, len(h.launches))
	}
}

// besideAFullHost adds a host with no free slot, which could run every task.
func besideAFullHost(c *Coordinator) {
	full := &host{launches: map[string]hostops.ControlRequest{}}
	c.Config.Hosts["mac"] = hosts.Host{Name: "mac", Harnesses: []string{"claude"}, MaxSessions: 1}
	client := c.Client
	c.Client = func(h hosts.Host) remote.Client {
		if h.Name == "mac" {
			return full
		}
		return client(h)
	}
}

// The operator who chose to wait on a refusal hears no more of it while the
// host goes on refusing, whatever recovery makes of each retry.
func TestAnAnsweredRefusalStaysQuiet(t *testing.T) {
	t.Parallel()
	for _, mode := range []recovery.Mode{recovery.Legacy, recovery.Advise, recovery.Auto} {
		t.Run(string(mode), func(t *testing.T) {
			t.Parallel()
			c, h, _, plan, task := setup(t)
			now, start := fixedClock(c)
			priorityTask(t, c, plan, "", task.ID, priorityTask(t, c, plan, "").ID)
			c.Recovery = []RecoveryClass{DispatchRecovery()}
			c.Config.Recovery = recovery.Effective(recovery.Settings{Mode: mode})
			h.refuse, h.refuseCause = "it has no claude", hostops.CauseConfig
			for i := range 35 {
				passAt(t, c, now, start, time.Duration(i)*time.Minute)
			}
			qs := refusedAsks(c)
			if len(qs) != 1 {
				t.Fatalf("questions %+v", qs)
			}
			execute(t, c.Service, control.Request{Op: "resolve", ReplyTo: qs[0].ID, Body: control.ChoiceWaitFix})
			calls := h.calls
			scanned(t, c, func(got []control.Alert) {
				if slices.ContainsFunc(got, control.Alert.Owed) {
					t.Errorf("at %s: %+v", c.now(), got)
				}
			})
			for i := range 40 {
				passAt(t, c, now, start, time.Duration(35+i)*time.Minute)
			}
			if got := alertsNow(t, c); len(got) != 1 || got[0].Owed() || h.calls < calls+4 {
				t.Errorf("after %d retries: %+v", h.calls-calls, got)
			}
		})
	}
}

// A plan whose cards stop linting keeps the alerts of the sessions that wait
// on, which its passes no longer look at.
func TestALintFailureKeepsWaitingSessionsAlerts(t *testing.T) {
	t.Parallel()
	c, _, now, start := signedOutSessions(t, recovery.Auto)
	for i := range 30 {
		passAt(t, c, now, start, time.Duration(i)*time.Minute)
	}
	held := onlyAlert(t, c, "cause/signed-out/devbox/claude")
	for range 2 { // one open question is to be on one card
		execute(t, c.Service, control.Request{Op: "create", Item: control.Item{Kind: "task", Repo: "r1", Plan: held[0].Entries[0].Plan, Title: "Rank",
			Body: "## Outcome\nWorks\n## Open\n- Which index?\n## Tests\nCheck"}})
	}
	for i := range 3 {
		passAt(t, c, now, start, time.Duration(30+i)*time.Minute)
		got := alertsNow(t, c)
		at := slices.IndexFunc(got, func(a control.Alert) bool { return a.ID == "cause/signed-out/devbox/claude" })
		if len(got) != 2 || at < 0 || len(got[at].Entries) != 2 {
			t.Fatalf("not linted: %+v", got)
		}
	}
}

// A failed task the operator sets back to do is told once no host can start
// it, though the execution that gave it up still reads as running.
func TestARetriedTaskThatNoHostStartsIsTold(t *testing.T) {
	t.Parallel()
	for _, mode := range []recovery.Mode{recovery.Legacy, recovery.Advise, recovery.Auto} {
		t.Run(string(mode), func(t *testing.T) {
			t.Parallel()
			c, h, _, _, task := setup(t)
			now, start := fixedClock(c)
			for range 3 {
				pass(t, c)
			}
			c.Recovery = []RecoveryClass{DispatchRecovery()}
			c.Config.Recovery = recovery.Effective(recovery.Settings{Mode: mode})
			claim(t, c, task)
			setState(t, c, task.ID, "failed")
			h.status.Windows, h.status.SignedOut = nil, []string{"claude"}
			passAt(t, c, now, start, time.Minute)
			setState(t, c, task.ID, "todo")
			for i := range 10 {
				passAt(t, c, now, start, time.Duration(2+i)*time.Minute)
			}
			st, _ := snapshotOf(c.Service.Store)
			if at := st.Attempts[st.Items[task.ID].Attempt]; at.State != "running" {
				t.Fatalf("the attempt is %s", at.State)
			}
			if got := onlyAlert(t, c, "cause/signed-out/devbox/claude"); len(got) != 1 || !got[0].Owed() {
				t.Errorf("alerts %+v", got)
			}
		})
	}
}

// A host that misses a read while recovery works on a session there does not
// tell the wait: recovery still works on it.
func TestAnUnreadHostDoesNotTellWhatRecoveryWorksOn(t *testing.T) {
	t.Parallel()
	for _, mode := range []recovery.Mode{recovery.Advise, recovery.Auto} {
		t.Run(string(mode), func(t *testing.T) {
			t.Parallel()
			r := newSessionRig(t, mode, true)
			r.waits()
			r.run(t, reconcile.StallWait-time.Minute, nil)
			r.h.hold()
			defer r.c.state().wg.Wait()
			defer close(r.h.gate)
			for i := 0; len(r.incidents(t)) == 0 || r.incidents(t)[0].State != control.IncidentDiagnosing; i++ {
				if i == 10 {
					t.Fatalf("no diagnosis: %+v", r.incidents(t))
				}
				r.advance(time.Minute)
				pass(t, r.c)
			}
			r.h.awaitCalls(t, 1)
			for _, unread := range []bool{false, true, true, false} {
				r.h.outage = unread
				r.advance(20 * time.Second)
				pass(t, r.c)
				if got := alertsNow(t, r.c); len(got) != 0 {
					t.Errorf("unread %v: %+v", unread, got)
				}
			}
		})
	}
}
