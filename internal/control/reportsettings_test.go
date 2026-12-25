package control

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func settingsOf(t *testing.T, s Service) ReportSettings {
	t.Helper()
	return *call(t, s, op, Request{Op: OpReportSettings}).ReportSettings
}

func TestReportSettingsDefaultChangeAndPersist(t *testing.T) {
	t.Parallel()
	s := service(t)
	if got := settingsOf(t, s); got != (ReportSettings{PlanMessages: "plan", Quiet: "none"}) {
		t.Fatalf("defaults %+v", got)
	}
	out := call(t, s, op, Request{Op: OpReportSettingsChange, ReportSettings: map[string]string{"quiet": "22:00-07:00"}})
	call(t, s, op, Request{Op: OpReportSettingsChange, ReportSettings: map[string]string{"plan_messages": "task"}})
	want := ReportSettings{PlanMessages: "task", Quiet: "22:00-07:00"}
	if out.ReportSettings.Quiet != want.Quiet || settingsOf(t, s) != want {
		t.Fatalf("changed to %+v, then %+v", out.ReportSettings, settingsOf(t, s))
	}
	path := filepath.Join(t.TempDir(), "restart.db")
	if err := s.Store.Backup(path); err != nil {
		t.Fatal(err)
	}
	if got := settingsOf(t, Service{Store: openAt(t, path)}); got != want {
		t.Fatalf("after a restart %+v", got)
	}
}

func TestReportSettingsRefuseWhatTheyDoNotTake(t *testing.T) {
	t.Parallel()
	s := service(t)
	for _, c := range []struct {
		settings map[string]string
		says     string
	}{
		{nil, "plan_messages (plan, task or off) and quiet (a daily span such as 22:00-07:00, or none)"},
		{map[string]string{"loud": "on"}, `unknown report setting "loud"; the settings are plan_messages (plan, task or off) and quiet`},
		{map[string]string{"plan_messages": "all"}, `plan_messages is plan, task or off, not "all"`},
		{map[string]string{"plan_messages": ""}, "plan_messages is plan, task or off"},
		{map[string]string{"quiet": "22:00"}, "quiet is a daily span such as 22:00-07:00, or none"},
		{map[string]string{"quiet": "22:00-24:00"}, "quiet is"},
		{map[string]string{"quiet": "7:00-9:00"}, "quiet is"},
		{map[string]string{"quiet": "07:00-07:00"}, "quiet is"},
		{map[string]string{"quiet": "22:00-07:00-08:00"}, "quiet is"},
		{map[string]string{"plan_messages": "off", "quiet": "never"}, "quiet is"},
	} {
		_, err := s.Execute(op, Request{Op: OpReportSettingsChange, Key: Secret(), ReportSettings: c.settings})
		if err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%v: %v, want %q", c.settings, err, c.says)
		}
	}
	if got := settingsOf(t, s); got != (ReportSettings{PlanMessages: "plan", Quiet: "none"}) {
		t.Errorf("a refusal changed the settings: %+v", got)
	}
	reject(t, s, op, Request{Op: "summary", ReportSettings: map[string]string{"quiet": "none"}}, 400)
}

func TestReportSettingsAreTheOperators(t *testing.T) {
	t.Parallel()
	w := newAggregateWorld(t)
	for _, a := range []Actor{w.worker, coordinatorActor} {
		reject(t, w.s, a, Request{Op: OpReportSettings}, 403)
		reject(t, w.s, a, Request{Op: OpReportSettingsChange, ReportSettings: map[string]string{"quiet": "none"}}, 403)
	}
}

func TestQuietSpan(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		span, at string
		want     bool
	}{
		{"none", "03:00", false}, {"", "03:00", false},
		{"13:00-14:30", "12:59", false}, {"13:00-14:30", "13:00", true}, {"13:00-14:30", "14:29", true}, {"13:00-14:30", "14:30", false},
		{"22:00-07:00", "21:59", false}, {"22:00-07:00", "22:00", true}, {"22:00-07:00", "00:00", true}, {"22:00-07:00", "06:59", true}, {"22:00-07:00", "07:00", false},
	} {
		at, err := time.Parse("15:04", c.at)
		if err != nil {
			t.Fatal(err)
		}
		if got := (ReportSettings{Quiet: c.span}).QuietAt(at); got != c.want {
			t.Errorf("%s at %s: %v", c.span, c.at, got)
		}
	}
}
