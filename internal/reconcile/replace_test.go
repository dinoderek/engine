package reconcile

import (
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/recovery"
)

// recovered is moved, but by recovery's action k: a restart when host is
// devbox, else a move.
func recovered(n int, host string) Item {
	t := moved(n, "running", host, "")
	t.Current.Recovery = "k"
	return t
}

// Recovery's restart or move is placed only once the old session's release
// is recorded: never blind, however long its host goes unread or if it left
// hosts.toml. A move elsewhere also waits for good on work the release left
// that origin lacks; a restart in place does not, as that work stays there.
func TestARecoveryMoveWaitsForTheOldSessionsRelease(t *testing.T) {
	released := func(t Item, left string) Item {
		t.Current.MoveReleased, t.Current.MoveLeft = true, left
		return t
	}
	cases := map[string]struct {
		task   Item
		devbox HostLoad
		want   string
		wait   string
	}{
		"released":                  {task: released(recovered(2, ""), ""), want: "dispatch t2 mac claude true"},
		"restart released":          {task: released(recovered(2, "devbox"), "2 commits"), want: "dispatch t2 devbox claude true"},
		"left work":                 {task: released(recovered(2, ""), "2 commits on b"), wait: "left work origin lacks (2 commits on b)"},
		"not released":              {task: recovered(2, ""), wait: "is not yet released"},
		"unread":                    {task: recovered(2, ""), devbox: HostLoad{Name: "devbox", Unreachable: "ssh: exit 255"}, want: "notice t2 move-wait/a2", wait: "could not be read"},
		"released, then unread":     {task: released(recovered(2, ""), ""), devbox: HostLoad{Name: "devbox", Unreachable: "ssh: exit 255"}, want: "dispatch t2 mac claude true"},
		"gone from hosts.toml":      {task: recovered(2, ""), devbox: HostLoad{Name: "elsewhere"}, wait: "no longer in hosts.toml"},
		"operator, gone":            {task: moved(2, "running", "", ""), devbox: HostLoad{Name: "elsewhere"}, want: "dispatch t2 mac claude true"},
		"operator, read, unrelease": {task: moved(2, "running", "", ""), want: "dispatch t2 mac claude true"},
	}
	for name, c := range cases {
		v := moveView(c.task)
		if c.devbox.Name != "" {
			v.Fleet.Hosts[0] = c.devbox
		}
		if got := shows(Decide(v)); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
		if got := v.MoveWait(c.task); !strings.Contains(got, c.wait) || (c.wait == "") != (got == "") {
			t.Errorf("%s: wait %q, want %q", name, got, c.wait)
		}
	}
}

// An old window seen live again after its release still holds the
// replacement: there is never a second writer.
func TestALiveOldWindowHoldsTheReplacement(t *testing.T) {
	mv := recovered(2, "")
	mv.Current.MoveReleased = true
	v := moveView(mv)
	v.Fleet.Hosts[0].Live = []string{mv.Name}
	if got := shows(Decide(v)); got != "" {
		t.Errorf("with the old window live: %q", got)
	}
}

// decision is recovery's action on task t as its current attempt runs.
func decision(t Item, action recovery.Action) Decision {
	return Decision{Class: recovery.Session, Action: action, Item: t.ID, Attempt: t.Current.ID, Run: t.Current.RunID, Host: t.Current.Host}
}

// A restart, move or hold is rechecked against what it replaces: a held
// item, a session not running, a planner's move and a hold of a running
// session are refused; other actions are not.
func TestRecheckOfARestartMoveOrHold(t *testing.T) {
	run := with(task(2, "running"), working())
	run.Current = control.Attempt{ID: "a2", Item: "t2", Host: "devbox", State: "running", Window: "@1"}
	held := run
	held.Held = true
	ended := run
	ended.Current.State = "ended"
	planner := plan("approved")
	planner.Current = control.Attempt{ID: "a1", Item: planner.ID, Host: "devbox", State: "running", Window: "@2"}
	cases := map[string]struct {
		item   Item
		action recovery.Action
		want   string
	}{
		"restart":         {run, recovery.Restart, ""},
		"move":            {run, recovery.Move, ""},
		"held":            {held, recovery.Restart, "is held"},
		"ended":           {ended, recovery.Move, "no running session"},
		"hold ended":      {ended, recovery.Hold, ""},
		"hold running":    {run, recovery.Hold, "never stops a session"},
		"wake while held": {held, recovery.Wake, ""},
		"planner restart": {planner, recovery.Restart, ""},
		"planner move":    {planner, recovery.Move, "never moves"},
	}
	for name, c := range cases {
		v := view(plan("planned"), c.item)
		if c.item.Kind == "plan" {
			v = view(c.item)
		}
		v.Root.Coordinating = true
		if got := v.Recheck(decision(c.item, c.action)); !strings.Contains(got, c.want) || (c.want == "") != (got == "") {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

// Replaced verifies a restart on its old host, a move elsewhere, and a
// hold, and says what each still waits for.
func TestReplacedVerifiesTheNewSession(t *testing.T) {
	act := func(a recovery.Action) control.RecoveryAction {
		return control.RecoveryAction{Action: string(a), Seen: control.ActionSeen{Attempt: "a2", Host: "devbox"}}
	}
	waiting := recovered(2, "")
	again := with(task(2, "running"), working())
	again.Current = control.Attempt{ID: "a4", Item: "t2", Host: "mac", State: "running", Window: "@3"}
	home := again
	home.Current.Host = "devbox"
	held := task(2, "running")
	held.Held, held.HeldBy = true, control.HeldByRecovery
	cases := map[string]struct {
		item Item
		a    recovery.Action
		met  bool
		say  string
	}{
		"waiting":          {waiting, recovery.Move, false, "waits: its old session on host devbox is not yet released"},
		"moved":            {again, recovery.Move, true, "runs again as a4 on host mac"},
		"restart on mac":   {again, recovery.Restart, false, "but on host mac"},
		"restarted":        {home, recovery.Restart, true, "runs again as a4 on host devbox"},
		"not yet":          {task(2, "running"), recovery.Restart, false, "no new session running yet"},
		"held":             {held, recovery.Hold, true, "is held"},
		"held by operator": {func() Item { t := held; t.HeldBy = ""; return t }(), recovery.Hold, false, "is not held"},
	}
	for name, c := range cases {
		met, say := moveView(c.item).Replaced("t2", act(c.a))
		if met != c.met || !strings.Contains(say, c.say) {
			t.Errorf("%s: %v %q, want %v %q", name, met, say, c.met, c.say)
		}
	}
	if met, say := moveView().Replaced("t9", act(recovery.Move)); met || !strings.Contains(say, "no longer in the plan") {
		t.Errorf("a gone target: %v %q", met, say)
	}
}

// restarted is an approved plan whose planner recovery restarted on devbox,
// with a card it already wrote.
func restarted() View {
	p := plan("approved")
	p.Current = control.Attempt{ID: "a1", Item: p.ID, Host: "devbox", State: "ended", Window: "@2", Reason: control.EndMoved,
		MoveHost: "devbox", Recovery: "k"}
	p.Resume, p.Name = true, "demo-1"
	v := view(p, task(2, "todo"))
	v.Fleet = moveHosts()
	return v
}

// A restarted planner's old window is released first, closing it without a
// push; a new planner then starts as a resume, though cards exist, where a
// dead planner's plan would go on with them; never while the old one may
// still run.
func TestARestartedPlannerStartsAgainThoughCardsExist(t *testing.T) {
	v := restarted()
	v.Root.Strays = []Stray{{Attempt: v.Root.Current, Session: Session{Name: "demo-1", Host: "devbox", Live: true}}}
	acts := Decide(v)
	if len(acts) != 1 || acts[0].Kind != Release || !acts[0].Moved || !acts[0].Stopped || acts[0].Item != "p1" {
		t.Fatalf("with the old window: %+v", acts)
	}
	v = restarted()
	if got := shows(Decide(v)); got != "" {
		t.Errorf("before its release is recorded: %q", got)
	}
	v.Root.Current.MoveReleased = true
	if got := shows(Decide(v)); got != "dispatch p1 devbox claude true" {
		t.Errorf("once released: %q", got)
	}
	v.Fleet.Hosts[0].Live = []string{"demo-1"}
	if got := shows(Decide(v)); got != "" {
		t.Errorf("with the old window live again: %q", got)
	}
	v = restarted()
	v.Fleet.Hosts[0] = HostLoad{Name: "devbox", Unreachable: "ssh: exit 255"}
	if got := shows(Decide(v)); got != "" {
		t.Errorf("with devbox unread: %q", got)
	}
}
