package recovery

import (
	"slices"
	"strings"
	"testing"
)

func TestDefaultIsAutoForEveryClassWithEveryActionAndDefaultLimits(t *testing.T) {
	p := Default()
	if p.Mode != Auto || DefaultMode != Auto {
		t.Errorf("mode %s, default %s; want auto", p.Mode, DefaultMode)
	}
	want := map[string]int{MaxConcurrent: 1, DiagnosisSeconds: 120, MaxDiagnoses: 3, MaxInterventions: 2, MaxWaitMinutes: 30}
	for key, n := range want {
		if p.Limit(key) != n {
			t.Errorf("%s = %d, want %d", key, p.Limit(key), n)
		}
	}
	for _, c := range Classes {
		if got := p.Class(c); got.Mode != Auto || !slices.Equal(got.Actions, Supported(c)) {
			t.Errorf("%s: %+v, want auto with %v", c, got, Supported(c))
		}
	}
	off := Off()
	if off.Revision == Default().Revision || off.Mode != Legacy {
		t.Errorf("Off is %+v, want legacy apart from the default", off)
	}
	for _, c := range Classes {
		if got := off.Class(c).Mode; got != Legacy {
			t.Errorf("Off: %s is %s, want legacy", c, got)
		}
	}
}

func TestSupportedActions(t *testing.T) {
	want := map[Class]string{
		Merge:    "wait probe wake rework escalate",
		Session:  "wait wake restart move escalate",
		Death:    "wait resume restart move hold escalate",
		Dispatch: "wait probe reassign reconcile escalate",
		Limit:    "wait resume move escalate",
		Host:     "wait probe pause evacuate unpause escalate",
		Cleanup:  "wait retry-cleanup preserve escalate",
		Server:   "wait probe start-service escalate",
	}
	for _, c := range Classes {
		got := strings.ReplaceAll(join(Supported(c)), ",", "")
		if got != want[c] {
			t.Errorf("%s: %s, want %s", c, got, want[c])
		}
	}
	// Supported hands out a copy.
	s := Supported(Merge)
	s[0] = Move
	if Supported(Merge)[0] != Wait {
		t.Error("Supported shares its slice")
	}
}

func TestClassModeOnlyNarrows(t *testing.T) {
	cases := []struct {
		global, class, want Mode
	}{
		{Auto, "", Auto},
		{Auto, Advise, Advise},
		{Auto, Legacy, Legacy},
		{Advise, Auto, Advise},
		{Advise, Legacy, Legacy},
		{Legacy, Auto, Legacy},
		{"", Auto, Auto},
		{"", Advise, Advise},
		{"", Legacy, Legacy},
	}
	for _, c := range cases {
		p := Effective(Settings{Mode: c.global, Classes: map[Class]Stated{Host: {Mode: c.class}}})
		if got := p.Class(Host).Mode; got != c.want {
			t.Errorf("global %q, class %q: %s, want %s", c.global, c.class, got, c.want)
		}
		if got := p.Class(Merge).Mode; got != p.Mode {
			t.Errorf("an unstated class follows the global mode: %s, want %s", got, p.Mode)
		}
	}
}

func TestAllowlistsIntersectAndKeepEscalate(t *testing.T) {
	list := func(actions ...Action) Allowlist { return Allowlist{Set: true, Actions: actions} }
	cases := []struct {
		name          string
		global, class Allowlist
		want          []Action
	}{
		{"unrestricted", Allowlist{}, Allowlist{}, []Action{Wait, Wake, Restart, Move, Escalate}},
		{"global only", list(Wait, Restart, Pause), Allowlist{}, []Action{Wait, Restart, Escalate}},
		{"class only", Allowlist{}, list(Wake, Wait), []Action{Wait, Wake, Escalate}},
		{"both", list(Wait, Wake, Move), list(Wake, Move, Restart), []Action{Wake, Move, Escalate}},
		{"empty class list", Allowlist{}, list(), []Action{Escalate}},
		{"empty global list", list(), list(Wait), []Action{Escalate}},
		{"escalate stated", Allowlist{}, list(Escalate), []Action{Escalate}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := Effective(Settings{Mode: Auto, Actions: c.global, Classes: map[Class]Stated{Session: {Actions: c.class}}})
			if got := p.Class(Session).Actions; !slices.Equal(got, c.want) {
				t.Errorf("got %v, want %v", got, c.want)
			}
			if !p.Allows(Session, Escalate) {
				t.Error("escalate is always allowed")
			}
			for _, other := range Classes {
				if !p.Allows(other, Escalate) {
					t.Errorf("%s lost escalate", other)
				}
			}
		})
	}
	p := Effective(Settings{Classes: map[Class]Stated{Session: {Actions: list()}}})
	if p.Allows(Session, Wait) || !p.Allows(Merge, Wait) {
		t.Error("an empty class list narrows only its class")
	}
}

func TestLimitsOverrideDefaults(t *testing.T) {
	p := Effective(Settings{Limits: map[string]int{MaxConcurrent: 4, MaxInterventions: 0}})
	if p.Limit(MaxConcurrent) != 4 || p.Limit(MaxInterventions) != 0 || p.Limit(MaxDiagnoses) != 3 {
		t.Errorf("limits: %v", p.Limits)
	}
}

func TestRevisionNamesTheEffectivePolicy(t *testing.T) {
	same := []Settings{
		{},
		{Mode: Auto},
		{Limits: map[string]int{MaxConcurrent: 1, MaxWaitMinutes: 30}},
		// A class mode above the ceiling has no effect.
		{Classes: map[Class]Stated{Host: {Mode: Auto}}},
		// An allowlist naming every supported action has no effect.
		{Classes: map[Class]Stated{Limit: {Actions: Allowlist{Set: true, Actions: []Action{Move, Resume, Wait}}}}},
	}
	want := Default().Revision
	if len(want) != 12 {
		t.Fatalf("revision %q is not 12 hex digits", want)
	}
	for i, s := range same {
		if got := Effective(s).Revision; got != want {
			t.Errorf("equivalent settings %d: revision %s, want %s", i, got, want)
		}
	}
	different := []Settings{
		{Mode: Advise},
		{Mode: Legacy},
		{Limits: map[string]int{MaxConcurrent: 2}},
		{Limits: map[string]int{DiagnosisSeconds: 60}},
		{Actions: Allowlist{Set: true}},
		{Mode: Auto, Classes: map[Class]Stated{Host: {Mode: Advise}}},
		{Classes: map[Class]Stated{Merge: {Actions: Allowlist{Set: true, Actions: []Action{Wait}}}}},
	}
	seen := map[string]int{want: -1}
	for i, s := range different {
		got := Effective(s).Revision
		if j, dup := seen[got]; dup {
			t.Errorf("settings %d share revision %s with %d", i, got, j)
		}
		seen[got] = i
	}
}

func TestBounds(t *testing.T) {
	for _, b := range Bounds {
		if b.Check(b.Default) != nil || b.Check(b.Min) != nil || b.Check(b.Max) != nil {
			t.Errorf("%s: its default and ends are in range", b.Key)
		}
		for _, n := range []int{b.Min - 1, b.Max + 1} {
			err := b.Check(n)
			if err == nil || !strings.Contains(err.Error(), b.Key+" must be from") {
				t.Errorf("%s = %d: %v", b.Key, n, err)
			}
		}
	}
}

func TestParse(t *testing.T) {
	if c, err := ParseClass("death"); c != Death || err != nil {
		t.Errorf("death: %s %v", c, err)
	}
	if _, err := ParseClass("network"); err == nil || !strings.Contains(err.Error(), `unknown class "network"; known: merge, session`) {
		t.Errorf("network: %v", err)
	}
	if m, err := ParseMode("advise"); m != Advise || err != nil {
		t.Errorf("advise: %s %v", m, err)
	}
	if _, err := ParseMode("manual"); err == nil || !strings.Contains(err.Error(), `unknown mode "manual"; known: legacy, advise, auto`) {
		t.Errorf("manual: %v", err)
	}
	if a, err := ParseAction("", "start-service"); a != StartService || err != nil {
		t.Errorf("any class: %s %v", a, err)
	}
	if a, err := ParseAction(Host, "escalate"); a != Escalate || err != nil {
		t.Errorf("escalate: %s %v", a, err)
	}
	if _, err := ParseAction("", "reboot"); err == nil || !strings.Contains(err.Error(), `unknown action "reboot"`) {
		t.Errorf("reboot: %v", err)
	}
	if _, err := ParseAction(Host, "wake"); err == nil || !strings.Contains(err.Error(), `action "wake" is not one class host supports: wait, probe, pause, evacuate, unpause, escalate`) {
		t.Errorf("wake on host: %v", err)
	}
}
