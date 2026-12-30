package reconcile

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/session"
)

// slotFleet is fleet with devbox's slots known: four, two of them heavy.
func slotFleet(free, freeHeavy int) Fleet {
	f := fleet(free)
	f.Now, f.Heavy = t0, []string{"docker"}
	h := &f.Hosts[0]
	h.Capabilities, h.FreeHeavySlots = []string{"docker"}, freeHeavy
	h.Status.Slots, h.Status.HeavySlots = 4, 2
	return f
}

func heavyTask(n int) Item {
	t := task(n, "todo")
	t.Requires = []string{"docker"}
	return t
}

// Every ready task that does not start has its reason, unkeyed ones too: one
// that needs a heavy slot while ordinary slots are free, and one beyond the
// free slots; the fleet left is the one after the others start.
func TestWaitsGiveEveryReadyTaskThatDoesNotStartItsReason(t *testing.T) {
	blocked := task(5, "todo", "t1")
	blocked.Blocked = []string{"t1"}
	v := view(plan("planned"), heavyTask(1), task(2, "todo"), task(3, "todo"), task(4, "todo"), blocked, task(6, "done"))
	v.Fleet = slotFleet(2, 0)
	waits, left := Waits(v)
	var got []string
	for _, w := range waits {
		got = append(got, w.Want.ID+": "+w.Reason)
	}
	if len(got) != 2 || !strings.HasPrefix(got[0], "t1: no free heavy slot on devbox") || !strings.HasPrefix(got[1], "t4: no free slot on devbox") {
		t.Fatalf("waits %q", got)
	}
	if left.Hosts[0].FreeSlots != 0 || v.Fleet.Hosts[0].FreeSlots != 2 {
		t.Errorf("free slots left %d, in the view %d", left.Hosts[0].FreeSlots, v.Fleet.Hosts[0].FreeSlots)
	}
}

// No task waits on placement while its plan's own step comes first.
func TestNoTaskWaitsBeforeItsPlanIsPlanned(t *testing.T) {
	for name, v := range map[string]View{"approved": view(plan("approved"), task(1, "todo")), "lint fails": withLint(view(plan("planned"), task(1, "todo")))} {
		v.Fleet = slotFleet(0, 0)
		if waits, _ := Waits(v); len(waits) != 0 {
			t.Errorf("%s: %+v", name, waits)
		}
	}
}

func TestAFreeSlotSaysWhyItIsNotUsed(t *testing.T) {
	limited := []control.HarnessLimit{{Host: "devbox", Harness: "claude", Ended: t0, ResetsAt: t0.Add(time.Hour).Unix()}}
	heavy, light := Waiting{Want: Want{ID: "t1", Requires: []string{"docker"}}, Reason: "no free heavy slot"}, Waiting{Want: Want{ID: "t2"}, Reason: "claude is at its cap of 4 sessions"}
	for _, tc := range []struct {
		name  string
		setup func(*Fleet)
		waits []Waiting
		want  string
	}{
		{"nothing ready", nil, nil, "2 of 4, 1 of 2 heavy; nothing-ready"},
		{"every slot busy", func(f *Fleet) { f.Hosts[0].FreeSlots = 0 }, []Waiting{light}, "4 of 4, 1 of 2 heavy"},
		{"light work only", func(f *Fleet) { f.Hosts[0].FreeHeavySlots, f.Hosts[0].Heavy = 0, 2 }, []Waiting{light, heavy},
			"2 of 4, 2 of 2 heavy; no-heavy-slot t1: it needs a heavy slot"},
		{"a usage limit", func(f *Fleet) { f.Limits = limited }, []Waiting{light}, "2 of 4, 1 of 2 heavy; limited claude; usage-limit t2: "},
		{"a cap", nil, []Waiting{light}, "2 of 4, 1 of 2 heavy; other t2: claude is at its cap"},
		{"a lack", nil, []Waiting{{Want: Want{ID: "t3", Requires: []string{"gpu"}}}}, "2 of 4, 1 of 2 heavy; other t3: devbox lacks gpu"},
		{"a task tied to another host", nil, []Waiting{{Want: Want{ID: "t4", Host: "mac"}}}, "2 of 4, 1 of 2 heavy; other t4: it can only start on mac"},
		{"no harness it may use", nil, []Waiting{{Want: Want{ID: "t5", APIKeyName: "k"}, Reason: "needs a harness"}}, "2 of 4, 1 of 2 heavy; other t5: needs a harness"},
		{"paused", func(f *Fleet) { f.Hosts[0].Paused = true }, []Waiting{light}, "2 of 4, 1 of 2 heavy; paused; paused"},
		{"held by an upgrade", func(f *Fleet) { f.Hosts[0].Record = heldHost }, nil, "2 of 4, 1 of 2 heavy; paused; paused held until"},
		{"unreachable", func(f *Fleet) { f.Hosts[0].Unreachable = "no route" }, []Waiting{light}, "0 of 0, 0 of 0 heavy; unreachable no route"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := slotFleet(2, 1)
			f.Hosts[0].Heavy = 1
			if tc.setup != nil {
				tc.setup(&f)
			}
			uses := SlotUses(f, tc.waits)
			if len(uses) != 1 || uses[0].Host != "devbox" || uses[0].Unreachable != (tc.name == "unreachable") {
				t.Fatalf("uses %+v", uses)
			}
			if got := showUse(uses[0]); !strings.HasPrefix(got, tc.want) || tc.want == "4 of 4, 1 of 2 heavy" && got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func showUse(u control.SlotUse) string {
	out := fmt.Sprintf("%d of %d, %d of %d heavy", u.Busy, u.Slots, u.HeavyBusy, u.HeavySlots)
	if u.Paused {
		out += "; paused"
	}
	if len(u.Limited) > 0 {
		out += "; limited " + strings.Join(u.Limited, ",")
	}
	if u.Idle != nil {
		out += strings.TrimRight("; "+u.Idle.Code+" "+u.Idle.Detail, " ")
	}
	return out
}

// A host's heavy sessions are counted by their runs, live ones only.
func TestLoadCountsLiveHeavySessions(t *testing.T) {
	run := func(name string, heavy bool) hostops.Run {
		return hostops.Run{Name: name, Record: session.Record{Name: name, Harness: "claude", Heavy: heavy}}
	}
	st := hostops.Status{Runs: []hostops.Run{run("a", true), run("b", false), run("c", true)},
		Windows: []hostops.Window{{Name: "a", Alive: true}, {Name: "b", Alive: true}, {Name: "c"}}}
	if l := Load("devbox", nil, nil, st, nil); l.Heavy != 1 {
		t.Errorf("%d heavy sessions, want 1", l.Heavy)
	}
}

// The length a harness reports for a window changes no placement: the
// thresholds go by the window's key.
func TestAWindowsLengthChangesNoPlacement(t *testing.T) {
	for used, want := range map[float64]string{89: "claude", 90: "codex"} {
		f := quotaFleet([]session.Quota{reading("claude", 0, map[string]float64{"five_hour": used})}, nil)
		for _, minutes := range []int64{0, 300, 10080} {
			q := f.Hosts[0].Status.Quota["claude"]
			w := q.Windows["five_hour"]
			w.Minutes = minutes
			q.Windows["five_hour"] = w
			if got, _, err := f.harnesses(Want{}, nil); err != nil || got[0] != want {
				t.Errorf("%v%% of %d minutes: %v, %v; want %s first", used, minutes, got, err, want)
			}
		}
	}
}

func TestUsableSlotsAfterPlacement(t *testing.T) {
	t.Parallel()
	f := slotFleet(3, 1)
	if f.UsableSlots(want(heavyTask(1))) != 1 || f.UsableSlots(Want{}) != 3 || f.UsableSlots(Want{Host: "elsewhere"}) != 0 {
		t.Fatal("wrong capacity")
	}
	v := view(plan("planned"), task(1, "todo"))
	f.Caps[f.DefaultHarness] = 1
	v.Fleet = f
	_, after := Waits(v)
	if after.UsableSlots(Want{}) != 0 || f.UsableSlots(Want{}) != 3 {
		t.Fatal("the reservation must count against the harness cap only after placement")
	}
}

// A task placed on a lent slot takes none of its own: its lender's slot,
// heavy or not, and session are charged already.
func TestWaitsChargeALoanToItsLenderAlone(t *testing.T) {
	t.Parallel()
	for name, it := range map[string]Item{"ordinary": task(1, "todo"), "heavy": heavyTask(1)} {
		heavy := name == "heavy"
		v := view(plan("planned"), it)
		v.Fleet = slotFleet(2, 1)
		h := &v.Fleet.Hosts[0]
		h.Sessions, h.Heavy = map[string]int{"claude": 1}, 1
		v.Fleet.Caps = map[string]int{"claude": 1}
		v.Fleet.Credits = []Credit{{Attempt: "a9", Host: "devbox", Harness: "claude", Heavy: heavy}}
		waits, after := Waits(v)
		got := after.Hosts[0]
		if len(waits) != 0 || got.Lending != 1 || got.FreeSlots != 2 || got.FreeHeavySlots != 1 || got.Heavy != 1 || got.Sessions["claude"] != 1 {
			t.Errorf("%s: waits %+v, %+v", name, waits, got)
		}
	}
}
