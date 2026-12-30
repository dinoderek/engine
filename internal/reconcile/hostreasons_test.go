package reconcile

import (
	"errors"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
)

// Each host says whether it could run a waiting task at all, and what stands
// in the way now.
func TestHostReasonsTellAFullHostFromAnUnfitOne(t *testing.T) {
	t.Parallel()
	const harness = "claude"
	one := func(t *testing.T, f Fleet, w Want) (bool, string) {
		t.Helper()
		got := f.HostReasons(w)
		if len(got) != 1 || got[0].Host != "devbox" {
			t.Fatalf("reasons %+v", got)
		}
		return got[0].Compatible, got[0].Reason
	}
	docker := Want{ID: "t1", Harness: harness, Requires: []string{"docker"}}
	plain := Want{ID: "t2", Harness: harness}
	for name, c := range map[string]struct {
		want       Want
		change     func(*Fleet)
		compatible bool
		reason     string
	}{
		"no heavy slot": {docker, func(f *Fleet) { f.Hosts[0].FreeHeavySlots = 0 }, true, "no free heavy slot"},
		"no slot":       {plain, func(f *Fleet) { f.Hosts[0].FreeSlots = 0 }, true, "no free slot"},
		"room":          {plain, func(*Fleet) {}, true, "the next pass"},
		"cap":           {plain, func(f *Fleet) { f.Caps = map[string]int{harness: 0} }, true, "under its cap"},
		"unreachable":   {plain, func(f *Fleet) { f.Hosts[0].Unreachable = "timed out" }, true, "unreachable: timed out"},
		"unfit":         {docker, func(f *Fleet) { f.Hosts[0].Capabilities = nil }, false, "docker"},
	} {
		f := slotFleet(2, 1)
		c.change(&f)
		if compatible, reason := one(t, f, c.want); compatible != c.compatible || !strings.Contains(reason, c.reason) {
			t.Errorf("%s: compatible %v, %q; want %v, %q", name, compatible, reason, c.compatible, c.reason)
		}
	}
	if got := slotFleet(1, 1).HostReasons(Want{Invalid: errors.New("bad")}); got != nil {
		t.Errorf("an invalid task has hosts: %+v", got)
	}
}

// A host that could not be read is not one that the key cannot run on.
func TestAnUnreachableHostMayStillSuitAKeyedTask(t *testing.T) {
	t.Parallel()
	f := slotFleet(2, 1)
	f.CheckKeyHost = func(string, string, string) error { return nil }
	w := Want{ID: "t1", Harness: "claude", APIKeyName: "team"}
	if got := f.HostReasons(w); len(got) != 1 || got[0].Compatible {
		t.Fatalf("a host without the key: %+v", got)
	}
	f.Hosts[0].Unreachable = "timed out"
	if got := f.HostReasons(w); len(got) != 1 || !got[0].Compatible || got[0].Reason != "unreachable: timed out" {
		t.Fatalf("an unread host: %+v", got)
	}
	f.Hosts[0].Capabilities, w.Requires = nil, []string{"docker"}
	if got := f.HostReasons(w); len(got) != 1 || got[0].Compatible || !strings.Contains(got[0].Reason, "docker") {
		t.Fatalf("an unread host without a capability: %+v", got)
	}
}

// Every task that placement leaves out for a reason its records do not show
// says what it is.
func TestHeldBackTasksSayWhy(t *testing.T) {
	t.Parallel()
	free := func(*View) {}
	for name, c := range map[string]struct {
		change func(*View)
		want   string
	}{
		"startable":      {free, ""},
		"held":           {func(v *View) { v.Tasks[0].Held, v.Tasks[0].Withheld = true, true }, ""},
		"withheld":       {func(v *View) { v.Tasks[0].Withheld = true }, "recovery holds"},
		"limit":          {func(v *View) { v.Tasks[0].LimitHeld = true }, "usage limit"},
		"live window":    {func(v *View) { v.Tasks[0].Session = &Session{Live: true} }, "still open"},
		"unread session": {func(v *View) { v.Tasks[0].Session = &Session{Unknown: true} }, "could not be read"},
		"lint":           {func(v *View) { *v = withLint(*v) }, "fails its lint"},
		"unread move": {func(v *View) {
			v.Fleet.Hosts[0].Unreachable = "timed out"
			v.Tasks[0].Current = control.Attempt{ID: "a1", Host: "devbox", State: "ended", Reason: control.EndMoved}
		}, "could not be read"},
	} {
		v := view(plan("planned"), task(1, "todo"))
		v.Fleet = slotFleet(1, 1)
		c.change(&v)
		got := HeldBack(v)
		if c.want == "" && len(got) != 0 || c.want != "" && (len(got) != 1 || got[0].Want.ID != "t1" || !strings.Contains(got[0].Reason, c.want)) {
			t.Errorf("%s: %+v, want %q", name, got, c.want)
		}
	}
}
