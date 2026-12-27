package controlrun

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/reconcile"
	"github.com/dinoderek/engine/internal/remote"
)

// dropsPerPass bounds the dropped tasks one pass cleans up after, so a large
// plan's drop never holds a pass up: the rest wait for the next.
const dropsPerPass = 3

// droppedTask is a dropped task as one step of its cleanup reads it.
type droppedTask struct {
	task     control.Item
	repo     string
	name     string // its session's, on any host
	branch   string // the newest its attempts recorded
	attempts []control.Attempt
}

// cleanUpDropped takes the cleanup after each drop as far as it goes
// (reconcile.NextDropStep), whether or not the task's plan is coordinated. It
// follows the pass's own releases, which push a stopped session's branch and
// close its window first.
func (c *Coordinator) cleanUpDropped() {
	var due []control.Item
	if err := read(c.Service.Store, func(tx *control.Tx) error { due = tx.DropsToClean(c.now()); return nil }); err != nil {
		c.log("cleanup after drops: %v", err)
		return
	}
	if len(due) == 0 {
		return
	}
	cfg, local, err := c.configuration()
	if err != nil {
		c.log("cleanup after drops: %v", err)
		return
	}
	for _, t := range due[:min(len(due), dropsPerPass)] {
		if err := c.cleanUpDrop(t.ID, cfg, local); err != nil {
			c.log("cleanup after the drop of %s: %v", t.ID, err)
		}
	}
}

// cleanUpDrop takes task's cleanup step by step, reading the records anew
// before each, so a reopen meanwhile stops it, until it is done or a step must
// be tried again later.
func (c *Coordinator) cleanUpDrop(task string, cfg *hosts.Config, local hosts.Host) error {
	configured := func(host string) bool { _, ok := cfg.Hosts[host]; return ok }
	for {
		var d droppedTask
		if err := read(c.Service.Store, func(tx *control.Tx) error { d = droppedOf(tx, task); return tx.Err() }); err != nil {
			return err
		}
		step := reconcile.NextDropStep(d.task, d.attempts, configured)
		if step.Kind == reconcile.DropNone {
			return nil
		}
		p := c.dropStep(d, step, cfg, local)
		if err := c.Service.RecordDropCleanup(task, d.task.Dropped.At, p); err != nil {
			return err
		}
		if p.Failure != "" {
			return errors.New(p.Failure)
		}
	}
}

func droppedOf(tx *control.Tx, id string) droppedTask {
	task, _ := tx.Item(id)
	repo, _ := tx.Item(task.Repo)
	d := droppedTask{task: task, repo: repo.Slug, name: sessionName(repo.Slug, control.Number(id)), attempts: tx.AttemptsFor(id)}
	newest := 0
	for _, at := range d.attempts {
		if n := control.Number(at.ID); at.Branch != "" && n > newest {
			d.branch, newest = at.Branch, n
		}
	}
	return d
}

// dropStep does step and returns what to record of it.
func (c *Coordinator) dropStep(d droppedTask, step reconcile.DropStep, cfg *hosts.Config, local hosts.Host) control.DropProgress {
	switch step.Kind {
	case reconcile.DropWait:
		return control.DropProgress{Failure: fmt.Sprintf("Its session %s on host %s is not released yet.", d.name, step.Run.Host)}
	case reconcile.DropSave:
		return c.saveDropped(d, step.Run, cfg.Hosts[step.Run.Host])
	case reconcile.DropClosePR:
		host, ok := cfg.Hosts[step.Run.Host]
		if !ok {
			host = local
		}
		return c.closeDroppedPR(d, host)
	case reconcile.DropRemove:
		host, ok := cfg.Hosts[step.Run.Host]
		if !ok {
			return control.DropProgress{Removed: step.Run.Host, Left: leftOnGoneHost(d, step.Run)}
		}
		return c.removeDropped(d, host)
	}
	return control.DropProgress{Done: true}
}

// leftOnGoneHost says what the operator has to do on at's host, which is no
// longer in hosts.toml. Commits of a session never released there may be on
// no other machine.
func leftOnGoneHost(d droppedTask, at control.Attempt) string {
	first := "check its worktree for uncommitted changes"
	if !at.MoveReleased && !slices.Contains(d.task.Dropped.CleanedUp().Saved, at.Host) {
		first = "push its branch, whose commits origin may lack, and " + first
	}
	return fmt.Sprintf("Host %s is not in hosts.toml, so engine left its session %s there. Before you remove that worktree yourself, %s.", at.Host, d.name, first)
}

// saveDropped pushes the branch of the session at left on host, which no stop
// or move ended, and closes its window if it is still open. A push that fails
// keeps everything, the PR too.
func (c *Coordinator) saveDropped(d droppedTask, at control.Attempt, host hosts.Host) control.DropProgress {
	c.archiveBeforeRelease(at.ID, host)
	got, err := c.Client(host).Release(d.name, hostops.RunMoved, "")
	switch {
	case err != nil:
		return control.DropProgress{Failure: fmt.Sprintf("Closing its session %s on host %s failed: %v.", d.name, host.Name, err)}
	case got.Unpushed != "" && !got.OnlyUncommitted && !got.Gone:
		return control.DropProgress{Tell: true, Failure: droppedLacks(d.name, host.Name, got.Unpushed)}
	}
	return control.DropProgress{Saved: host.Name}
}

// droppedLacks says what of a dropped task's work is only on host.
func droppedLacks(name, host, lacks string) string {
	return fmt.Sprintf("Origin lacks work of its session %s on host %s: %s.", name, host, lacks)
}

// closeDroppedPR closes the PR recorded on the task, on host.
func (c *Coordinator) closeDroppedPR(d droppedTask, host hosts.Host) control.DropProgress {
	pr := d.task.PR
	open := func(why string) control.DropProgress {
		return control.DropProgress{PRSettled: true, Left: fmt.Sprintf("Its PR %s was not closed: %s.", pr, why)}
	}
	n := control.PRNumber(pr)
	switch {
	case n == 0 || !strings.Contains(strings.ToLower(pr), "/"+strings.ToLower(d.repo)+"/pull/"):
		return open("it is no PR of " + d.repo)
	case d.branch == "":
		return open("no session recorded the task's branch, so it could not be checked")
	}
	got, err := remote.ClosePR(c.Client(host), hostops.ClosePRRequest{Repo: d.repo, PR: n, Branch: d.branch})
	var outdated *remote.OutdatedError
	switch {
	case errors.As(err, &outdated):
		return open(err.Error())
	case err != nil:
		return control.DropProgress{Failure: fmt.Sprintf("Closing its PR %s from host %s failed: %v.", pr, host.Name, err)}
	case got.Code == hostops.PRClosed:
		return control.DropProgress{PRSettled: true, ClosedPR: pr}
	case slices.Contains([]string{hostops.PRSettled, hostops.PRMerged, hostops.PRMissing}, got.Code):
		return control.DropProgress{PRSettled: true}
	case got.Code == hostops.PROtherBranch:
		return open(got.Reason)
	}
	return control.DropProgress{Failure: fmt.Sprintf("Closing its PR %s from host %s got an unreadable reply %q.", pr, host.Name, got.Code)}
}

// removeDropped removes the task's worktree and local branch on host, which
// keeps them when they hold anything origin lacks.
func (c *Coordinator) removeDropped(d droppedTask, host hosts.Host) control.DropProgress {
	got, err := c.Client(host).Release(d.name, hostops.RunDropped, "")
	var outdated *remote.OutdatedError
	p := control.DropProgress{Removed: host.Name}
	where := fmt.Sprintf("the worktree of %s on host %s", d.name, host.Name)
	if got.Worktree != "" {
		where = fmt.Sprintf("the worktree %s on host %s", got.Worktree, host.Name)
	}
	switch {
	case errors.As(err, &outdated):
		p.Left = fmt.Sprintf("Engine kept %s: %v.", where, err)
	case err != nil:
		return control.DropProgress{Failure: fmt.Sprintf("Removing %s failed: %v.", where, err)}
	case got.Unpushed != "":
		p.Left = fmt.Sprintf("Engine kept %s, as origin lacks what it holds: %s.", where, got.Unpushed)
	case got.WorktreeKept:
		p.Left = fmt.Sprintf("Engine could not remove %s: %s.", where, got.Note)
	case got.Note != "":
		p.Left = fmt.Sprintf("Removing %s left a note: %s.", where, got.Note)
	}
	return p
}

// droppedKickoff is what the kickoff of a reopened task adds when its drop
// closed the PR it still records, and not an earlier one.
func droppedKickoff(tx *control.Tx, item control.Item) string {
	if u, closed := tx.LatestUpdate(item.ID, control.KindDropPRClosed); !closed || item.PR == "" || !strings.Contains(u.Body, item.PR+",") {
		return ""
	}
	return " The task was dropped for a while, which closed its PR " + item.PR + ": if it is still closed, reopen it, or open a new one, once the branch is pushed."
}
