package hostops

import (
	"strings"
	"time"

	"github.com/dinoderek/engine/internal/gate"
	"github.com/dinoderek/engine/internal/harness"
)

// RunSummary is what a run posts to its task's timeline before release: its
// last gate run's summary, and its reviewer subagents' starts and returns.
// Problems say what could not be read.
type RunSummary struct {
	Gates     gate.Summary `json:"gates"`
	Reviewers []Reviewer   `json:"reviewers,omitempty"`
	Problems  []string     `json:"problems,omitempty"`
}

// Reviewer is a reviewer subagent: when the session started it, and when
// its result came back, or zero while it had not.
type Reviewer struct {
	ID       string    `json:"id"`
	Name     string    `json:"name"`
	Started  time.Time `json:"started"`
	Returned time.Time `json:"returned,omitzero"`
}

// summaryOf is a run's summary from its gate run and reviewer subagents,
// with what could not be read.
func summaryOf(gates gate.Summary, gateErr error, reviewers []harness.Subagent, subErr error) *RunSummary {
	s := &RunSummary{Gates: gates}
	for _, err := range []error{gateErr, subErr} {
		if err != nil {
			s.Problems = append(s.Problems, strings.TrimSpace(err.Error()))
		}
	}
	for _, r := range reviewers {
		s.Reviewers = append(s.Reviewers, Reviewer{ID: r.ID, Name: r.Name, Started: r.Started.UTC(), Returned: r.Returned.UTC()})
	}
	return s
}
