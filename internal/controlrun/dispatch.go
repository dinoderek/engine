package controlrun

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/reconcile"
	"github.com/dinoderek/engine/internal/remote"
	"github.com/dinoderek/engine/internal/session"
)

// dispatch reserves an attempt for a's item, at its version in tx, and
// launches it where a places it.
func (c *Coordinator) dispatch(tx *control.Tx, a reconcile.Action, cfg *hosts.Config) error {
	item, _ := tx.Item(a.Item)
	out, err := c.Service.DispatchAt(tx, item, control.LaunchSlot{Host: a.Host, Harness: a.Harness, Rule: a.Rule, Lender: a.Lender, Seen: a.Seen})
	if err != nil {
		return err
	}
	// Only a new execution releases: a replayed one may have a spawn still
	// in flight on the host, whose window and worktree release would take.
	if _, replay := tx.Attempt(out.Attempt.ID); !replay {
		c.releaseEnded(tx, *out.Item, *out.Attempt, c.Client(cfg.Hosts[out.Attempt.Host]))
	}
	return c.launch(tx, *out.Attempt, out.Credential, a.Resume, cfg)
}

// sessionModels returns the tier label a session records, the model and
// effort it runs at, and its reviewer's. A planner records deep, the tier a
// host accepts, but runs on the harness's planner role.
func sessionModels(cfg *hosts.Config, item control.Item, harness string) (string, hosts.TierModel, hosts.TierModel, error) {
	tier, run := cmp.Or(hosts.Tier(item.Tier), hosts.Standard), hosts.Tier("")
	if item.Kind == "plan" {
		tier, run = hosts.Deep, hosts.Planner
	}
	model, err := cfg.Model(harness, cmp.Or(run, tier))
	if err != nil {
		return "", hosts.TierModel{}, hosts.TierModel{}, err
	}
	reviewer, err := cfg.Model(harness, hosts.Reviewer)
	return string(tier), model, reviewer, err
}

// launch has the attempt's host start its session; resume says an earlier
// attempt ran, so the session resumes the task's own branch.
func (c *Coordinator) launch(tx *control.Tx, at control.Attempt, credential string, resume bool, cfg *hosts.Config) error {
	item, _ := tx.Item(at.Item)
	tier, model, reviewer, err := sessionModels(cfg, item, at.Harness)
	if err != nil {
		return err
	}
	repo, _ := tx.Item(item.Repo)
	requires := item.Requires
	if item.Kind == "task" {
		requires = control.Requires(repo, item)
	}
	req := hostops.ControlRequest{URL: c.URL, Credential: credential, Attempt: at.ID, Remote: repo.Remote,
		Spawn: hostops.SpawnRequest{Repo: repo.Slug, Task: control.Number(item.ID), Feature: item.Plan, Title: session.Title(control.WorkName(repo, item), item.Title), Mode: hostops.HandsOff,
			Harness: at.Harness, APIKeyName: at.APIKeyName, Tier: tier, Model: model.Model, Effort: model.Effort, RunID: at.RunID, Heavy: cfg.Heavy(requires)}}
	if item.Kind == "task" {
		req.TaskPlan = control.Number(item.Plan)
		req.Branch, resume = priorTaskBranch(tx, at)
	}
	req.Spawn.Resume = resume
	req.Spawn.Kickoff = kickoff(item, at, reviewer, resume) + movedKickoff(tx, at) + droppedKickoff(tx, item)
	if resume && item.PreviousBases != nil {
		req.Spawn.Kickoff += planMoveKickoff(item, control.Root(tx, item))
	}
	req.Contains = continuity(tx, item, at)
	if plan := control.Root(tx, item); item.Kind == "task" && control.EffectiveDelivery(plan) == control.DeliveryPlan {
		in := plan.Integration
		if !in.Usable() {
			return fmt.Errorf("%s's integration branch is not ready to start %s from", plan.ID, item.ID)
		}
		req.BaseBranch, req.BaseTip = in.Branch, in.Tip
		acceptance, _ := control.AcceptanceTask(control.DeliveryTasks(plan, tx.ItemsOfPlan(plan.ID)))
		req.Spawn.Kickoff += deliveryKickoff(in, acceptance == item.ID)
	}
	// A read that failed above left zero values in req: never spawn on them.
	if err := tx.Err(); err != nil {
		return err
	}
	// The check marks the launch in flight (control.Attempt.Launching), so
	// it comes last: nothing between it and the spawn can fail.
	launch, err := c.Service.CheckLaunch(item.ID, at.ID)
	if err != nil {
		return err
	}
	req.Spawn.Kickoff += pageKickoff(launch.Page)
	if launch.Instructions != "" {
		req.Spawn.Kickoff += "\n\nAdditional repository instructions for " + repo.Slug + ":\n" + launch.Instructions + "\n"
	}
	spawned, err := remote.ControlSpawn(c.Client(cfg.Hosts[at.Host]), req)
	var refused *hostops.RefusedError
	var outdated *remote.OutdatedError
	if errors.As(err, &outdated) {
		// The host refused a field its engine predates: its setup's.
		err = &hostops.RefusedError{Reason: outdated.Error(), Cause: hostops.CauseConfig}
	}
	if errors.As(err, &refused) {
		c.refused(item, at, launch.Version, refused)
		return err
	}
	if err != nil {
		_ = c.notice(item.ID, recoveryKey(at.ID, err), control.NoticeOf(control.NoticeStuck,
			"Dispatch has an unresolved outcome; its execution stays reserved.", err.Error(), ""))
		return err
	}
	return c.Service.Started(at.ID, spawned.Window, spawned.PaneKey, spawned.Branch)
}

// refused records the host's refusal of at's launch on the attempt. A
// task's launch refused for the host's own setup ends there. Other refusals
// are retried each pass, and the server records any notice with the
// refusal, unless recovery handles them.
func (c *Coordinator) refused(item control.Item, at control.Attempt, version int, refused *hostops.RefusedError) {
	reason := refused.Reason
	end := refused.Config()
	if at.APIKeyName != "" {
		label := fmt.Sprintf("api key %q", at.APIKeyName)
		if !strings.Contains(reason, label) || !strings.Contains(reason, at.Host) {
			reason = fmt.Sprintf("%s on %s: %s", label, at.Host, reason)
		}
		end = end && !at.Launching && !at.Unresolved
	}
	_, err := c.Service.Refused(control.Refusal{Attempt: at.ID, Version: version, Reason: reason, Cause: refused.Cause, End: end,
		Recovered: c.recoversRefusal(item.ID, at)})
	if err != nil {
		c.log("record the refusal of %s: %v", at.ID, err)
	}
}

// refusalKey is the notice key for a keyed dispatch's replay wait: one per
// attempt and distinct reason, like recoveryKey.
func refusalKey(attempt, reason string) string {
	return "refused/" + attempt + "/" + distinct(reason)
}

// recoveryKey is the notice key of a dispatch's unresolved outcome: one per
// attempt and distinct error, told apart by its first line, so each new
// error posts once and its repeats on later passes post nothing. tmux's
// window, pane and session ids are masked, since each try opens a new window
// and tmux never reuses an id, so the same failure would differ every pass.
func recoveryKey(attempt string, err error) string {
	return "dispatch/" + attempt + "/" + distinct(err.Error())
}

// distinct is a short hash of text's first line, tmux ids masked.
func distinct(text string) string {
	first, _, _ := strings.Cut(text, "\n")
	sum := sha256.Sum256([]byte(tmuxID.ReplaceAllString(first, "$1#")))
	return hex.EncodeToString(sum[:6])
}

// tmuxID is a tmux window (@3), pane (%12) or session ($1) id.
var tmuxID = regexp.MustCompile(`([@%$])\d+`)

// priorTaskBranch returns the recorded branch and whether this is a resume.
// A started attempt without a branch leaves compatibility selection to the host.
func priorTaskBranch(tx *control.Tx, current control.Attempt) (string, bool) {
	resume := false
	for _, at := range slices.Backward(tx.AttemptsFor(current.Item)) {
		if control.Number(at.ID) >= control.Number(current.ID) {
			continue
		}
		if at.Branch != "" {
			return at.Branch, true
		}
		if at.Window != "" {
			resume = true
		}
	}
	return "", resume
}

// hadEarlierAttempt reports whether an attempt for item other than current
// ran on a host: a retry or a resume, whose branch is the task's own. An
// attempt that never opened a window, such as one the host refused, does not
// count, so a stray branch it was refused for is never adopted.
func hadEarlierAttempt(tx *control.Tx, item, current string) bool {
	for _, at := range tx.AttemptsFor(item) {
		if at.ID != current && at.Window != "" {
			return true
		}
	}
	return false
}

// releaseEnded releases, before a new execution's first launch, the session
// an ended earlier attempt of item left on the execution's host, as the host
// refuses a window name in use and a worktree left on the task's branch. It
// acts only on a successful read of the host that shows the task's window
// dead or absent, and whose newest run under that name is not this
// execution's own; a live window, or one that cannot be read, is left alone.
// Release keeps a worktree with uncommitted changes, and the branch; a
// stopped session's worktree stays whatever its state, for the resume.
func (c *Coordinator) releaseEnded(tx *control.Tx, item control.Item, at control.Attempt, client remote.Client) {
	last, ok := endedEarlier(tx, item.ID, at)
	if !ok {
		return
	}
	outcome := hostops.RunEnded
	if last.Reason == control.EndStopped {
		outcome = hostops.RunStopped
	}
	status, err := client.Status()
	if err != nil || status.RunsError != "" {
		return
	}
	name := windowName(tx, item)
	for _, w := range status.Windows {
		if w.Name == name && w.Alive {
			return
		}
	}
	for _, r := range status.Runs {
		if r.Name == name && r.Record.RunID == at.RunID {
			return
		}
	}
	if _, err := client.Release(name, outcome, ""); err != nil {
		c.log("release the ended session %s on %s: %v", name, at.Host, err)
	}
}

// endedEarlier is the newest attempt of item other than current that ran on
// current's host and has ended: the one whose session that host still holds.
func endedEarlier(tx *control.Tx, item string, current control.Attempt) (last control.Attempt, ok bool) {
	for _, at := range tx.AttemptsFor(item) {
		if at.ID != current.ID && at.Host == current.Host && at.State == "ended" && at.Window != "" && control.Number(at.ID) > control.Number(last.ID) {
			last, ok = at, true
		}
	}
	return last, ok
}

// windowName is the task's tmux window name on a host, <repo>-<task>.
func windowName(tx *control.Tx, item control.Item) string {
	repo, _ := tx.Item(item.Repo)
	_, name, _ := strings.Cut(repo.Slug, "/")
	return fmt.Sprintf("%s-%d", name, control.Number(item.ID))
}

func kickoff(item control.Item, at control.Attempt, reviewer hosts.TierModel, resume bool) string {
	role := "executor"
	if item.Kind == "plan" {
		role = "planner"
	}
	text := fmt.Sprintf("Use the engine skill's server %s mode for %s. Read engine %s show %s and its updates. "+
		"All plan/task state, messages, approvals and merge requests use the engine server CLI, never GitHub issues. "+
		"Execution: %s. Reviewer model: %s, effort %s. Reviewer harness: %s. "+
		"The repository's tests, review and pinned-head merge rules apply. Read the server plan-source reference before working.",
		role, item.ID, item.Kind, item.ID, at.ID, reviewer.Model, reviewer.Effort, at.Harness)
	if at.Loan.From != "" {
		text += " Run engine task checkpoint " + item.ID + " now and before each expensive stage, including gates and reviews. On yield record your next step with engine step and end the turn. Resume there on wake without skipping any gate."
	}
	if resume {
		text += " This is a resume: an earlier attempt already worked on this " + item.Kind + ". Its branch holds the work it pushed; " +
			"read the updates since it started, check what the branch already has, and continue from there."
	}
	if resume && item.Kind == "plan" {
		text += " It may have created cards already: reuse those engine task list " + item.ID + " shows, never create a card that exists, and create only those still missing."
	}
	return text
}

func (c *Coordinator) reconcileDispatches(root string, fleet reconcile.Fleet, cfg *hosts.Config) error {
	return read(c.Service.Store, func(tx *control.Tx) error {
		rootItem, _ := tx.Item(root)
		if !rootItem.Coordinating {
			return nil
		}
		for _, item := range append(tx.ItemsOfPlan(root), rootItem) {
			at, ok := tx.Attempt(item.Attempt)
			if !ok || at.State != "dispatching" {
				continue
			}
			h, known := fleet.Host(at.Host)
			if why := replayHostWait(h, known); why != "" {
				if at.APIKeyName != "" {
					reason := fmt.Sprintf("host %s: %s for api key %q", at.Host, why, at.APIKeyName)
					if err := c.waitForReplay(item, at, reason, known); err != nil {
						return err
					}
				}
				continue
			}
			if err := c.reconcileDispatch(tx, item, at, fleet, cfg); err != nil {
				return err
			}
		}
		return nil
	})
}

// replayHostWait reports why a host read cannot prove whether a reserved
// launch has already opened a window. It omits raw host and run-file errors.
func replayHostWait(h reconcile.HostLoad, known bool) string {
	switch {
	case !known:
		return "host is no longer configured to replay the dispatch"
	case h.Unreachable != "":
		return "could not read the host status to replay the dispatch"
	case h.Status.RunsError != "":
		return "could not read the host run records to replay the dispatch"
	}
	return ""
}

// endRefusedDispatches ends each refused dispatch the operator stopped or
// moved (control.Attempt.Ending), before anything else in a pass, whether
// or not its plan's coordination runs and its host answers: no launch of it
// is in flight. CheckDispatch ends it, as it would before a launch.
func (c *Coordinator) endRefusedDispatches() error {
	var ending []control.Attempt
	if err := read(c.Service.Store, func(tx *control.Tx) error {
		for _, at := range tx.DispatchingAttempts() {
			if at.Ending != "" {
				ending = append(ending, at)
			}
		}
		return nil
	}); err != nil {
		return err
	}
	for _, at := range ending {
		if _, err := c.Service.CheckDispatch(at.Item, at.ID); err != nil {
			c.log("coordinator: %s: %v", at.ID, err)
		}
	}
	return nil
}

func (c *Coordinator) reconcileDispatch(tx *control.Tx, item control.Item, at control.Attempt, fleet reconcile.Fleet, cfg *hosts.Config) error {
	h, _ := fleet.Host(at.Host)
	for _, r := range h.Status.Runs {
		if r.Record.RunID == at.RunID {
			if r.Record.APIKeyName != at.APIKeyName {
				why := fmt.Sprintf("the run on %s does not match its recorded api key %q", at.Host, at.APIKeyName)
				return c.waitForReplay(item, at, why, false)
			}
			_, window, _ := strings.Cut(r.Record.Tmux, ":")
			if window == "" {
				continue
			}
			return c.Service.Started(at.ID, window, r.PaneKey, r.Record.Branch)
		}
	}
	if at.Loan.From != "" {
		if retry, err := c.retryLoan(tx, at, item, fleet); err != nil || !retry {
			return err
		}
	}
	if why := h.KeyProblem(at.APIKeyName, at.Harness, cfg.CheckAPIKeyHost); why != "" {
		return c.keyedReplayWait(item, at, why)
	}
	credentials := tx.DispatchTokens(at.ID)
	if len(credentials) != 1 {
		return fmt.Errorf("dispatch %s has no unique credential receipt", at.ID)
	}
	if err := c.launch(tx, at, credentials[0], hadEarlierAttempt(tx, item.ID, at.ID), cfg); err != nil {
		c.log("recover dispatch %s: %v", at.ID, err)
	}
	return nil
}

// keyedReplayWait refuses a reserved dispatch when the host advertises no
// usable key. If a launch could still be in flight, it stays reserved.
func (c *Coordinator) keyedReplayWait(item control.Item, at control.Attempt, why string) error {
	if at.Launching || at.Unresolved {
		return c.waitForReplay(item, at, why, false)
	}
	version, err := c.Service.CheckDispatch(item.ID, at.ID)
	if err != nil {
		return err
	}
	c.refused(item, at, version, &hostops.RefusedError{Reason: why, Cause: hostops.CauseConfig})
	return nil
}

func (c *Coordinator) waitForReplay(item control.Item, at control.Attempt, why string, unread bool) error {
	if err := c.Service.WaitForReplay(at.ID, why, unread); err != nil {
		return err
	}
	return c.notice(item.ID, refusalKey(at.ID, why), control.NoticeOf(control.NoticeStuck, "Dispatch stays reserved.", why, ""))
}

// ConfirmEnded checks, for the operator's attempt reconcile, that a host it
// reads successfully shows attempt id's session gone, refusing to infer death
// from an outage or an unfinished dispatch. A running attempt needs no live
// window and a recorded run; a task's dispatching one, no window of its name
// and no run record at all, so no launch of it is in place to adopt. A
// planner's dispatch is refused, as only a retry dispatches a planner again,
// unless its plan is to be dropped. Its refusals are 409 problems with reason
// control.ReasonReconcileRefused.
func (c *Coordinator) ConfirmEnded(id string) error {
	var at control.Attempt
	var ok, plan bool
	var name string
	if err := read(c.Service.Store, func(tx *control.Tx) error {
		if at, ok = tx.Attempt(id); !ok {
			return nil
		}
		item, _ := tx.Item(at.Item)
		plan = item.Kind == "plan" && item.Dropped == nil
		if at.State != "ended" {
			name = windowName(tx, item)
		}
		return nil
	}); err != nil {
		return err
	}
	if !ok {
		return &control.Problem{Status: 404, Message: "unknown execution"}
	}
	if at.State == "ended" {
		return nil
	}
	if at.State == "dispatching" && plan {
		return refuseReconcile("a planner's dispatch is retried each pass, never reconciled")
	}
	cfg, _, err := c.configuration()
	if err != nil {
		return refuseReconcile("read the host configuration: %v", err)
	}
	host, ok := cfg.Hosts[at.Host]
	if !ok {
		return refuseReconcile("execution host %s is not configured", at.Host)
	}
	status, err := c.Client(host).Status()
	if err != nil {
		return refuseReconcile("host %s could not be read, so the session may be alive: %v", at.Host, err)
	}
	if status.RunsError != "" {
		return refuseReconcile("host %s's run records are unreadable", at.Host)
	}
	if at.State == "dispatching" {
		return dispatchGone(status, name, at)
	}
	for _, w := range status.Windows {
		if w.Name == name && w.Alive {
			return refuseReconcile("execution is still alive in window %s on %s", name, at.Host)
		}
	}
	for _, r := range status.Runs {
		if r.Record.RunID == at.RunID {
			return nil
		}
	}
	return refuseReconcile("dispatch outcome is unknown; no matching host run record")
}

// dispatchGone confirms that a dispatching attempt left nothing on its host
// (reconcile.DispatchLeftNothing).
func dispatchGone(status hostops.Status, name string, at control.Attempt) error {
	if why := reconcile.DispatchLeftNothing(status.Windows, status.Runs, name, at); why != "" {
		return refuseReconcile("%s", why)
	}
	return nil
}

func refuseReconcile(format string, args ...any) error {
	return &control.Problem{Status: 409, Reason: control.ReasonReconcileRefused, Message: fmt.Sprintf(format, args...)}
}

func planMoveKickoff(task, plan control.Item) string {
	text := fmt.Sprintf(" This task changed plans. Possible old bases: %s. New base: %s. Before any refresh, fetch and save the original task head. On a retry, first check whether replay already happened. Never replay completed edits twice. Carry over only this task's own commits. ", strings.Join(task.PreviousBases, ", "), control.TaskBase(plan))
	text += "Run git merge-base on the saved head against every listed old base (use recorded tips). Choose the most recent common ancestor on the saved branch, checking the log and diff to identify the actual fork. A move may have been interrupted before or after replay. "
	if len(task.ReplayCommits) > 0 {
		text += "Start a temporary branch at the new base. Replay the task's landed edits first with git cherry-pick " + strings.Join(task.ReplayCommits, " ") + ". Then cherry-pick only remaining task edits from the actual fork..saved head range, in order. Skip patch-equivalent copies of landed edits. Update the task branch to the result even if the range is empty."
	} else {
		text += "Use git rebase --onto <new-base> <old-base-commit> using the common ancestor with the old base."
	}
	return text + " Exclude syncs and sibling changes, resolve conflicts as for a refresh and verify the diff. Retarget any open task PR to the new base when resuming."
}
