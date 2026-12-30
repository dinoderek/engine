package reconcile

import (
	"errors"
	"strings"
	"testing"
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
