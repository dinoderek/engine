package control

import (
	"slices"
	"time"
)

// QueueTesting is a local gate that a runner in a session reported to its
// host. It says what runs, and never whether the work passed its gates. No
// step, past gate run or GitHub check is one.
type QueueTesting struct {
	// State is one of the Test constants.
	State string `json:"state"`
	// Stage is full, focused, or gate where the runner cannot tell, and Lanes
	// are those it ran when last seen, where it knows.
	Stage  string   `json:"stage"`
	Lanes  []string `json:"lanes,omitempty"`
	Source string   `json:"source"`
	// Started and Ended are by the host's clock, and LastSeen is when the
	// runner last showed it was alive, or its end.
	Started  time.Time `json:"started"`
	Ended    time.Time `json:"ended,omitzero"`
	LastSeen time.Time `json:"last_seen"`
	// Elapsed is from Started to LastSeen: how long it was seen to run.
	Elapsed int64 `json:"elapsed_seconds"`
}

// The states of a QueueTesting.
const (
	TestRunning = "running"
	TestPassed  = "passed"
	TestFailed  = "failed"
	TestStopped = "stopped"
	// TestLost ran until its runner stopped showing it was alive: it died, or
	// its machine slept.
	TestLost = "lost"
	// TestStale was running when its host was last read, which is not lately.
	TestStale = "stale"
)

// tests are the gates of at's own run on its host, as that was last read.
func (q *queueRead) tests(at Attempt) []QueueTesting {
	i := slices.IndexFunc(q.pass.Fleet.Hosts, func(h HostRow) bool { return h.Name == at.Host })
	if i < 0 || at.RunID == "" {
		return nil
	}
	fresh := q.hostState(q.pass.Fleet.Hosts[i]) == QueueFresh
	var out []QueueTesting
	for _, t := range q.pass.Seen[at.Host].Tests[at.RunID] {
		t.Elapsed = max(0, int64(t.LastSeen.Sub(t.Started)/time.Second))
		if t.State == TestRunning && !fresh {
			t.State = TestStale
		}
		out = append(out, t)
	}
	return out
}

// testCoverage is how far hosts report their sessions' gates.
func testCoverage(hosts []QueueHost) string {
	reporting := 0
	for _, h := range hosts {
		if h.Tests == TestsReported {
			reporting++
		}
	}
	switch reporting {
	case 0:
		return QueueUnavailable
	case len(hosts):
		return TestsReported
	}
	return TestsPartial
}
