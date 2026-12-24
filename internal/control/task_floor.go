package control

import (
	"slices"
	"time"
)

// TaskFloor summarises the session time of a repository's completed tasks.
// A zero task count means there are no percentiles to report.
type TaskFloor struct {
	Tasks                int `json:"tasks"`
	LowerQuartileMinutes int `json:"lower_quartile_minutes"`
	MedianMinutes        int `json:"median_minutes"`
}

func floorFields(r Request) error {
	if r.Op == "timeline-floor" && r.ID == "" {
		return problem(400, "timeline-floor requires a repository ID")
	}
	if r.Op != "timeline-floor" && r.Op != "decisions" && r.Op != OpProgress && !r.Since.IsZero() {
		return problem(400, "only timeline-floor, decisions and progress take since")
	}
	return nil
}

func (s Service) readTaskFloor(tx *Tx, a Actor, r Request) (Response, error) {
	if tx.item(r.ID).Kind != "repo" {
		return Response{}, problem(404, "unknown repository %s", r.ID)
	}
	if !readable(tx, a, r.ID) {
		return Response{}, problem(403, "repository is outside this execution's read scope")
	}
	now, since := s.now(), r.Since
	if since.IsZero() {
		since = now.AddDate(0, 0, -30)
	}
	floor := computeTaskFloor(tx.taskCompletions(r.ID), since, now, tx.AttemptsFor)
	return Response{TaskFloor: &floor}, nil
}

// taskCompletions finds each done task's first update recorded with that
// state. Later cleanup or messages do not change its completion time.
func (tx *Tx) taskCompletions(repo string) []Update {
	return fetchAll[Update](tx, `SELECT u.data FROM items i JOIN updates u ON u.id=(
		SELECT id FROM updates WHERE item=i.id AND json_extract(data, '$.snapshot.state')='done'
		ORDER BY id LIMIT 1)
		WHERE i.repo=? AND i.kind='task' AND i.state='done'`, repo)
}

func computeTaskFloor(completions []Update, since, now time.Time, attemptsFor func(string) []Attempt) TaskFloor {
	var spans []time.Duration
	for _, completion := range completions {
		if !completion.At.IsZero() && !completion.At.Before(since) && !completion.At.After(now) {
			spans = append(spans, sessionDuration(attemptsFor(completion.Item)))
		}
	}
	n := len(spans)
	if n == 0 {
		return TaskFloor{}
	}
	slices.Sort(spans)
	low, high := spans[(n-1)/2], spans[n/2]
	middle := low + (high-low)/2
	return TaskFloor{
		Tasks:                n,
		LowerQuartileMinutes: int(spans[(n-1)/4].Round(time.Minute) / time.Minute),
		MedianMinutes:        int(middle.Round(time.Minute) / time.Minute),
	}
}

// sessionDuration sums the closed dispatch, retry and move spans from the
// same attempt timestamps that the timeline uses.
func sessionDuration(attempts []Attempt) time.Duration {
	var total time.Duration
	for _, at := range attempts {
		if at.State == "ended" && !at.Started.IsZero() && at.Ended.After(at.Started) {
			total += at.Ended.Sub(at.Started)
		}
	}
	return total
}
