package reconcile

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
)

func keyedFleet() Fleet {
	f := fleet(2)
	f.Now = t0
	f.DefaultHarness = "claude"
	f.HarnessRatio = map[string]int{"claude": 10, "codex": 1}
	f.Caps["codex"] = 4
	f.Hosts[0].Harnesses = []string{"codex", "claude"}
	f.Hosts[0].Status.APIKeys = []hostops.KeyStatus{{Name: "project", Harness: "codex", Ready: true}}
	f.CheckKeyHost = func(_, harness, host string) error {
		if host != "devbox" || harness != "codex" {
			return errors.New("outside the key scope")
		}
		return nil
	}
	return f
}

func TestKeyedPlacementRequiresScopeHarnessAndAdvertisedReadiness(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(*Fleet, *Want)
		wait  string
	}{
		{name: "ready despite subscription limit and sign-out", setup: func(f *Fleet, _ *Want) {
			f.Limits = []control.HarnessLimit{{Host: "devbox", Harness: "codex", Ended: t0, ResetsAt: t0.Add(time.Hour).Unix()}}
			f.Hosts[0].Status.SignedOut = []string{"codex"}
		}},
		{name: "outside host scope", setup: func(f *Fleet, _ *Want) { f.Hosts[0].Name = "spare" }, wait: "spare: outside the key scope"},
		{name: "outside harness scope", setup: func(_ *Fleet, w *Want) { w.Harness = "claude" }, wait: "devbox: outside the key scope"},
		{name: "no ratio fallback", setup: func(_ *Fleet, w *Want) { w.Harness = "" }, wait: "needs an explicit harness"},
		{name: "old status", setup: func(f *Fleet, _ *Want) { f.Hosts[0].Status.APIKeys = nil }, wait: "devbox does not advertise"},
		{name: "unready", setup: func(f *Fleet, _ *Want) {
			f.Hosts[0].Status.APIKeys[0].Ready = false
			f.Hosts[0].Status.APIKeys[0].Reason = "local key login is missing"
		}, wait: "local key login is missing"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, w := keyedFleet(), Want{ID: "keyed", Harness: "codex", APIKeyName: "project"}
			tc.setup(&f, &w)
			got := f.Place([]Want{w, {ID: "ordinary"}})
			if tc.wait == "" && (got[0].Host != "devbox" || got[0].Harness != "codex" || got[0].Rule != control.RuleCard) {
				t.Fatalf("keyed placement %+v", got[0])
			}
			if tc.wait != "" && (got[0].Host != "" || !strings.Contains(got[0].Wait, tc.wait) || !strings.Contains(got[0].Wait, "project")) {
				t.Fatalf("keyed wait %+v, want %q", got[0], tc.wait)
			}
			if got[1].Harness != "claude" || got[1].Wait != "" {
				t.Fatalf("ordinary placement %+v", got[1])
			}
		})
	}
}

func TestKeyedLimitDoesNotRecoverThroughSubscription(t *testing.T) {
	s := working()
	s.Limited, s.ResetsAt = true, t0.Add(-time.Hour).Unix()
	keyed := with(task(2, "running"), s)
	keyed.Current.APIKeyName, keyed.Current.Harness = "project", "codex"
	v := view(plan("planned"), keyed)
	v.Fleet = keyedFleet()
	if got := limit(v, keyed); len(got) != 0 {
		t.Fatalf("subscription recovery for keyed attempt: %+v", got)
	}
	if got := LimitChoices(v.Fleet, v.Tasks); len(got) != 0 {
		t.Fatalf("subscription move offered: %+v", got)
	}
	a := Action{Kind: EndAttempt, Item: keyed.ID, AtLimit: true}
	if f := v.Fleet.dyingAtLimit(v, []Action{a}); len(f.Limits) != 0 {
		t.Fatalf("keyed death leaked into subscription limits: %+v", f.Limits)
	}
}

func TestSubscriptionPauseLeavesTheOnlyKeyedHostAvailable(t *testing.T) {
	f := keyedFleet()
	f.Hosts[0].Paused, f.Hosts[0].PauseSubscriptionsOnly = true, true
	placed := f.Place([]Want{{ID: "keyed", Harness: "codex", APIKeyName: "project"}, {ID: "ordinary", Harness: "codex"}})
	if placed[0].Host != "devbox" || placed[1].Host != "" || !strings.Contains(placed[1].Wait, "paused") {
		t.Fatalf("placements on a subscription-paused host: %+v", placed)
	}
}
