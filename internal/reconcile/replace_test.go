package reconcile

import (
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/recovery"
)

// recoveredBy is moved, but by recovery's action k: a restart when host is
// devbox, else a move.
func recoveredBy(n int, host string) Item {
	t := moved(n, "running", host, "")
	t.Current.Recovery = "k"
	return t
}

// Recovery's restart or move is placed only once the old session's release
// is recorded: never blind, however long its host goes unread or if it left
// hosts.toml. A move elsewhere also waits for good on work the release left
// that origin lacks, or on a release reporting no head to check the resume
// against; a restart in place does not, as that work stays there. A wait
// only a host or the operator ends is told once.
func TestARecoveryMoveWaitsForTheOldSessionsRelease(t *testing.T) {
	released := func(t Item, left string) Item {
		t.Current.MoveReleased, t.Current.MoveLeft, t.Current.MoveHead = true, left, "abc123"
		return t
	}
	headless := func(t Item) Item {
		t = released(t, "")
		t.Current.MoveHead = ""
		return t
	}
	cases := map[string]struct {
		task   Item
		devbox HostLoad
		want   string
		wait   string
	}{
		"released":                  {task: released(recoveredBy(2, ""), ""), want: "dispatch t2 mac claude true"},
		"restart released":          {task: released(recoveredBy(2, "devbox"), "2 commits"), want: "dispatch t2 devbox claude true"},
		"left work":                 {task: released(recoveredBy(2, ""), "2 commits on b"), wait: "left work origin lacks (2 commits on b)"},
		"not released":              {task: recoveredBy(2, ""), want: "notice t2 move-wait/a2", wait: "is not yet released"},
		"unread":                    {task: recoveredBy(2, ""), devbox: HostLoad{Name: "devbox", Unreachable: "ssh: exit 255"}, want: "notice t2 move-wait/a2", wait: "could not be read"},
		"released, then unread":     {task: released(recoveredBy(2, ""), ""), devbox: HostLoad{Name: "devbox", Unreachable: "ssh: exit 255"}, want: "dispatch t2 mac claude true"},
		"gone from hosts.toml":      {task: recoveredBy(2, ""), devbox: HostLoad{Name: "elsewhere"}, want: "notice t2 move-wait/a2", wait: "no longer in hosts.toml"},
		"released, no head":         {task: headless(recoveredBy(2, "")), want: "notice t2 move-wait/a2", wait: "reported no branch head"},
		"restart, no head":          {task: headless(recoveredBy(2, "devbox")), want: "dispatch t2 devbox claude true"},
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

// A restart in place waiting on its unread host says it resumes there,
// and offers a move elsewhere, never one blind onto that host.
func TestARestartWaitingOnAnUnreadHostSaysSo(t *testing.T) {
	v := moveView(recoveredBy(2, "devbox"))
	v.Fleet.Hosts[0] = HostLoad{Name: "devbox", Unreachable: "ssh: exit 255"}
	acts := Decide(v)
	if len(acts) != 1 || !strings.Contains(acts[0].Parts.Lead, "before it resumes there") || acts[0].Parts.Next != "engine task move t2 --yes" {
		t.Fatalf("actions %+v", acts)
	}
}

// A move whose release reported no head says moving it again resumes it,
// never that its released session may still push.
func TestAHeadlessReleaseSaysAMoveResumesIt(t *testing.T) {
	mv := recoveredBy(2, "")
	mv.Current.MoveReleased = true
	acts := Decide(moveView(mv))
	if len(acts) != 1 || !strings.Contains(acts[0].Parts.Lead, "reported no branch head") || strings.Contains(acts[0].Parts.Detail, "still push") {
		t.Fatalf("actions %+v", acts)
	}
}

// An old window seen live again after its release still holds the
// replacement: there is never a second writer.
func TestALiveOldWindowHoldsTheReplacement(t *testing.T) {
	mv := recoveredBy(2, "")
	mv.Current.MoveReleased, mv.Current.MoveHead = true, "abc123"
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
// item, a session not running, a planner's move, a hold of a running
// session, and a restart or move no host could take are refused; other
// actions are not.
func TestRecheckOfARestartMoveOrHold(t *testing.T) {
	run := with(task(2, "running"), working())
	run.Current = control.Attempt{ID: "a2", Item: "t2", Host: "devbox", Harness: "claude", State: "running", Window: "@1"}
	held := run
	held.Held = true
	ended := run
	ended.Current.State = "ended"
	gpu := run
	gpu.RepoRequires = []string{"gpu"}
	keyed := run
	keyed.Current.APIKeyName, keyed.Current.Harness = "k", "codex"
	planner := plan("approved")
	planner.Current = control.Attempt{ID: "a1", Item: planner.ID, Host: "devbox", Harness: "claude", State: "running", Window: "@2"}
	paused := func(f *Fleet) { f.Hosts[0].Paused = true }
	macGone := func(f *Fleet) { f.Hosts = f.Hosts[:1] }
	cases := map[string]struct {
		item   Item
		action recovery.Action
		fleet  func(*Fleet)
		want   string
	}{
		"restart":           {run, recovery.Restart, nil, ""},
		"move":              {run, recovery.Move, nil, ""},
		"held":              {held, recovery.Restart, nil, "is held"},
		"ended":             {ended, recovery.Move, nil, "no running session"},
		"hold ended":        {ended, recovery.Hold, nil, ""},
		"hold running":      {run, recovery.Hold, nil, "never stops a session"},
		"wake while held":   {held, recovery.Wake, nil, ""},
		"planner restart":   {planner, recovery.Restart, nil, ""},
		"planner move":      {planner, recovery.Move, nil, "never moves"},
		"restart, paused":   {run, recovery.Restart, paused, "host devbox cannot take t2's restart"},
		"planner, paused":   {planner, recovery.Restart, paused, "cannot take p1's restart"},
		"move, one host":    {run, recovery.Move, macGone, "no other host can take t2"},
		"move, mac unread":  {run, recovery.Move, func(f *Fleet) { f.Hosts[1].Unreachable = "ssh: exit 255" }, "no other host"},
		"move, mac unready": {run, recovery.Move, func(f *Fleet) { f.Hosts[1].Ready = map[string]Readiness{"r1": {Known: true, Unready: "no go"}} }, "no other host"},
		"keyed, no harness": {keyed, recovery.Move, func(f *Fleet) { f.Hosts[1].Harnesses = []string{"claude"} }, "no other host"},
		"keyed, its harness": {keyed, recovery.Move, func(f *Fleet) {
			f.CheckKeyHost = func(string, string, string) error { return nil }
			f.Hosts[1].Status.APIKeys = []hostops.KeyStatus{{Name: "k", Harness: "codex", Ready: true}}
		}, ""},
		"move, mac lacks a capability": {gpu, recovery.Move, func(f *Fleet) { f.Hosts[0].Capabilities = []string{"gpu"} }, "no other host"},
		"restart, has the capability":  {gpu, recovery.Restart, func(f *Fleet) { f.Hosts[0].Capabilities = []string{"gpu"} }, ""},
		"move, mac cannot launch": {run, recovery.Move, func(f *Fleet) {
			f.Hosts[1].Status.Unlaunchable = map[string]string{"claude": "gone", "codex": "gone"}
		}, "no other host"},
		"restart, usage limit": {run, recovery.Restart, func(f *Fleet) {
			f.Limits = []control.HarnessLimit{{Host: "devbox", Harness: "claude", Live: true}}
		}, "cannot take t2's restart"},
		"restart, signed out": {run, recovery.Restart, func(f *Fleet) {
			f.Hosts[0].Status.SignedOut = []string{"claude"}
		}, "cannot take t2's restart"},
	}
	for name, c := range cases {
		v := view(plan("planned"), c.item)
		if c.item.Kind == "plan" {
			v = view(c.item)
		}
		v.Fleet = moveHosts()
		if c.fleet != nil {
			c.fleet(&v.Fleet)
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
	waiting := recoveredBy(2, "")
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
		MoveHost: "devbox", MoveHarness: "codex", Recovery: "k"}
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
	if got := shows(Decide(v)); got != "dispatch p1 devbox codex true" {
		t.Errorf("once released, on its own harness though the default changed: %q", got)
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

// A release says who moved the task: the operator, its own session, or
// recovery's restart or move.
func TestAReleaseSaysWhoMovedTheTask(t *testing.T) {
	for host, want := range map[string]string{"devbox": "recovery restarts its session", "": "recovery moved its task"} {
		mv := recoveredBy(2, host)
		mv.Strays = []Stray{{Attempt: mv.Current, Session: Session{Name: mv.Name, Host: "devbox", Live: true}}}
		if acts := releaseMoved(moveView(mv)); len(acts) != 1 || acts[0].Text != want {
			t.Errorf("host %q: %+v", host, acts)
		}
	}
	if got := movedText(Item{}, moved(2, "running", "", "").Current); got != "the operator moved its task" {
		t.Errorf("operator: %q", got)
	}
	theirs := moved(2, "running", "", "").Current
	theirs.Director = "n3"
	if got := movedText(Item{}, theirs); got != "the session of n3 moved its task" {
		t.Errorf("its initiative's session: %q", got)
	}
	own := moved(2, "running", "", "").Current
	own.OwnMove = time.Unix(1, 0)
	dropped := Item{State: control.StateCancelled, Dropped: &control.Drop{Director: "n3"}}
	if got := movedText(dropped, moved(2, "running", "", "").Current); got != "the session of n3 dropped it" {
		t.Errorf("a drop by the initiative's session: %q", got)
	}
	if got := movedText(Item{}, own); got != "its own session moved its task" {
		t.Errorf("its session: %q", got)
	}
}
