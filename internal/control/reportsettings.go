package control

import (
	"slices"
	"strings"
	"time"
)

// The operations that read and change the report settings, the operator's.
const (
	OpReportSettings       = "report-settings"
	OpReportSettingsChange = "report-settings-change"
)

// The values of ReportSettings.Notifications: only what the operator has to
// act on, or every message.
const (
	NotifyActions = "actions"
	NotifyAll     = "all"
)

// The values of ReportSettings.PlanMessages: one message a plan, one for
// each task's start and finish, or neither.
const (
	PlanMessagesPlan = "plan"
	PlanMessagesTask = "task"
	PlanMessagesOff  = "off"
)

// QuietNone is ReportSettings.Quiet with no quiet span, and TimesNone a
// report's times with none.
const (
	QuietNone = "none"
	TimesNone = "none"
)

// The values of ReportSettings.PinnedStatus.
const (
	PinnedOn  = "on"
	PinnedOff = "off"
)

// ReportSettings are how the reports reach the operator. Only what was
// changed is stored; a read fills in the defaults.
type ReportSettings struct {
	// Notifications is what Telegram sends unasked: NotifyActions or
	// NotifyAll. The other settings steer what NotifyAll sends.
	Notifications string `json:"notifications"`
	PlanMessages  string `json:"plan_messages"`
	// Quiet is a daily span, "22:00-07:00", in the server host's time zone,
	// in which every message is silent, or QuietNone.
	Quiet string `json:"quiet"`
	// ProgressTimes and StatusTimes are the times of day, "09:00,18:00", in
	// that zone, at which each report is sent, or TimesNone.
	ProgressTimes string `json:"progress_times"`
	StatusTimes   string `json:"status_times"`
	// PinnedStatus is whether a status message stays pinned and current:
	// PinnedOn or PinnedOff.
	PinnedStatus string `json:"pinned_status"`
}

// Routine reports whether the messages that ask nothing of the operator are
// sent: on plans, tasks and rounds under way, and the scheduled reports.
func (s ReportSettings) Routine() bool { return s.Notifications == NotifyAll }

// reportSetting is one setting: its key, the values it takes in words, and
// how a value is stored; set reports a value it does not take.
type reportSetting struct {
	key, accepts string
	set          func(s *ReportSettings, value string) bool
}

var reportSettings = []reportSetting{
	{"notifications", "actions or all", func(s *ReportSettings, value string) bool {
		s.Notifications = value
		return value == NotifyActions || value == NotifyAll
	}},
	{"plan_messages", "plan, task or off", func(s *ReportSettings, value string) bool {
		s.PlanMessages = value
		return slices.Contains([]string{PlanMessagesPlan, PlanMessagesTask, PlanMessagesOff}, value)
	}},
	{"quiet", "a daily span such as 22:00-07:00, or none", func(s *ReportSettings, value string) bool {
		s.Quiet = value
		_, _, ok := quietSpan(value)
		return ok || value == QuietNone
	}},
	{"progress_times", timesAccepted, func(s *ReportSettings, value string) (ok bool) {
		s.ProgressTimes, ok = timesOfDay(value)
		return ok
	}},
	{"status_times", timesAccepted, func(s *ReportSettings, value string) (ok bool) {
		s.StatusTimes, ok = timesOfDay(value)
		return ok
	}},
	{"pinned_status", "on or off", func(s *ReportSettings, value string) bool {
		s.PinnedStatus = value
		return value == PinnedOn || value == PinnedOff
	}},
}

const timesAccepted = "times of day such as 09:00 or 09:00,18:00, or none"

// timesOfDay is value's times in order, each once, or TimesNone.
func timesOfDay(value string) (string, bool) {
	if value == TimesNone {
		return value, true
	}
	var times []string
	for at := range strings.SplitSeq(value, ",") {
		at = strings.TrimSpace(at)
		if _, ok := minuteOfDay(at); !ok {
			return "", false
		}
		times = append(times, at)
	}
	slices.Sort(times)
	return strings.Join(slices.Compact(times), ","), true
}

// LastTime is the latest moment, up to now, at which one of times, as a
// setting holds them, fell on now's clock; zero when times has none. A time
// the clock skips or repeats as it changes falls once that day.
func LastTime(times string, now time.Time) time.Time {
	var last time.Time
	for at := range strings.SplitSeq(times, ",") {
		minute, ok := minuteOfDay(at)
		if !ok {
			continue
		}
		for _, day := range []int{now.Day() - 1, now.Day()} {
			t := time.Date(now.Year(), now.Month(), day, minute/60, minute%60, 0, 0, now.Location())
			if !t.After(now) && t.After(last) {
				last = t
			}
		}
	}
	return last
}

// quietSpan is a span's start and end in minutes of the day, which differ.
func quietSpan(value string) (from, to int, ok bool) {
	start, end, _ := strings.Cut(value, "-")
	from, startOK := minuteOfDay(start)
	to, endOK := minuteOfDay(end)
	return from, to, startOK && endOK && from != to
}

func minuteOfDay(value string) (int, bool) {
	at, err := time.Parse("15:04", value)
	return at.Hour()*60 + at.Minute(), err == nil && len(value) == len("15:04")
}

// QuietAt reports whether at, on its own clock, is in the quiet span: from
// its start, included, to its end, which may be on the next day.
func (s ReportSettings) QuietAt(at time.Time) bool {
	from, to, ok := quietSpan(s.Quiet)
	now := at.Hour()*60 + at.Minute()
	switch {
	case !ok:
		return false
	case from < to:
		return from <= now && now < to
	}
	return from <= now || now < to
}

// ReportSettings are the settings in force.
func (t *Tx) ReportSettings() ReportSettings {
	s := ReportSettings{Notifications: NotifyActions, PlanMessages: PlanMessagesPlan, Quiet: QuietNone, ProgressTimes: "09:00", StatusTimes: TimesNone, PinnedStatus: PinnedOn}
	stored, _ := fetch[map[string]string](t, "SELECT data FROM marks WHERE name='report-settings'")
	for _, setting := range reportSettings {
		if value, ok := stored[setting.key]; ok {
			setting.set(&s, value)
		}
	}
	return s
}

// reportSettings is both operations: a change names each setting it changes,
// and changes all of them or, when it refuses one, none.
func (s Service) reportSettings(tx *Tx, a Actor, r Request) (Response, error) {
	if err := operator(a); err != nil {
		return Response{}, err
	}
	if r.Op == OpReportSettingsChange {
		if len(r.ReportSettings) == 0 {
			return Response{}, problem(400, "a change names a setting: %s", settingsAccepted())
		}
		stored, _ := fetch[map[string]string](tx, "SELECT data FROM marks WHERE name='report-settings'")
		if stored == nil {
			stored = map[string]string{}
		}
		for key, value := range r.ReportSettings {
			if err := checkSetting(key, value); err != nil {
				return Response{}, err
			}
			stored[key] = value
		}
		tx.exec("INSERT OR REPLACE INTO marks(name,data) VALUES('report-settings',?)", tx.encode(stored))
	}
	out := tx.ReportSettings()
	return Response{ReportSettings: &out}, nil
}

// checkSetting refuses an unknown setting and a value it does not take,
// saying what is accepted.
func checkSetting(key, value string) error {
	i := slices.IndexFunc(reportSettings, func(s reportSetting) bool { return s.key == key })
	if i < 0 {
		return problem(400, "unknown report setting %q; the settings are %s", key, settingsAccepted())
	}
	if !reportSettings[i].set(&ReportSettings{}, value) {
		return problem(400, "%s is %s, not %q", key, reportSettings[i].accepts, value)
	}
	return nil
}

// settingsAccepted names every setting with what it accepts.
func settingsAccepted() string {
	var out []string
	for _, s := range reportSettings {
		out = append(out, s.key+" ("+s.accepts+")")
	}
	last := len(out) - 1
	return strings.Join(out[:last], ", ") + " and " + out[last]
}

// settingsField refuses report settings on any operation but their change.
func settingsField(r Request) error {
	if r.ReportSettings != nil && r.Op != OpReportSettingsChange {
		return problem(400, "only %s takes report settings", OpReportSettingsChange)
	}
	return nil
}
