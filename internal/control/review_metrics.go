package control

import (
	"cmp"
	"slices"
	"time"
)

// ReviewFilter selects the tasks and rounds review metrics and exports
// cover. Repo, Plan and Task select tasks. Model selects rounds by their
// reviewer's model, and with it only tasks that have such a round. Since
// and Until bound a task's start, from Since up to but not including Until:
// its first selected round's submission, or, for a task without rounds, its
// first delivery audit. A zero field selects everything.
type ReviewFilter struct {
	Repo  string    `json:"repo,omitempty"`
	Plan  string    `json:"plan,omitempty"`
	Task  string    `json:"task,omitempty"`
	Model string    `json:"model,omitempty"`
	Since time.Time `json:"since,omitzero"`
	Until time.Time `json:"until,omitzero"`
}

// TaskReviews is what review metrics read of one task: its rounds as the
// reviews read assembles them, its delivery audits in request order, and
// the times of its `review`-class questions.
type TaskReviews struct {
	Task        string        `json:"task"`
	Repo        string        `json:"repo"`
	Plan        string        `json:"plan"`
	Rounds      []ReviewRound `json:"rounds"`
	Audits      []ReviewAudit `json:"audits"`
	Escalations []time.Time   `json:"escalations"`
}

// Stat summarises one number per task: how many tasks gave one, their
// total, mean and median. With none, all are zero.
type Stat struct {
	N      int     `json:"n"`
	Total  float64 `json:"total"`
	Mean   float64 `json:"mean"`
	Median float64 `json:"median"`
}

// AuditCounts are a selection's delivery audits by status. Unsettled are
// those pending or failed.
type AuditCounts struct {
	Covered    int `json:"covered"`
	Uncovered  int `json:"uncovered"`
	NoReview   int `json:"no_review"`
	NoApproval int `json:"no_approval"`
	Unsettled  int `json:"unsettled"`
}

// ReviewMetrics are the review metrics of a selection, computed on read
// from its records. docs/review-metrics.md defines each.
type ReviewMetrics struct {
	Filter             ReviewFilter `json:"filter"`
	Tasks              int          `json:"tasks"`
	Rounds             int          `json:"rounds"`
	UnparsedRounds     int          `json:"unparsed_rounds"`
	RoundsPerTask      Stat         `json:"rounds_per_task"`
	FirstRoundApproved int          `json:"first_round_approved"`
	ApprovedWithinTwo  int          `json:"approved_within_two"`
	ThreePlusRounds    int          `json:"three_plus_rounds"`
	// ReviewSeconds is each task's review time, its rounds' durations
	// summed; ApprovalToDelivery each approved and delivered task's time
	// from its first approval to its first delivery after it.
	ReviewSeconds             Stat `json:"review_seconds"`
	ApprovalToDeliverySeconds Stat `json:"approval_to_delivery_seconds"`
	MustFix                   int  `json:"must_fix"`
	Optional                  int  `json:"optional"`
	// MustFixPerRound and OptionalPerRound divide by the parsed rounds.
	MustFixPerRound  float64 `json:"must_fix_per_round"`
	OptionalPerRound float64 `json:"optional_per_round"`
	LaterFindings    int     `json:"later_findings"`
	// OptionalDispositions counts optional findings by disposition, those
	// with none under "none".
	OptionalDispositions map[string]int `json:"optional_dispositions"`
	ReviewsAfterApproval int            `json:"reviews_after_approval"`
	AfterApprovalReasons map[string]int `json:"after_approval_reasons"`
	Escalations          int            `json:"escalations"`
	Unescalated          int            `json:"unescalated"`
	Audits               AuditCounts    `json:"audits"`
}

// Selected is t as f selects it: its rounds by f's model, and whether f
// selects the task at all.
func (f ReviewFilter) Selected(t TaskReviews) (TaskReviews, bool) {
	if (f.Repo != "" && f.Repo != t.Repo) || (f.Plan != "" && f.Plan != t.Plan) || (f.Task != "" && f.Task != t.Task) {
		return t, false
	}
	if f.Model != "" {
		t.Rounds = slices.DeleteFunc(slices.Clone(t.Rounds), func(r ReviewRound) bool { return r.Model != f.Model })
		if len(t.Rounds) == 0 {
			return t, false
		}
	}
	var start time.Time
	switch {
	case len(t.Rounds) > 0:
		start = t.Rounds[0].Finished
	case len(t.Audits) > 0:
		start = t.Audits[0].At
	default:
		return t, false
	}
	return t, (f.Since.IsZero() || !start.Before(f.Since)) && (f.Until.IsZero() || start.Before(f.Until))
}

// ComputeReviewMetrics are the metrics of the tasks f selects.
func ComputeReviewMetrics(tasks []TaskReviews, f ReviewFilter) ReviewMetrics {
	m := ReviewMetrics{Filter: f, OptionalDispositions: map[string]int{}, AfterApprovalReasons: map[string]int{}}
	var rounds, seconds, toDelivery []float64
	parsed := 0
	for _, t := range tasks {
		t, ok := f.Selected(t)
		if !ok {
			continue
		}
		m.countAudits(t)
		if len(t.Rounds) > 0 {
			m.Tasks++
			rounds = append(rounds, float64(len(t.Rounds)))
			seconds = append(seconds, reviewSeconds(t.Rounds))
		}
		if d, ok := approvalToDelivery(t); ok {
			toDelivery = append(toDelivery, d)
		}
		parsed += m.countRounds(t)
	}
	m.RoundsPerTask, m.ReviewSeconds, m.ApprovalToDeliverySeconds = stat(rounds), stat(seconds), stat(toDelivery)
	if parsed > 0 {
		m.MustFixPerRound, m.OptionalPerRound = float64(m.MustFix)/float64(parsed), float64(m.Optional)/float64(parsed)
	}
	return m
}

// countRounds adds t's rounds and findings to m, and returns how many of
// its rounds have parsed findings.
func (m *ReviewMetrics) countRounds(t TaskReviews) int {
	m.Rounds += len(t.Rounds)
	if len(t.Rounds) >= 3 {
		m.ThreePlusRounds++
	}
	if approvedWithin(t.Rounds, 1) {
		m.FirstRoundApproved++
	}
	if approvedWithin(t.Rounds, 2) {
		m.ApprovedWithinTwo++
	}
	m.Escalations += len(t.Escalations)
	parsed, approved := 0, false
	for i, r := range t.Rounds {
		if approved {
			m.ReviewsAfterApproval++
			m.AfterApprovalReasons[r.Reason]++
		}
		approved = approved || r.Verdict == VerdictApproved
		if r.FindingsState == FindingsUnparsed {
			m.UnparsedRounds++
			continue
		}
		parsed++
		for _, fd := range r.Findings {
			m.countFinding(fd, i > 0, len(t.Escalations) > 0)
		}
	}
	return parsed
}

// countFinding adds one finding of a parsed round to m: later when its
// round is not the task's first, escalated when its task has a
// `review`-class question.
func (m *ReviewMetrics) countFinding(f Finding, later, escalated bool) {
	d := f.Disposition
	if f.Classification == FindingMustFix {
		m.MustFix++
	} else {
		m.Optional++
		name := "none"
		if d != nil {
			name = d.Disposition
		}
		m.OptionalDispositions[name]++
	}
	if later && (d == nil || d.Earlier == "") {
		m.LaterFindings++
	}
	if d != nil && (d.Disposition == "declined" || d.Disposition == "disputed") && !escalated {
		m.Unescalated++
	}
}

// countAudits adds t's delivery audits to m by status.
func (m *ReviewMetrics) countAudits(t TaskReviews) {
	for _, a := range t.Audits {
		switch a.Status {
		case AuditCovered:
			m.Audits.Covered++
		case AuditUncovered:
			m.Audits.Uncovered++
		case AuditNoReview:
			m.Audits.NoReview++
		case AuditNoApproval:
			m.Audits.NoApproval++
		default:
			m.Audits.Unsettled++
		}
	}
}

// approvedWithin reports whether one of the first n rounds approved.
func approvedWithin(rounds []ReviewRound, n int) bool {
	return slices.ContainsFunc(rounds[:min(n, len(rounds))], func(r ReviewRound) bool { return r.Verdict == VerdictApproved })
}

// reviewSeconds is the rounds' durations summed, from each start to its
// submission; a start after its submission counts nothing.
func reviewSeconds(rounds []ReviewRound) float64 {
	var total time.Duration
	for _, r := range rounds {
		total += max(0, r.Finished.Sub(r.Started))
	}
	return total.Seconds()
}

// approvalToDelivery is the time from t's first approval to its first
// delivery audit at or after it, if it has both.
func approvalToDelivery(t TaskReviews) (float64, bool) {
	i := slices.IndexFunc(t.Rounds, func(r ReviewRound) bool { return r.Verdict == VerdictApproved })
	if i < 0 {
		return 0, false
	}
	approved := t.Rounds[i].Finished
	for _, a := range t.Audits {
		if !a.At.Before(approved) {
			return a.At.Sub(approved).Seconds(), true
		}
	}
	return 0, false
}

// stat summarises values.
func stat(values []float64) Stat {
	if len(values) == 0 {
		return Stat{}
	}
	s := Stat{N: len(values)}
	for _, v := range values {
		s.Total += v
	}
	s.Mean = s.Total / float64(s.N)
	sorted := slices.Clone(values)
	slices.SortFunc(sorted, cmp.Compare)
	mid := s.N / 2
	s.Median = sorted[mid]
	if s.N%2 == 0 {
		s.Median = (sorted[mid-1] + sorted[mid]) / 2
	}
	return s
}
