package control

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"time"
)

// The kinds of event GitHub gives a task's timeline, and the kinds that
// record its fetch.
const (
	EventPROpened       = "pr-opened"
	EventPRMerged       = "pr-merged"
	EventPush           = "push"
	EventCI             = "ci"
	EventGitHubFetched  = "github-fetched"
	EventGitHubFailed   = "github-failed"
	EventGitHubAbandons = "github-abandoned"
)

// githubFetched is the source ID of the event recording a task's GitHub
// fetch done: at most one per task.
const githubFetched = "fetched"

// maxGitHubFailures is how many failed fetches of a task's GitHub times end
// its retries; githubRetry is the wait after the first, doubling after each
// to at most githubRetryMax.
const (
	maxGitHubFailures = 10
	githubRetry       = time.Minute
	githubRetryMax    = time.Hour
)

// timelineOf is the task's timeline as of now: its stored events, and those
// its records give that are not stored yet, open spans included, in order
// and each with its phase.
func timelineOf(tx *Tx, task Item, now time.Time) Timeline {
	return timelineFrom(tx, task, tx.TimelineOf(task.ID), *tx.timelineRecords([]string{task.ID})[task.ID], now)
}

// timelineFrom is timelineOf from the task's stored events and its records.
func timelineFrom(tx *Tx, task Item, events []TimelineEvent, r timelineRecords, now time.Time) Timeline {
	refreshGateDetails(tx, task.Repo, events)
	stored := map[[2]string]bool{}
	for _, e := range events {
		stored[[2]string{e.Source, e.SourceID}] = true
	}
	for _, e := range eventsOf(tx, task.ID, r) {
		if !stored[[2]string{e.Source, e.SourceID}] {
			events = append(events, e)
		}
	}
	SortEvents(events)
	finished := Closed(task.State) || task.State == "failed"
	phases := Phases(events, finished, deliveredAt(events, task), now)
	for i := range events {
		events[i].Phase = PhaseOf(phases, events[i].At)
	}
	if phases == nil {
		phases = []TimelinePhase{}
	}
	if events == nil {
		events = []TimelineEvent{}
	}
	return Timeline{Task: task.ID, Events: events, Phases: phases}
}

// deliveredAt is when a done task was delivered: its last merge,
// integration or finish without a change, in order among events. A task that is not done has not been,
// even when it integrated a sync.
func deliveredAt(events []TimelineEvent, task Item) time.Time {
	var at time.Time
	for _, e := range events {
		if task.State == "done" && e.Source == SourceUpdate && (e.Kind == MergeMerged || e.Kind == KindIntegrated || e.Kind == KindFinished) {
			at = e.At
		}
	}
	return at
}

// readTimeline is the timeline read of a task, scoped like its other reads.
func (s Service) readTimeline(tx *Tx, a Actor, id string) (Response, error) {
	item, ok := tx.Item(id)
	if !ok || item.Kind != "task" {
		return Response{}, problem(404, "unknown task %s", id)
	}
	if !readable(tx, a, id) {
		return Response{}, problem(403, "item is outside this execution's read scope")
	}
	tl := timelineOf(tx, item, s.now())
	scopeTimeline(tx, a, tl.Events)
	return Response{Timeline: &tl}, nil
}

// scopeTimeline drops, for a's read, the text of each update event a could
// not read with the updates op, such as a question a dependency in another
// plan asked on its plan. The event, its time and its phase stay.
func scopeTimeline(tx *Tx, a Actor, events []TimelineEvent) {
	if a.Role != "worker" {
		return
	}
	reads := reachOf(tx, a)
	for i, e := range events {
		id, err := strconv.Atoi(e.SourceID)
		if e.Source != SourceUpdate || err != nil {
			continue
		}
		if u, ok := tx.Update(id); !ok || !reads.update(tx, u) {
			events[i].Detail = ""
		}
	}
}

// RecordGitHubTimes records the fetch of a due task's GitHub times: the task's
// derived timeline, then GitHub's events and the fetch done, or, when
// failure says why it failed, the failure, with a retry later until
// maxGitHubFailures failures abandon it. A task with no fetch due records
// nothing: its fetch happens once.
func (s Service) RecordGitHubTimes(task string, events []TimelineEvent, failure string) error {
	return s.write(func(tx *Tx) error {
		due, ok := tx.GitHubDueOf(task)
		if !ok {
			return nil
		}
		now := s.now()
		DeriveTimeline(tx, task)
		for i := range events {
			events[i].Task = task
			if err := checkEvent(events[i]); err != nil && failure == "" {
				failure = err.Error()
			} else if (events[i].Source != SourceGitHub || events[i].SourceID == githubFetched) && failure == "" {
				failure = fmt.Sprintf("event %s/%s is not GitHub's to record", events[i].Source, events[i].SourceID)
			}
		}
		if failure != "" {
			return githubFailed(tx, due, failure, now)
		}
		for _, e := range events {
			tx.AppendTimeline(e)
		}
		tx.AppendTimeline(TimelineEvent{Task: task, Source: SourceGitHub, SourceID: githubFetched, At: now,
			Kind: EventGitHubFetched, Detail: githubSummary(events)})
		tx.DeleteGitHubDue(task)
		return nil
	})
}

// githubFailed records due's failed fetch, and when it is retried or that it
// is abandoned.
func githubFailed(tx *Tx, due GitHubDue, failure string, now time.Time) error {
	due.Failures++
	e := TimelineEvent{Task: due.Task, Source: SourceGitHub, SourceID: fmt.Sprintf("failed/%d", due.Failures), At: now,
		Kind: EventGitHubFailed, Detail: failure}
	if due.Failures >= maxGitHubFailures {
		tx.AppendTimeline(e)
		tx.AppendTimeline(TimelineEvent{Task: due.Task, Source: SourceGitHub, SourceID: "abandoned", At: now, Kind: EventGitHubAbandons,
			Detail: fmt.Sprintf("GitHub times not fetched after %d failures", due.Failures)})
		tx.DeleteGitHubDue(due.Task)
		return nil
	}
	wait := min(githubRetry<<(due.Failures-1), githubRetryMax)
	due.Due = now.Add(wait)
	e.Detail += fmt.Sprintf("; retried after %s", wait)
	tx.AppendTimeline(e)
	tx.PutGitHubDue(due)
	return nil
}

// githubSummary counts what a fetch found.
func githubSummary(events []TimelineEvent) string {
	count := func(kind string) int {
		return len(slices.DeleteFunc(slices.Clone(events), func(e TimelineEvent) bool { return e.Kind != kind }))
	}
	return fmt.Sprintf("%d pushes and %d CI runs", count(EventPush), count(EventCI))
}

// Gate spans are immutable snapshots. Remove legacy labels on read while
// retaining the drift recorded at upload, even if the run has been replaced.
var legacyGateDetail = regexp.MustCompile(`(?s)^(.*?; gate run (.*?): )(?:quiet|contended|unjudged)(?: \(.*?\))?, (no drift|drift: .*)$`)

func refreshGateDetails(tx *Tx, repo string, events []TimelineEvent) {
	peaks := map[string]string{}
	for i, e := range events {
		if e.Source != SourceRun || e.Kind != EventGate {
			continue
		}
		m := legacyGateDetail.FindStringSubmatch(e.Detail)
		if m == nil {
			continue
		}
		id := m[2]
		peak, seen := peaks[id]
		if !seen {
			if run, ok := tx.GateRunOf(repo, id); ok && run.Run.Started.Equal(e.At) && run.Attempt == e.Attempt {
				load := run.Load
				if load == nil {
					load = newGateJudge(tx).judged(run).Load
				}
				if load.End != nil {
					peak = fmt.Sprintf("; load %.2f per CPU at peak", load.Peak)
				}
			}
			peaks[id] = peak
		}
		events[i].Detail = m[1] + m[3] + peak
	}
}
