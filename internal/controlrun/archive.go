package controlrun

import (
	"fmt"
	"strings"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/remote"
)

// archivesPerPass bounds the archives one pass's sweep reads, so a backlog
// never holds a pass up: the rest wait for the next.
const archivesPerPass = 3

// archiveBeforeRelease archives the run of a session about to be released,
// with its summary unless it died, on the session's host. It is best
// effort: a failure is recorded on the task's timeline, retried by a later
// sweep, and never holds the release up.
func (c *Coordinator) archiveBeforeRelease(attempt string, host hosts.Host) {
	if attempt == "" {
		return
	}
	t, ok, err := c.Service.ArchiveTargetOf(attempt)
	if err != nil {
		c.log("archive %s: %v", attempt, err)
	}
	if ok {
		c.archive(t, host)
	}
}

// archiveSweep archives the runs whose archive is due: those of attempts
// that ended without one, such as a dead session's, and failed uploads due
// again. Each is read on its attempt's host.
func (c *Coordinator) archiveSweep() {
	due, err := c.Service.ArchivesDue()
	if err != nil || len(due) == 0 {
		if err != nil {
			c.log("archive sweep: %v", err)
		}
		return
	}
	cfg, _, err := c.configuration()
	if err != nil {
		c.log("archive sweep: %v", err)
		return
	}
	for _, t := range due[:min(len(due), archivesPerPass)] {
		host, ok := cfg.Hosts[t.Host]
		if !ok {
			c.record(t, control.ArchiveUpload{Failure: fmt.Sprintf("host %s is not in hosts.toml", t.Host)})
			continue
		}
		c.archive(t, host)
	}
}

// archive reads t's run on host and records it.
func (c *Coordinator) archive(t control.ArchiveTarget, host hosts.Host) {
	got, err := remote.Archive(c.Client(host), hostops.ArchiveRequest{RunID: t.Run, Summary: t.Summary, Keyed: t.Keyed})
	if hostops.IsNoRun(err) {
		c.record(t, control.ArchiveUpload{Missing: fmt.Sprintf("host %s: %v", host.Name, err)})
		return
	}
	if err != nil {
		c.record(t, control.ArchiveUpload{Failure: fmt.Sprintf("host %s: %v", host.Name, err)})
		return
	}
	c.record(t, uploadOf(t, got, c.now()))
}

// record records t's upload, logging what it could not record.
func (c *Coordinator) record(t control.ArchiveTarget, up control.ArchiveUpload) {
	if up.Failure != "" {
		c.log("archive %s of %s: %s", t.Run, t.Task, up.Failure)
	}
	if err := c.Service.RecordArchive(t.Attempt, up); err != nil {
		c.log("archive %s of %s: %v", t.Run, t.Task, err)
	}
}

// uploadOf is what the host sent of t's run, its summary as timeline
// events: a gate span per lane, a reviewer span per reviewer subagent, and
// the summary's own event at now.
func uploadOf(t control.ArchiveTarget, a hostops.Archived, now time.Time) control.ArchiveUpload {
	up := control.ArchiveUpload{Skipped: a.Skipped, Unread: a.Unread}
	for _, f := range a.Files {
		up.Files = append(up.Files, control.ArchiveBlob{Name: f.Name, Size: f.Size, SHA256: f.SHA256, Gzip: f.Gzip})
	}
	if a.Summary != nil {
		up.Summary = summaryEvents(t.Attempt, *a.Summary, now)
		if gates := a.Summary.Gates; len(gates.Lanes) > 0 {
			up.Gates = &gates
		}
	}
	return up
}

// summaryEvents are a run summary's timeline events.
func summaryEvents(attempt string, s hostops.RunSummary, now time.Time) []control.TimelineEvent {
	ev := func(id, kind, detail string, at, end time.Time) control.TimelineEvent {
		return control.TimelineEvent{Source: control.SourceRun, SourceID: attempt + "/" + id, At: at, End: end, Kind: kind,
			Detail: detail, Attempt: attempt}
	}
	var out []control.TimelineEvent
	for _, l := range s.Gates.Lanes {
		outcome := map[bool]string{true: "passed", false: "failed"}[l.Passed]
		end := s.Gates.Started.Add(time.Duration(l.Seconds * float64(time.Second)))
		out = append(out, ev("gate/"+l.Lane, control.EventGate, fmt.Sprintf("%s %s in %.1fs", l.Lane, outcome, l.Seconds), s.Gates.Started, end))
	}
	for _, r := range s.Reviewers {
		detail := r.Name
		if r.Returned.IsZero() {
			detail += ", which never returned"
		}
		out = append(out, ev("reviewer/"+r.ID, control.EventReviewer, detail, r.Started, r.Returned))
	}
	detail := fmt.Sprintf("%d gate lanes and %d reviewers", len(s.Gates.Lanes), len(s.Reviewers))
	if len(s.Problems) > 0 {
		detail += "; " + strings.Join(s.Problems, "; ")
	}
	return append(out, ev("summary", control.EventRunSummary, detail, now, time.Time{}))
}
