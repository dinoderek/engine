package control

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func reject409(t *testing.T, err error, what string) {
	t.Helper()
	if p := (*Problem)(nil); !errors.As(err, &p) || p.Status != 409 {
		t.Errorf("%s: %v, want a 409", what, err)
	}
}

func TestTheSessionSettingsAndHost(t *testing.T) {
	t.Parallel()
	s := service(t)
	s.Hosts = func() HostStatus {
		return HostStatus{At: time.Date(2026, 11, 7, 9, 0, 0, 0, time.UTC), Hosts: []HostRow{{Name: "devbox"}, {Name: "mac"}}}
	}
	repo, plan := repoPlan(t, s)
	in := newInitiative(t, s, repo.ID)
	settings := func(op_, host string) string {
		t.Helper()
		return call(t, s, op, Request{Op: op_, Body: host}).InitiativeSettings.Host
	}
	if got := settings(OpInitiativeSettings, ""); got != "" {
		t.Errorf("at first the host is %q", got)
	}
	settings(OpInitiativeSettingsChange, "mac")
	reject(t, s, op, Request{Op: OpInitiativeSettingsChange, Body: "elsewhere"}, 400)
	if got := settings(OpInitiativeSettings, ""); got != "mac" {
		t.Errorf("then it is %q", got)
	}
	call(t, s, op, Request{Op: OpSessionOpen, ID: in.ID})
	host := func() (at string) {
		t.Helper()
		if err := s.Store.Read(t.Context(), func(tx *Tx) error { at = tx.SessionWork(s.now())[0].Host; return nil }); err != nil {
			t.Fatal(err)
		}
		return at
	}
	if host() != "mac" {
		t.Errorf("it opens on %q", host())
	}
	edit := func(v string) Request {
		return Request{Op: "edit", ID: in.ID, Version: itemOf(t, s, in.ID).Version, Set: []string{"host"}, Item: Item{Host: v}}
	}
	call(t, s, op, edit("devbox"))
	if host() != "devbox" {
		t.Errorf("its own host is %q", host())
	}
	reject(t, s, op, edit("elsewhere"), 400)
	call(t, s, op, edit(""))
	if settings(OpInitiativeSettingsChange, ""); host() != "" {
		t.Errorf("cleared, it is %q", host())
	}
	reject(t, s, op, Request{Op: "edit", ID: plan.ID, Version: plan.Version, Set: []string{"host"}, Item: Item{Host: "mac"}}, 400)
	reject(t, s, op, Request{Op: "create", Item: Item{Kind: "plan", Repo: repo.ID, Title: "x", Body: "x", Host: "mac"}}, 400)
}

func TestASessionOpensClosesAndIsReplaced(t *testing.T) {
	t.Parallel()
	s := service(t)
	changed := 0
	s.SessionChanged = func() { changed++ }
	repo, plan := repoPlan(t, s)
	in := newInitiative(t, s, repo.ID)
	source := func(change func(*SessionSource)) Request {
		c := SessionSource{Conversation: "c9", Dir: "/work", Host: "mac", Harness: "claude"}
		change(&c)
		return Request{Op: OpSessionAttach, ID: in.ID, Session: &c}
	}
	if show(t, s, op, in.ID).Kept != nil {
		t.Error("it has a session before any was opened")
	}
	reject(t, s, op, Request{Op: OpSessionClose, ID: in.ID}, 409)
	reject(t, s, op, Request{Op: OpSessionOpen, ID: plan.ID}, 404)
	reject(t, s, op, Request{Op: OpSessionAttach, ID: in.ID}, 400)
	reject(t, s, op, Request{Op: OpSessionOpen, ID: in.ID, Session: &SessionSource{}}, 400)
	reject(t, s, op, source(func(c *SessionSource) { c.Conversation = "" }), 400)
	reject(t, s, op, source(func(c *SessionSource) { c.Conversation = "c\n9" }), 400)
	reject(t, s, op, source(func(c *SessionSource) { c.Dir = "work" }), 400)
	if changed != 0 {
		t.Errorf("refusals woke the loop %d times", changed)
	}

	a, first := openSession(t, s, in)
	if err := s.SessionOpened(first.ID, "@1", "key"); err != nil {
		t.Fatal(err)
	}
	if v := show(t, s, op, in.ID).Kept; v.Window != "@1" || v.Host != "devbox" || v.Sight.State != "unknown" || changed != 1 {
		t.Errorf("opened: %+v, the loop woke %d times", v, changed)
	}
	if err := s.ReserveSession(in.ID, "devbox", "devbox", "claude", "c2"); err == nil {
		t.Error("a second attempt was reserved")
	}
	attached := call(t, s, op, source(func(*SessionSource) {})).Initiative.Kept
	if attached.Attempt != "" || len(attached.Left) != 1 || attached.Left[0] != (LeftSession{Host: "devbox", Attempt: first.ID}) || attached.Source.Conversation != "c9" || !attached.Open {
		t.Errorf("attached: %+v", attached)
	}
	// The one before can do nothing more, nor be brought back.
	reject(t, s, a, Request{Op: "say", ID: in.ID, Body: "Still here"}, 403)
	for what, err := range map[string]error{"opened": s.SessionOpened(first.ID, "@1", ""), "alive": s.SessionAlive(first.ID, "", "", true),
		"waits": s.SessionWaits(first.ID, "x", nil, false), "halted": s.HaltSession(first.ID, "x", nil), "replaced": s.ReplaceSession(first.ID, "x", false, nil)} {
		if err == nil {
			t.Errorf("an ended attempt was %s", what)
		}
	}
	reject409(t, s.ReserveSession(in.ID, "devbox", "devbox", "claude", "c2"), "a copy away from its conversation")
	reject409(t, s.ReserveSession(in.ID, "devbox", "mac", "codex", "c2"), "a copy on another harness")
	_, second := reserveOn(t, s, in, "mac")
	// The operator may move the window's pane: attach follows it.
	for _, window := range []string{"@9", ""} { // an empty one tells nothing
		if err := s.SessionAlive(second.ID, window, "", true); err != nil {
			t.Fatal(err)
		}
		if got := show(t, s, op, in.ID).Kept.Window; got != "@9" {
			t.Errorf("moved, its window is %q", got)
		}
	}
	call(t, s, op, Request{Op: OpSessionClose, ID: in.ID})
	v := show(t, s, op, in.ID).Kept
	if v.Open || v.Source != nil || len(v.Left) != 2 || v.Left[1].Attempt != second.ID {
		t.Errorf("closed: %+v", v)
	}
	if err := s.LeftClosed(in.ID, v.Left, ""); err != nil {
		t.Fatal(err)
	}
	if v = show(t, s, op, in.ID).Kept; len(v.Left) != 0 || v.Worktree != "" {
		t.Errorf("its windows closed: %+v", v)
	}
	if err := s.LeftClosed(plan.ID, nil, ""); err == nil {
		t.Error("a plan's session was closed")
	}
}

// Deleting ends the session and its credential; restoring opens nothing.
func TestADeletedInitiativeKeepsNoSession(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, _ := repoPlan(t, s)
	in := newInitiative(t, s, repo.ID)
	a, _ := openSession(t, s, in)
	call(t, s, op, Request{Op: "delete", ID: in.ID})
	reject(t, s, a, Request{Op: "say", ID: in.ID, Body: "Still here"}, 403)
	reject(t, s, op, Request{Op: OpSessionOpen, ID: in.ID}, 409)
	call(t, s, op, Request{Op: "restore", ID: in.ID})
	if v := show(t, s, op, in.ID).Kept; v.Open || v.Attempt != "" || len(v.Left) != 1 {
		t.Errorf("restored: %+v", v)
	}
	if b, _ := openSession(t, s, in); b.Attempt == a.Attempt {
		t.Error("its attempt came back")
	}
}

// A session is never coordinated: the operator's stop, and a prompt whose
// text did not arrive, name what does end it.
func TestAnInitiativesAttemptIsNotAWorkers(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, _ := repoPlan(t, s)
	in := newInitiative(t, s, repo.ID)
	_, at := openSession(t, s, in)
	for _, name := range []string{"stop", "run", "move", "resume", "drop", "approve"} {
		if out, err := s.Execute(op, Request{Op: name, ID: in.ID, Body: "x", Key: Secret(), Version: in.Version}); err == nil {
			t.Errorf("%s: %+v", name, out)
		}
	}
	if got := itemOf(t, s, in.ID); got.Attempt != at.ID || got.State != InitiativeOpen {
		t.Errorf("it changed: %+v", got)
	}
	var out Attempt
	if err := s.Store.Read(t.Context(), func(tx *Tx) error { out, _ = tx.Attempt(at.ID); return nil }); err != nil || out.State != "dispatching" || strings.Contains(out.Reason, "stop") {
		t.Errorf("its attempt: %+v, %v", out, err)
	}
}

// Whatever closes an initiative, its session closes with it.
func TestAClosedInitiativeKeepsNoSession(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, _ := repoPlan(t, s)
	in := newInitiative(t, s, repo.ID)
	a, _ := openSession(t, s, in)
	if err := s.EndClosed(in.ID); err != nil || !show(t, s, op, in.ID).Kept.Open {
		t.Errorf("an open one's session ended: %v", err)
	}
	if err := s.write(func(tx *Tx) error {
		item := tx.item(in.ID)
		item.State = "closed"
		tx.PutItem(item)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.EndClosed(in.ID); err != nil {
		t.Fatal(err)
	}
	reject(t, s, a, Request{Op: "say", ID: in.ID, Body: "Still here"}, 403)
	if v := show(t, s, op, in.ID).Kept; v.Open || len(v.Left) != 1 {
		t.Errorf("closed: %+v", v)
	}
}
