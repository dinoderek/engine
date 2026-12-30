package controlrun

import (
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/remote"
	"github.com/dinoderek/engine/internal/session"
)

// A host that answers, and fails each open for a reason of its own, is given up
// for another once none of them can open the window any more.
func TestAHostThatCannotOpenIsGivenUp(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		given func(*assistLoop, string)
		// began is whether the host holds something of it, and left what that
		// still holds.
		began bool
		left  string
	}{
		"nothing of it there": {given: func(*assistLoop, string) {}},
		"half opened": {began: true, given: func(l *assistLoop, name string) {
			l.dev.set(func() { l.dev.kept[name] = &hostops.SessionReport{Known: true, Attempt: name} })
		}},
		"half opened, with work in it": {began: true, left: "uncommitted changes: 1", given: func(l *assistLoop, name string) {
			l.dev.set(func() {
				l.dev.kept[name], l.dev.left = &hostops.SessionReport{Known: true, Attempt: name}, "uncommitted changes: 1"
			})
		}},
		"still opening it when it is closed": {began: true, given: func(l *assistLoop, name string) {
			l.dev.set(func() { l.dev.opening = name })
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			l := newAssistLoop(t)
			client := l.Client
			l.Client = func(h hosts.Host) remote.Client {
				if h.Name == "devbox" {
					return lostOpen{l.dev}
				}
				return client(h)
			}
			id := l.ask()
			first := l.want(id, control.AssistStarting, "at first")
			c.given(l, "assist-"+id)
			l.now = l.now.Add(control.AssistTry)
			if h := l.want(id, control.AssistStarting, "while it may still open"); h.Host != "devbox" || !strings.Contains(h.Waiting, "connection closed") {
				t.Errorf("while it may still open: %+v", h)
			}
			l.now = l.now.Add(control.AssistSettle - control.AssistTry)
			h := l.want(id, control.AssistRunning, "once it cannot")
			if h.Host != "mac" || h.Request == first.Request || len(l.mac.opened) != 1 || len(l.dev.closed) != 1 || l.dev.closed[0].Request != first.Request || (len(h.Skipped) == 1) != c.began {
				t.Errorf("%d opened on mac, devbox was asked to close %+v: %+v", len(l.mac.opened), l.dev.closed, h)
			}
			if told := noticesWith(t, l.c, "t3", "left work there"); (len(told) == 1) != (c.left != "") {
				t.Errorf("told of what it left: %+v", told)
			}
		})
	}
}

// A window that shows up after its host was no longer asked is the helper's.
func TestAWindowThatShowsLateIsKept(t *testing.T) {
	t.Parallel()
	l := newAssistLoop(t)
	client := l.Client
	l.Client = func(h hosts.Host) remote.Client { return lostOpen{client(h).(*keeper)} }
	id := l.ask()
	l.want(id, control.AssistStarting, "with no answer")
	l.now = l.now.Add(control.AssistSettle)
	name := "assist-" + id
	l.dev.set(func() {
		l.dev.kept[name] = &hostops.SessionReport{Known: true, Attempt: name, Alive: true, Window: "@9", State: session.StateWaiting}
	})
	if h := l.want(id, control.AssistRunning, "late"); h.Host != "devbox" || h.Window != "@9" || len(l.mac.opened)+len(l.dev.closed) != 0 {
		t.Errorf("late: %+v", h)
	}
}

// A launch that its host refused holds no slot there.
func TestARefusedLaunchLeavesItsSlot(t *testing.T) {
	t.Parallel()
	l := newAssistLoop(t)
	l.dev.status.Slots, l.dev.status.FreeSlots, l.mac.status = 1, 1, hostops.Status{}
	l.dev.host.refuse, l.dev.refuseCause = "its clone is broken", hostops.CauseTransient
	pass(t, l.c)
	pass(t, l.c)
	inTx(t, l.c.Service.Store, func(tx *control.Tx) {
		if at := tx.DispatchingAttempts(); len(at) != 1 || !control.RefusedDispatch(at[0]) {
			t.Fatalf("the task's launch was not refused: %+v", at)
		}
	})
	l.want(l.ask(), control.AssistRunning, "for a launch that was refused")
}

func TestWhereAHelperOpens(t *testing.T) {
	t.Parallel()
	refuse := func(cause string) func(*assistLoop) {
		return func(l *assistLoop) { l.dev.refuse = &hostops.RefusedError{Reason: "no binary", Cause: cause} }
	}
	for name, c := range map[string]struct {
		given func(*assistLoop)
		// host is where it opens, or else state and why say what it does.
		host, state, why string
	}{
		"the affected host is unreachable": {given: func(l *assistLoop) { l.dev.outage = true }, host: "mac"},
		"the affected host is full":        {given: func(l *assistLoop) { l.dev.status.Slots, l.dev.status.FreeSlots = 0, 0 }, host: "mac"},
		"the affected host is paused": {given: func(l *assistLoop) {
			l.store(func(tx *control.Tx) { tx.PutHost("devbox", control.HostRecord{Paused: true}) })
		}, host: "mac"},
		"it is signed out there":      {given: func(l *assistLoop) { l.dev.status.SignedOut = []string{"claude"} }, host: "mac"},
		"it cannot launch there":      {given: refuse(hostops.CauseConfig), host: "mac"},
		"it is refused there for now": {given: refuse(hostops.CauseTransient), state: control.AssistWaiting, why: "no binary"},
		"a name of its own is taken there": {given: func(l *assistLoop) {
			for _, id := range []string{"h5", "h6", "h7", "h8", "h9", "h10", "h11"} {
				l.dev.kept["assist-"+id] = &hostops.SessionReport{Known: true, Attempt: "assist-" + id}
			}
		}, host: "mac"},
		"no host has a slot": {given: func(l *assistLoop) { l.dev.status.FreeSlots, l.dev.status.Slots, l.mac.status = 0, 0, hostops.Status{} },
			state: control.AssistWaiting, why: "no free slot"},
		"no host answers": {given: func(l *assistLoop) { l.dev.outage, l.mac.outage = true, true }, state: control.AssistWaiting, why: "cannot read"},
		"its harness is at its cap": {given: func(l *assistLoop) {
			l.mac.status.Slots, l.mac.status.FreeSlots = 3, 1
			for _, n := range []string{"x-1", "x-2"} {
				l.mac.status.Windows = append(l.mac.status.Windows, hostops.Window{Name: n, Alive: true, State: session.StateWorking})
				l.mac.status.Runs = append(l.mac.status.Runs, hostops.Run{Name: n, Record: session.Record{Name: n, Harness: "claude"}})
			}
		}, state: control.AssistWaiting, why: "at its cap of 2"},
		"no adapter can hold it": {given: func(l *assistLoop) { l.Harness = func(*hosts.Config, hosts.Host) string { return "" } }, state: control.AssistFailed, why: "no harness whose sessions"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			l := newAssistLoop(t)
			l.store(func(tx *control.Tx) {
				task, _ := tx.Item("t3")
				task.Attempt = "a80"
				tx.PutItem(task)
				tx.PutAttempt(control.Attempt{ID: "a80", Item: "t3", State: "ended", Host: "devbox", Ended: l.now})
			})
			l.dev.set(func() { c.given(l) })
			id := l.ask()
			if c.host == "" {
				if h := l.want(id, c.state, name); !strings.Contains(h.Waiting+h.Why, c.why) || len(l.dev.opened)+len(l.mac.opened) != 0 {
					t.Errorf("it says %q %q, and opened %d", h.Waiting, h.Why, len(l.dev.opened)+len(l.mac.opened))
				}
				if l.dev.refuse != nil {
					if h := l.want(id, control.AssistRunning, "on the next pass"); h.Host != "mac" {
						t.Errorf("it opened on %s", h.Host)
					}
				}
				return
			}
			if h := l.want(id, control.AssistRunning, name); h.Host != c.host {
				t.Errorf("it opened on %s: %+v", h.Host, h)
			}
		})
	}
}
