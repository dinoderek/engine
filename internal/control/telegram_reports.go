package control

import "time"

// ReportState is where the scheduled reports stand. It is stored before each
// send, so that a restart repeats none.
type ReportState struct {
	Progress ReportSchedule `json:"progress"`
	Status   ReportSchedule `json:"status"`
	// Digest has a mark of its own, as an older server wrote it.
	Digest DecisionDigest `json:"-"`
}

// ReportSchedule is where one report's schedule stands.
type ReportSchedule struct {
	// Times is the setting it follows, as last seen.
	Times string `json:"times,omitempty"`
	// Judged is when its times were last acted on, or first seen: one that
	// fell by then is owed nothing.
	Judged time.Time `json:"judged,omitzero"`
	// Owed is whether a time of an earlier setting had come, unsent, when the
	// setting changed.
	Owed bool `json:"owed,omitempty"`
	// Covered is the end of the last report known to have arrived: where the
	// next one starts.
	Covered time.Time `json:"covered,omitzero"`
}

// Due reports whether a report is owed at now.
func (s ReportSchedule) Due(now time.Time) bool {
	return s.Owed || LastTime(s.Times, now).After(s.Judged)
}

// Follow takes up a changed setting at now. The change came after seen, when
// the setting was last looked at: a new time that fell by then is not owed,
// and one of the old times still unsent is.
func (s ReportSchedule) Follow(times string, seen, now time.Time) ReportSchedule {
	if s.Times == times {
		return s
	}
	s.Owed = s.Times != "" && s.Due(now) && times != TimesNone
	s.Times, s.Judged = times, seen
	return s
}

// ReportState is the stored state, zero before the first report.
func (t *Tx) ReportState() ReportState {
	s, _ := fetch[ReportState](t, "SELECT data FROM marks WHERE name='report-schedules'")
	s.Digest, _ = fetch[DecisionDigest](t, "SELECT data FROM marks WHERE name='decision-digest'")
	return s
}

// SaveReportState stores s, with its digest.
func (t *Tx) SaveReportState(s ReportState) {
	const save = "INSERT OR REPLACE INTO marks(name,data) VALUES(?,?)"
	t.exec(save, "report-schedules", t.encode(s))
	t.exec(save, "decision-digest", t.encode(s.Digest))
}

// PinnedStatus is the status message kept pinned in Chat. A zero Message has
// not been sent.
type PinnedStatus struct {
	Chat    int64 `json:"chat,omitempty"`
	Message int64 `json:"message,omitempty"`
	// Pinned is whether Telegram was asked to pin it, and answered.
	Pinned bool `json:"pinned,omitempty"`
	// At is when it was last sent or edited, or that was last tried.
	At time.Time `json:"at,omitzero"`
	// Shown is what it shows, less when it was updated, and Content that less
	// every age.
	Shown   string `json:"shown,omitempty"`
	Content string `json:"content,omitempty"`
}

// PinnedStatus is the message kept, zero with none.
func (t *Tx) PinnedStatus() PinnedStatus {
	p, _ := fetch[PinnedStatus](t, "SELECT data FROM marks WHERE name='pinned-status'")
	return p
}

// SavePinnedStatus records p in place of the last.
func (t *Tx) SavePinnedStatus(p PinnedStatus) {
	t.exec("INSERT OR REPLACE INTO marks(name,data) VALUES('pinned-status',?)", t.encode(p))
}
