package controlrun

import (
	"fmt"
	"strconv"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/remote"
)

// githubFetchesPerPass bounds the GitHub fetches one pass makes, so a
// backlog never holds a pass up: the rest wait for the next.
const githubFetchesPerPass = 3

// githubFetch is one due task's GitHub fetch: what to ask and which host's
// gh asks it.
type githubFetch struct {
	task string
	host string
	req  hostops.TimesRequest
}

// githubTimes fetches the GitHub times of the tasks whose fetch is due: the
// tasks merged or integrated since. Each is fetched with the gh of the
// task's host, else the server's own; a failure is recorded on the task's
// timeline and retried by a later pass, and never holds up anything else.
func (c *Coordinator) githubTimes() {
	var due []control.GitHubDue
	if err := read(c.Service.Store, func(tx *control.Tx) error { due = tx.GitHubDueBy(c.now()); return nil }); err != nil || len(due) == 0 {
		return
	}
	cfg, local, err := c.configuration()
	if err != nil {
		c.log("GitHub times: %v", err)
		return
	}
	for _, d := range due[:min(len(due), githubFetchesPerPass)] {
		f, err := c.githubFetchOf(d.Task)
		if err != nil {
			c.log("GitHub times of %s: %v", d.Task, err)
			continue
		}
		events, failure := c.fetchGitHub(f, cfg, local)
		if failure != "" {
			c.log("GitHub times of %s: %s", d.Task, failure)
		}
		if err := c.Service.RecordGitHubTimes(d.Task, events, failure); err != nil {
			c.log("GitHub times of %s: %v", d.Task, err)
		}
	}
}

// githubFetchOf is what task's GitHub fetch asks: its repository, PR and
// every branch its attempts worked on, and its current attempt's host.
func (c *Coordinator) githubFetchOf(task string) (githubFetch, error) {
	var f githubFetch
	err := read(c.Service.Store, func(tx *control.Tx) error {
		item, _ := tx.Item(task)
		repo, _ := tx.Item(item.Repo)
		f = githubFetch{task: task, req: hostops.TimesRequest{Repo: repo.Slug, PR: control.PRNumber(item.PR)}}
		for _, at := range tx.AttemptsFor(task) {
			if at.Branch != "" {
				f.req.Branches = append(f.req.Branches, at.Branch)
			}
			if at.ID == item.Attempt {
				f.host = at.Host
			}
		}
		return tx.Err()
	})
	return f, err
}

// fetchGitHub makes f's host call and returns its events, or why it failed.
// A task with no repository slug, PR or branch has nothing to fetch.
func (c *Coordinator) fetchGitHub(f githubFetch, cfg *hosts.Config, local hosts.Host) ([]control.TimelineEvent, string) {
	if f.req.Repo == "" || f.req.PR == 0 && len(f.req.Branches) == 0 {
		return nil, ""
	}
	host, ok := cfg.Hosts[f.host]
	if !ok {
		host = local
	}
	times, err := remote.GitHubTimes(c.Client(host), f.req)
	if err != nil {
		return nil, fmt.Sprintf("host %s: %v", host.Name, err)
	}
	return githubEvents(times), ""
}

// githubEvents are a task's GitHub times as its timeline's events: the PR's
// opening and merge, each push, and each CI run, a span once it started.
// A time GitHub did not give is no event.
func githubEvents(t hostops.Times) []control.TimelineEvent {
	var out []control.TimelineEvent
	ev := func(id, kind, detail string) control.TimelineEvent {
		return control.TimelineEvent{Source: control.SourceGitHub, SourceID: id, Kind: kind, Detail: detail}
	}
	if pr := t.PR; pr != nil {
		e := ev("pr/opened", control.EventPROpened, "#"+strconv.Itoa(pr.Number))
		e.At = pr.Opened
		if !pr.Opened.IsZero() {
			out = append(out, e)
		}
		if !pr.Merged.IsZero() {
			e = ev("pr/merged", control.EventPRMerged, "#"+strconv.Itoa(pr.Number))
			e.At = pr.Merged
			out = append(out, e)
		}
	}
	for _, p := range t.Pushes {
		detail := fmt.Sprintf("%s %s..%s", p.Branch, short(p.Before), short(p.After))
		if p.Forced {
			detail += ", forced"
		}
		e := ev("push/"+strconv.FormatInt(p.ID, 10), control.EventPush, detail)
		e.At = p.At
		if !p.At.IsZero() {
			out = append(out, e)
		}
	}
	for _, r := range t.Runs {
		e := ev(fmt.Sprintf("ci/%d/%d", r.ID, max(r.Attempt, 1)), control.EventCI, ciDetail(r))
		e.At = r.Started
		if e.At.IsZero() {
			e.At = r.Created
		}
		if r.Status == "completed" && !r.Updated.Before(e.At) {
			e.End = r.Updated
		}
		if !e.At.IsZero() {
			out = append(out, e)
		}
	}
	return out
}

// ciDetail says what a run was and how it ended.
func ciDetail(r hostops.CIRun) string {
	outcome := r.Conclusion
	if r.Status != "completed" {
		outcome = r.Status
	}
	return fmt.Sprintf("%s (%s) on %s: %s", r.Name, r.Event, short(r.Head), outcome)
}

// short is a commit's first seven characters.
func short(sha string) string { return sha[:min(len(sha), 7)] }
