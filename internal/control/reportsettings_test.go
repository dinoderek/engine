package control

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// defaultSettings are the settings of a store that has none.
var defaultSettings = ReportSettings{Notifications: "actions", PlanMessages: "plan", Quiet: "none", ProgressTimes: "09:00", StatusTimes: "none", PinnedStatus: "on"}

func settingsOf(t *testing.T, s Service) ReportSettings {
	t.Helper()
	return *call(t, s, op, Request{Op: OpReportSettings}).ReportSettings
}

func TestReportSettingsDefaultChangeAndPersist(t *testing.T) {
	t.Parallel()
	s := service(t)
	if got := settingsOf(t, s); got != defaultSettings {
		t.Fatalf("defaults %+v", got)
	}
	out := call(t, s, op, Request{Op: OpReportSettingsChange, ReportSettings: map[string]string{"quiet": "22:00-07:00"}})
	call(t, s, op, Request{Op: OpReportSettingsChange, ReportSettings: map[string]string{"notifications": "all", "plan_messages": "task", "progress_times": "18:00, 09:00,18:00", "status_times": "07:30", "pinned_status": "off"}})
	want := ReportSettings{Notifications: "all", PlanMessages: "task", Quiet: "22:00-07:00", ProgressTimes: "09:00,18:00", StatusTimes: "07:30", PinnedStatus: "off"}
	if out.ReportSettings.Quiet != want.Quiet || settingsOf(t, s) != want {
		t.Fatalf("changed to %+v, then %+v", out.ReportSettings, settingsOf(t, s))
	}
	path := filepath.Join(t.TempDir(), "restart.db")
	if err := s.Store.Backup(t.Context(), path); err != nil {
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
		{nil, "notifications (actions or all), plan_messages (plan, task or off), quiet (a daily span such as 22:00-07:00, or none), progress_times ("},
		{nil, "and pinned_status (on or off)"},
		{map[string]string{"loud": "on"}, `unknown report setting "loud"; the settings are notifications (actions or all), plan_messages (plan, task or off), quiet`},
		{map[string]string{"plan_messages": "all"}, `plan_messages is plan, task or off, not "all"`},
		{map[string]string{"notifications": "off"}, `notifications is actions or all, not "off"`},
		{map[string]string{"plan_messages": ""}, "plan_messages is plan, task or off"},
		{map[string]string{"quiet": "22:00"}, "quiet is a daily span such as 22:00-07:00, or none"},
		{map[string]string{"quiet": "22:00-24:00"}, "quiet is"},
		{map[string]string{"quiet": "7:00-9:00"}, "quiet is"},
		{map[string]string{"quiet": "07:00-07:00"}, "quiet is"},
		{map[string]string{"quiet": "22:00-07:00-08:00"}, "quiet is"},
		{map[string]string{"plan_messages": "off", "quiet": "never"}, "quiet is"},
		{map[string]string{"progress_times": "9:00"}, `progress_times is times of day such as 09:00 or 09:00,18:00, or none, not "9:00"`},
		{map[string]string{"progress_times": ""}, "progress_times is"},
		{map[string]string{"status_times": "09:00,none"}, "status_times is"},
		{map[string]string{"status_times": "24:00"}, "status_times is"},
		{map[string]string{"pinned_status": "yes"}, "pinned_status is on or off"},
	} {
		_, err := s.Execute(op, Request{Op: OpReportSettingsChange, Key: Secret(), ReportSettings: c.settings})
		if err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%v: %v, want %q", c.settings, err, c.says)
		}
	}
	if got := settingsOf(t, s); got != defaultSettings {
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

func TestLastTimeFollowsTheServersClock(t *testing.T) {
	t.Parallel()
	zone, err := time.LoadLocation("Europe/London")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ times, now, want string }{
		{"none", "2026-11-07 10:00", ""},
		{"09:00", "2026-11-07 08:59", "2026-11-06 09:00"},
		{"09:00", "2026-11-07 09:00", "2026-11-07 09:00"},
		{"09:00,18:00", "2026-11-07 17:59", "2026-11-07 09:00"},
		{"09:00,18:00", "2026-11-07 23:00", "2026-11-07 18:00"},
		{"09:00,18:00", "2026-12-01 00:00", "2026-11-30 18:00"},
		// The clocks went forward on 29 March and back on 25 October.
		{"09:00", "2026-03-29 09:00", "2026-03-29 09:00"},
		{"09:00", "2026-10-25 08:30", "2026-10-24 09:00"},
	} {
		now, err := time.ParseInLocation("2006-01-02 15:04", c.now, zone)
		if err != nil {
			t.Fatal(err)
		}
		got := ""
		if last := LastTime(c.times, now); !last.IsZero() {
			got = last.Format("2006-01-02 15:04")
		}
		if got != c.want {
			t.Errorf("%s at %s: %q, want %q", c.times, c.now, got, c.want)
		}
	}
}

// A time the clock skips, or shows twice, falls once on that day.
func TestATimeFallsOnceOnADayTheClocksChange(t *testing.T) {
	t.Parallel()
	zone, err := time.LoadLocation("Europe/London")
	if err != nil {
		t.Fatal(err)
	}
	for _, day := range []time.Time{time.Date(2026, 3, 29, 0, 0, 0, 0, zone), time.Date(2026, 10, 25, 0, 0, 0, 0, zone)} {
		s := ReportSchedule{Times: "01:30", Judged: day}
		due := 0
		for at := day; at.Day() == day.Day(); at = at.Add(5 * time.Minute) {
			if s.Due(at) {
				due++
				s.Judged = at
			}
		}
		if due != 1 {
			t.Errorf("%s: due %d times", day.Format(time.DateOnly), due)
		}
	}
}

func TestAScheduleFollowsAChangedSetting(t *testing.T) {
	t.Parallel()
	at := func(hour, minute int) time.Time { return time.Date(2026, 11, 7, hour, minute, 0, 0, time.UTC) }
	s := ReportSchedule{}.Follow("09:00", at(10, 0), at(10, 0))
	if s.Due(at(10, 0)) || !s.Due(at(9, 0).AddDate(0, 0, 1)) {
		t.Errorf("a first setting: %+v", s)
	}
	if s = s.Follow("09:00,11:00", at(11, 59), at(12, 0)); s.Due(at(12, 0)) {
		t.Errorf("a new time already past is owed: %+v", s)
	}
	if soon := s.Follow("12:00", at(11, 59), at(12, 0)); !soon.Due(at(12, 0)) {
		t.Errorf("a time that came as the setting changed is not owed: %+v", soon)
	}
	if s = s.Follow("23:00", at(12, 0).AddDate(0, 0, 1), at(12, 0).AddDate(0, 0, 1)); !s.Due(at(12, 1).AddDate(0, 0, 1)) {
		t.Errorf("a time that came before the change is not owed: %+v", s)
	}
	if s = s.Follow(TimesNone, at(12, 2).AddDate(0, 0, 1), at(12, 2).AddDate(0, 0, 1)); s.Due(at(12, 0).AddDate(0, 0, 9)) {
		t.Errorf("due with no times: %+v", s)
	}
}

func TestReportStateAndThePinnedStatusPersist(t *testing.T) {
	t.Parallel()
	s := service(t)
	now := time.Date(2026, 11, 7, 9, 0, 0, 0, time.UTC)
	state := ReportState{Progress: ReportSchedule{Times: "09:00", Judged: now, Covered: now}, Digest: DecisionDigest{Day: "2026-11-07", Cursor: 4}}
	pinned := PinnedStatus{Chat: 99, Message: 7, Pinned: true, At: now, Shown: "a", Content: "b"}
	if err := s.Store.Write(t.Context(), func(tx *Tx) error {
		if tx.ReportState() != (ReportState{}) || tx.PinnedStatus() != (PinnedStatus{}) {
			t.Error("a new store has report state")
		}
		tx.SaveReportState(state)
		tx.SavePinnedStatus(pinned)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "restart.db")
	if err := s.Store.Backup(t.Context(), path); err != nil {
		t.Fatal(err)
	}
	if err := openAt(t, path).Read(t.Context(), func(tx *Tx) error {
		if tx.ReportState() != state || tx.PinnedStatus() != pinned {
			t.Errorf("after a restart %+v and %+v", tx.ReportState(), tx.PinnedStatus())
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
