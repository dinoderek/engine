package reconcile

import (
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/hostops"
)

func TestDeathTextNamesAnOOMKillAndItsPeak(t *testing.T) {
	for _, tc := range []struct {
		name string
		oom  *hostops.RunOOM
		want string
	}{
		{"a plain death", nil, "its session demo-2 has died"},
		{"an OOM kill with its peak", &hostops.RunOOM{Result: hostops.ResultOOMKill, MemoryPeak: 3 << 30}, "its session demo-2 was killed for running out of memory (memory peak 3.0 GiB)"},
		{"a peak in MiB", &hostops.RunOOM{Result: hostops.ResultOOMKill, MemoryPeak: 512 << 20}, "its session demo-2 was killed for running out of memory (memory peak 512.0 MiB)"},
		{"an OOM kill with no peak", &hostops.RunOOM{Result: hostops.ResultOOMKill}, "its session demo-2 was killed for running out of memory"},
	} {
		if got := DeathText("its session demo-2", Session{OOM: tc.oom}); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestMemorySizeUsesTheLargestUnit(t *testing.T) {
	for n, want := range map[int64]string{1: "1 B", 1023: "1023 B", 1024: "1.0 KiB", 1536 << 10: "1.5 MiB", 5 << 30: "5.0 GiB", 3 << 40: "3.0 TiB", 2048 << 40: "2048.0 TiB"} {
		if got := memorySize(n); got != want {
			t.Errorf("%d: %q, want %q", n, got, want)
		}
	}
}

// An ended session, or planner, that systemd says ran out of memory says so
// in the action's text; a death at a usage limit keeps its own.
func TestADeadSessionsActionNamesAnOOMKill(t *testing.T) {
	oom := &hostops.RunOOM{Result: hostops.ResultOOMKill, MemoryPeak: 2 << 30}
	s := gone()
	s.OOM = oom
	if a := one(t, view(plan("planned"), with(task(2, "running"), s))); !strings.Contains(a.Text, "its session demo-2 was killed for running out of memory (memory peak 2.0 GiB)") {
		t.Errorf("a task's session: %+v", a)
	}
	if a := Decide(view(with(plan("approved"), s)))[0]; a.Text != "the planner demo-1 was killed for running out of memory (memory peak 2.0 GiB)" {
		t.Errorf("a planner: %+v", a)
	}
	s.DiedAtLimit, s.ResetsAt = true, unix(3600e9)
	if a := one(t, view(plan("planned"), with(task(2, "running"), s))); !a.AtLimit || strings.Contains(a.Text, "memory") {
		t.Errorf("a death at a limit: %+v", a)
	}
}
