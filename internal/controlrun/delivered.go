package controlrun

import (
	"errors"
	"fmt"
	"strings"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/remote"
)

// afterDelivery is an ended plan's cleanup as one pass reads it: its
// integration branch, unless settled, and its integrated tasks still to
// release. A plan that ended with nothing to deliver has no such task.
type afterDelivery struct {
	plan         control.Item
	repo, remote string
	tasks        []keptRun
}

// keptRun is an integrated task's run, whose worktree and branch its host
// kept for the plan's delivery: ended is true once its attempt has ended,
// so its session is released already.
type keptRun struct {
	task, attempt, host, name, head string
	ended                           bool
}

// deliveries cleans up after each coordinated plan's verified delivery, and
// only then: each integrated task's kept worktree and branch is released on
// its host, as a merged task's is, and the plan's integration branch is
// deleted from origin from its recorded tip. The plan stays coordinated
// until both are done (control.CleanupPending), keeping its records.
func (c *Coordinator) deliveries(cfg *hosts.Config, local hosts.Host) error {
	var plans []afterDelivery
	err := read(c.Service.Store, func(tx *control.Tx) error {
		for _, root := range tx.CoordinatedItems() {
			if tasks := tx.ItemsOfPlan(root.ID); root.Kind == "plan" && control.CleanupPending(root, tasks) {
				plans = append(plans, delivered(tx, root, tasks))
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, p := range plans {
		for _, r := range p.tasks {
			if err := c.releaseKept(p.plan, r, cfg); err != nil {
				c.log("delivery cleanup %s: %v", r.task, err)
			}
		}
		if err := c.deleteBranch(p, local); err != nil {
			c.log("delivery cleanup %s: %v", p.plan.ID, err)
		}
	}
	return nil
}

// delivered is plan's cleanup still to do.
func delivered(tx *control.Tx, plan control.Item, tasks []control.Item) afterDelivery {
	repo, _ := tx.Item(plan.Repo)
	p := afterDelivery{plan: plan, repo: repo.Slug, remote: repo.Remote}
	for _, t := range tasks {
		if t.Integrated == nil || plan.Delivered.TaskReleased(t.ID) {
			continue
		}
		at, _ := tx.Attempt(t.Attempt)
		p.tasks = append(p.tasks, keptRun{task: t.ID, attempt: t.Attempt, host: at.Host, name: sessionName(repo.Slug, control.Number(t.ID)),
			head: t.Integrated.Commit, ended: t.Attempt == "" || at.State == "ended"})
	}
	return p
}

// releaseKept releases r's kept worktree and branch on its host, as a done
// task's run is released, once its session is. The branch goes only if its
// tip is the commit the task integrated, or on the default branch. What the
// release leaves, or a host gone from hosts.toml, is told to the operator;
// so is each distinct failure, tried again each pass, unless recovery
// handles it (recoversKept).
func (c *Coordinator) releaseKept(plan control.Item, r keptRun, cfg *hosts.Config) error {
	if !r.ended || c.recoversKept(r) {
		return nil
	}
	err := c.releaseKeptNow(plan, r, cfg)
	p := func(why string) control.Parts {
		return control.NoticeOf(control.NoticeStuck,
			fmt.Sprintf("Releasing %s's kept worktree and branch on host %s after %s's delivery failed; it is tried again each pass.", r.task, r.host, plan.ID), why, "")
	}
	if err != nil && !c.recoversKept(r) {
		if rerr := c.raiseKept(plan.ID, r, p("")); rerr != nil {
			return errors.Join(err, rerr)
		}
	}
	var unreachable *remote.UnreachableError
	var failed *keptFailure
	switch {
	case errors.As(err, &unreachable):
		return nil // the next pass, once the host answers
	case errors.As(err, &failed):
		return c.notice(r.task, "delivery-release/"+distinct(failed.err.Error()), p(failed.err.Error()))
	}
	return err
}

// raiseKept raises the cause that r's release fails. The next pass's retry
// mostly clears a failure, so the task is stuck once it has failed for as
// long as recovery waits. From then it stays so until a release succeeds: a
// host that does not answer, or a restart, which forgets the failures, does
// not end it.
func (c *Coordinator) raiseKept(plan string, r keptRun, p control.Parts) error {
	was := len(c.raised[plan])
	if err := c.keepFound(plan, func(o control.Cause) bool { return o.Item == r.task && o.Key == "delivery-release" }); err != nil || len(c.raised[plan]) > was {
		return err
	}
	if f := c.releaseFailure(keptKey(r.attempt)); f.Failing() {
		c.keepCause(plan, control.Cause{Item: r.task, Reason: control.StuckBlocked, Key: "delivery-release", Since: f.Since, Landed: true}, p)
	}
	return nil
}

// keptFailure is a kept run's release its host failed.
type keptFailure struct{ err error }

func (f *keptFailure) Error() string { return f.err.Error() }
func (f *keptFailure) Unwrap() error { return f.err }

// releaseKeptNow is releaseKept's release, for legacy cleanup and
// recovery's retry alike: a failure on the host is a *keptFailure, and is
// remembered for the cleanup trigger until a release succeeds.
func (c *Coordinator) releaseKeptNow(plan control.Item, r keptRun, cfg *hosts.Config) error {
	host, ok := cfg.Hosts[r.host]
	if !ok {
		if err := c.notice(r.task, "delivery-left/"+r.task, control.NoticeOf(control.NoticeCleanup,
			fmt.Sprintf("%s's kept worktree and branch were not released after %s's delivery.", r.task, plan.ID),
			fmt.Sprintf("Its host %q is not in hosts.toml.", r.host), "Remove "+r.name+"'s worktree and branch there yourself.")); err != nil {
			return err
		}
		return c.Service.RecordTaskReleased(r.task)
	}
	got, err := c.Client(host).Release(r.name, hostops.RunDone, r.head)
	if err != nil {
		c.releaseFailed(keptKey(r.attempt), err)
		var unreachable *remote.UnreachableError
		if errors.As(err, &unreachable) {
			return err
		}
		return &keptFailure{err}
	}
	c.releaseDone(keptKey(r.attempt))
	if got.WorktreeKept || got.Note != "" {
		var left []string
		if got.WorktreeKept {
			left = append(left, "Its worktree "+got.Worktree+" was kept.")
		}
		if got.Note != "" {
			left = append(left, got.Note)
		}
		if err := c.notice(r.task, "delivery-left/"+r.task, control.NoticeOf(control.NoticeCleanup,
			fmt.Sprintf("%s's release after %s's delivery left something on host %s.", r.task, plan.ID, host.Name), strings.Join(left, " "), "")); err != nil {
			return err
		}
	}
	return c.Service.RecordTaskReleased(r.task)
}

const refusedDelete = "delivery-branch/"

// deleteBranch deletes the ended plan's integration branch from origin,
// from its recorded tip, on the coordinator's own host. A branch already gone
// is deleted; one at another tip is kept, and the operator told. Any other
// outcome is tried again next pass.
func (c *Coordinator) deleteBranch(p afterDelivery, local hosts.Host) error {
	d, in, after := p.plan.Delivered, p.plan.Integration, "its delivery"
	if d.BranchSettled() {
		return nil
	}
	if d == nil {
		after = "it ended with nothing to deliver"
	}
	got, err := remote.PlanBranch(c.Client(local), hostops.PlanBranchRequest{Repo: p.repo, Remote: p.remote, Branch: in.Branch,
		Delete: true, ExpectedTip: in.Tip})
	var refused *hostops.RefusedError
	var outdated *remote.OutdatedError
	switch {
	case errors.As(err, &refused), errors.As(err, &outdated):
		return c.raise(p.plan.ID, control.Cause{Item: p.plan.ID, Reason: control.StuckBlocked, Key: refusedDelete + distinct(err.Error())}, control.NoticeOf(control.NoticeStuck,
			fmt.Sprintf("Host %s refused to delete %s's integration branch %s after %s; it is tried again each pass.", local.Name, p.plan.ID, in.Branch, after), err.Error(), ""))
	case err != nil:
		return errors.Join(err, c.keepFound(p.plan.ID, func(o control.Cause) bool { return strings.HasPrefix(o.Key, refusedDelete) }))
	}
	switch got.Code {
	case hostops.BranchDeleted, hostops.BranchMissing:
		return c.Service.RecordBranchDeleted(p.plan.ID, "")
	case hostops.BranchKept:
		if err := c.notice(p.plan.ID, "delivery-branch-kept", control.NoticeOf(control.NoticeCleanup,
			fmt.Sprintf("%s's integration branch %s was kept on origin after %s.", p.plan.ID, in.Branch, after),
			got.Reason+".", "Delete it yourself once you have checked what is on it.")); err != nil {
			return err
		}
		return c.Service.RecordBranchDeleted(p.plan.ID, got.Tip)
	}
	return fmt.Errorf("unreadable reply %q deleting %s: %s", got.Code, in.Branch, got.Reason)
}
