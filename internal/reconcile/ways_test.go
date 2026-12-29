package reconcile

import (
	"errors"
	"slices"
	"testing"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
)

// The ways to start a task are what the fewest repairs open, and only where
// none does, what its configuration rules out.
func TestTheWaysToStartAreThoseARepairOpens(t *testing.T) {
	t.Parallel()
	broken := func(f Fleet) Fleet {
		f.Hosts[0].Status.Unlaunchable = map[string]string{"claude": "no such file"}
		return f
	}
	unready := func(f Fleet) Fleet {
		f.Hosts[0].Ready = map[string]Readiness{"r1": {Known: true, Unready: "no toolchain"}}
		return f
	}
	keyed := func(f Fleet, err error) Fleet {
		f.CheckKeyHost = func(string, string, string) error { return err }
		f.Hosts[0].Status.APIKeys = []hostops.KeyStatus{{Name: "k", Harness: "claude", Ready: true}}
		return f
	}
	other := func(f Fleet, change func(*HostLoad)) Fleet { f = otherHost(f); change(&f.Hosts[1]); return f }
	onKey := Want{Harness: "claude", APIKeyName: "k"}
	for name, tc := range map[string]struct {
		fleet Fleet
		want  Want
		ways  []string
	}{
		"signed out":               {signedOut(fleet(2), "claude"), Want{}, []string{"signed-out/devbox/claude"}},
		"signed out, with no slot": {signedOut(fleet(0), "claude"), Want{}, []string{"signed-out/devbox/claude"}},
		"no binary":                {broken(fleet(2)), Want{}, []string{control.RefusedWay("devbox", "claude", "")}},
		"no tmux directory":        {tmuxCwdGone(fleet(2)), Want{}, []string{"unready/devbox"}},
		"unready for the repo":     {unready(fleet(2)), Want{}, []string{"unready/devbox/r1"}},
		"two repairs on one host":  {broken(signedOut(fleet(2), "claude")), Want{}, []string{"refused/devbox/claude&signed-out/devbox/claude"}},
		"another host that needs one": {other(broken(signedOut(fleet(2), "claude")), func(h *HostLoad) { h.Status.SignedOut = []string{"claude"} }),
			Want{}, []string{"signed-out/laptop/claude"}},
		"another host that does not run it": {other(signedOut(fleet(2), "claude"), func(h *HostLoad) { h.Harnesses = nil }), Want{}, []string{"signed-out/devbox/claude"}},
		"each of two hosts": {other(signedOut(fleet(2), "claude"), func(h *HostLoad) { h.Status.SignedOut = []string{"claude"} }),
			Want{}, []string{"signed-out/devbox/claude", "signed-out/laptop/claude"}},
		"a capability no host has":          {fleet(2), Want{Requires: []string{"gpu"}}, []string{"lacks/devbox/gpu"}},
		"a harness no host runs":            {other(fleet(2), func(h *HostLoad) { h.Harnesses = nil }), Want{Host: "laptop"}, []string{"not-run/laptop/claude"}},
		"a harness with no entry":           {fleet(2), Want{Harness: "absent"}, []string{"undefined/absent"}},
		"moved off the only host":           {fleet(2), Want{Avoid: "devbox"}, []string{"moved-off/devbox/t2"}},
		"a host with no entry":              {fleet(2), Want{Host: "gone"}, []string{"no-host/gone"}},
		"a key's refusal":                   {broken(keyed(fleet(2), nil)), onKey, []string{control.RefusedWay("devbox", "claude", "k")}},
		"signed out, of no matter to a key": {broken(keyed(signedOut(fleet(2), "claude"), nil)), onKey, []string{control.RefusedWay("devbox", "claude", "k")}},
		"a key the host lacks":              {keyed(fleet(2), errors.New("not declared")), onKey, []string{"api-key/devbox/claude/k"}},
		"an invalid card":                   {fleet(2), Want{Invalid: errors.New("bad")}, nil},
	} {
		tc.want.ID, tc.want.Repo = "t2", "r1"
		if p := tc.fleet.Place([]Want{tc.want})[0]; !p.Notify || !slices.Equal(p.Ways, tc.ways) {
			t.Errorf("%s: notify %v, ways %q, want %q (%s)", name, p.Notify, p.Ways, tc.ways, p.Wait)
		}
	}
	if p := fleet(0).Place([]Want{{ID: "t2", Repo: "r1"}})[0]; p.Notify || p.Ways != nil {
		t.Errorf("waiting for a slot: %+v", p)
	}
}

// A planner and a session that wait on a sign-in name it as a task's start does.
func TestASignInHoldsPlannersAndSessionsAsItHoldsTasks(t *testing.T) {
	t.Parallel()
	want := []string{"signed-out/devbox/claude"}
	planner := withFleet(view(plan("approved")), signedOut(fleet(2), "claude"))
	balanced := withFleet(planner, signedOut(fleet(2), "claude"))
	balanced.Fleet.PlannerRatio = true
	s := waitingFor(StallWait)
	s.Host, s.Harness, s.SignedOut = "devbox", "claude", true
	session := view(plan("planned"), with(task(2, "running"), s))
	for name, v := range map[string]View{"a planner": planner, "a balanced planner": balanced, "a session": session,
		"a task": withFleet(view(plan("planned"), task(2, "todo")), signedOut(fleet(2), "claude"))} {
		if got := Causes(v, nil, nil); len(got) != 1 || !slices.Equal(got[0].Ways, want) {
			t.Errorf("%s: causes %+v", name, got)
		}
	}
	// What only its own window ends is not the sign-in's.
	dialog, denied := s, s
	dialog.Dialog = true
	denied.Denial = &hostops.Denial{Tool: "Bash", Decision: "denied", At: s.WaitingSince}
	for name, s := range map[string]Session{"at a dialog": dialog, "denied": denied} {
		if got := Causes(view(plan("planned"), with(task(2, "running"), s)), nil, nil); len(got) != 1 || got[0].Ways != nil {
			t.Errorf("%s: causes %+v", name, got)
		}
	}
}
