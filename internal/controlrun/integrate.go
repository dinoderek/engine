package controlrun

import (
	"errors"
	"fmt"
	"strings"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/reconcile"
	"github.com/dinoderek/engine/internal/remote"
)

// integrationSteps bounds one plan's steps in a pass: a read, a creation
// or a settled call, then at most one integrate call.
const integrationSteps = 4

// planBranch is a plan's integration pass as decided, with the repository
// its host ops name.
type planBranch struct {
	v            reconcile.IntegrationView
	repo, remote string
}

// integrations runs the integration pass of each coordinated plan in plan
// delivery once it is planned: after the merge queues and before any plan's
// pass, so a plan's first tasks start from a branch created this pass and
// a task integrated is done for the rest of it. Reads and creations run on
// the coordinator's own host, each integrate call on its task's host.
func (c *Coordinator) integrations(cfg *hosts.Config, local hosts.Host) error {
	var plans []string
	err := read(c.Service.Store, func(tx *control.Tx) error {
		for _, root := range tx.CoordinatedItems() {
			if root.Kind == "plan" && root.State == "planned" && control.EffectiveDelivery(root) == control.DeliveryPlan && root.Integration != nil {
				plans = append(plans, root.ID)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, plan := range plans {
		if err := c.integration(plan, cfg, local); err != nil {
			c.log("integration %s: %v", plan, err)
		}
	}
	return nil
}

// integration takes plan's steps, each decided on a fresh read, until one
// makes no progress or makes an integrate call.
func (c *Coordinator) integration(plan string, cfg *hosts.Config, local hosts.Host) error {
	for range integrationSteps {
		b, err := c.planBranch(plan)
		if err != nil {
			return err
		}
		step, ok := reconcile.DecideIntegration(b.v)
		if !ok {
			return nil
		}
		more, err := c.integrationStep(b, step, cfg, local)
		if err != nil || !more {
			return err
		}
	}
	return nil
}

func (c *Coordinator) integrationStep(b planBranch, step reconcile.IntegrationStep, cfg *hosts.Config, local hosts.Host) (bool, error) {
	switch step.Kind {
	case reconcile.ReadBranch:
		return c.readBranch(b, local)
	case reconcile.CreateBranch:
		return c.createBranch(b, step.Base, local)
	case reconcile.TurnEntry:
		return true, c.Service.RecordIntegrateTurn(step.Entry.Task, step.Entry.Request.ID)
	}
	return false, c.integrateHead(b, step.Entry, cfg)
}

// planBranch is plan's integration branch and queue, read afresh.
func (c *Coordinator) planBranch(plan string) (planBranch, error) {
	var b planBranch
	err := read(c.Service.Store, func(tx *control.Tx) error {
		p, _ := tx.Item(plan)
		repo, _ := tx.Item(p.Repo)
		b = planBranch{v: reconcile.IntegrationView{Plan: plan}, repo: repo.Slug, remote: repo.Remote}
		if p.Integration != nil {
			b.v.Integration = *p.Integration
		}
		for _, e := range tx.QueueOf(plan) {
			item, _ := tx.Item(e.Task)
			at, _ := tx.Attempt(item.Attempt)
			req, _ := tx.Update(e.Request)
			b.v.Entries = append(b.v.Entries, reconcile.QueueItem{QueueEntry: e, Request: req, State: item.State,
				Question: control.OwnQuestion(tx, item.ID), Stopped: !coordinating(tx, item), Host: at.Host})
		}
		return nil
	})
	return b, err
}

// readBranch reads the branch on origin and acts on it: it settles a call
// whose outcome was unknown, starts a creation, or ends a hold.
func (c *Coordinator) readBranch(b planBranch, local hosts.Host) (bool, error) {
	in := b.v.Integration
	got, err := remote.PlanBranch(c.Client(local), hostops.PlanBranchRequest{Repo: b.repo, Remote: b.remote, Branch: in.Branch})
	if err != nil {
		// Only a read finds a taken name free.
		return false, errors.Join(c.hostFailed(b.v.Plan, local.Name, "read", err), c.keepFound(b.v.Plan, func(o control.Cause) bool { return strings.HasPrefix(o.Key, collisionKey) }))
	}
	if err := c.answered(b); err != nil {
		return false, err
	}
	switch {
	case in.Call != nil:
		return c.settleCall(b, *in.Call, got, local)
	case in.Base == "":
		return c.startCreation(b, got, local)
	}
	return c.findBranch(b, got)
}

// settleCall settles an integrate call whose reply was lost, by where the
// branch is: at the call's head it was integrated, at its expected tip it
// did nothing, and anywhere else, or gone, holds the plan.
func (c *Coordinator) settleCall(b planBranch, call control.BranchCall, got hostops.Branched, local hosts.Host) (bool, error) {
	in := b.v.Integration
	switch {
	case got.Code == hostops.BranchPresent && got.Tip == call.Head:
		if verified(call.Form) {
			return c.verifySettledStep(b, call, local)
		}
		err := c.Service.RecordIntegrated(call.Task, call.Request, call.ExpectedTip,
			"after a call whose outcome was unknown, origin's "+in.Branch+" was found at the head")
		return err == nil, err
	case got.Code == hostops.BranchPresent && got.Tip == call.ExpectedTip:
		if in.Missing || in.Moved != "" {
			if err := c.Service.RecordBranch(b.v.Plan, in.Base, in.Tip); err != nil {
				return false, err
			}
		}
		return true, c.Service.ClearBranchCall(b.v.Plan, call)
	case got.Code == hostops.BranchMissing:
		return false, c.Service.RecordBranchMissing(b.v.Plan, "After an integrate call whose outcome was unknown, "+got.Reason+".")
	}
	return false, c.Service.RecordBranchMoved(b.v.Plan, got.Tip, "After an integrate call whose outcome was unknown, "+got.Reason+".")
}

// verified reports whether the host verifies the evidence of a candidate of
// form, which ran less than the full gate.
func verified(form string) bool { return form == control.FormRefresh || form == control.FormEdit }

// verifySettledStep checks the landed tree after a lost reply without
// attempting another push if origin moved between reads.
func (c *Coordinator) verifySettledStep(b planBranch, call control.BranchCall, local hosts.Host) (bool, error) {
	var ev *control.Evidence
	if err := read(c.Service.Store, func(tx *control.Tx) error {
		u, _ := tx.Update(call.Request)
		ev = u.Evidence
		return nil
	}); err != nil {
		return false, err
	}
	if ev == nil || !verified(ev.Form) {
		return false, c.Service.RecordBranchMoved(b.v.Plan, call.Head, "The integrated candidate has no recorded gate evidence.")
	}
	request := b.integrationRequest(*ev)
	request.VerifyOnly = true
	got, err := remote.Integrate(c.Client(local), request)
	if err != nil {
		return false, c.hostFailed(b.v.Plan, local.Name, "verify candidate", err)
	}
	if got.Code == hostops.IntegrateStale && got.Tip == call.ExpectedTip {
		return true, c.Service.ClearBranchCall(b.v.Plan, call)
	}
	err = c.answerIntegrate(b.v.Plan, call, got)
	return err == nil && got.Code == hostops.IntegrateAlready, err
}

func (b planBranch) integrationRequest(ev control.Evidence) hostops.IntegrateRequest {
	r := hostops.IntegrateRequest{Repo: b.repo, Remote: b.remote, Branch: b.v.Integration.Branch, ExpectedTip: ev.Base, Head: ev.Head, Form: ev.Form}
	if verified(ev.Form) {
		r.RefreshBase, r.Tree, r.PriorTree = ev.RefreshBase, ev.Tree, ev.PriorTree
		r.DocsOnly = ev.Scope == control.ScopeDocs
	}
	return r
}

// startCreation records a creation from the default branch's commit the
// read verified, before making it; a branch already there is a collision.
func (c *Coordinator) startCreation(b planBranch, got hostops.Branched, local hosts.Host) (bool, error) {
	if got.Code == hostops.BranchPresent {
		return false, c.collision(b, got)
	}
	if got.Default == "" {
		return false, c.hostFailed(b.v.Plan, local.Name, "read", &remote.OutdatedError{Host: local.Name, Op: "plan-branch", Feature: "default branch commit"})
	}
	err := c.Service.RecordBranchCall(b.v.Plan, control.BranchCall{Base: got.Default, Host: local.Name})
	return err == nil, err
}

// createBranch creates the branch at base, which a creation recorded: again
// after an unknown outcome, as the op takes a branch already at its base
// for created. A branch elsewhere is never adopted.
func (c *Coordinator) createBranch(b planBranch, base string, local hosts.Host) (bool, error) {
	call := *b.v.Integration.Call
	req := hostops.PlanBranchRequest{Repo: b.repo, Remote: b.remote, Branch: b.v.Integration.Branch, Base: base}
	got, err := remote.PlanBranch(c.Client(local), req)
	if err != nil {
		return false, c.hostFailed(b.v.Plan, local.Name, "create", err)
	}
	if err := c.answered(b); err != nil {
		return false, err
	}
	if got.Code == hostops.BranchBaseOutside {
		// The default branch was rewritten past the base. A creation that
		// landed before is still the plan's: the op checks the base first.
		req.Base = ""
		if got, err = remote.PlanBranch(c.Client(local), req); err != nil {
			return false, c.hostFailed(b.v.Plan, local.Name, "read", err)
		}
		if got.Code == hostops.BranchPresent && got.Tip == base {
			got.Code = hostops.BranchAlreadyCreated
		}
	}
	switch got.Code {
	case hostops.BranchCreated, hostops.BranchAlreadyCreated:
		return true, c.Service.RecordBranch(b.v.Plan, base, base)
	case hostops.BranchCollision:
		if err := c.collision(b, got); err != nil {
			return false, err
		}
	default:
		// The next pass reads a new base.
		c.log("integration %s: %s is no longer on the default branch", b.v.Plan, base)
	}
	return false, c.Service.AnswerBranchCall(b.v.Plan, call)
}

const collisionKey = "integration-collision/"

// collision tells the operator, once per tip, that the plan's branch name
// is taken on origin: nothing of the plan starts until it is free.
func (c *Coordinator) collision(b planBranch, got hostops.Branched) error {
	in := b.v.Integration
	return c.raise(b.v.Plan, control.Cause{Item: b.v.Plan, Reason: control.StuckBranch, Key: collisionKey + got.Tip}, control.NoticeOf(control.NoticeStuck,
		fmt.Sprintf("%s's integration branch %s is already on origin, at %s, which engine did not create: its tasks are held.", b.v.Plan, in.Branch, got.Tip),
		got.Reason+". Engine never adopts it. Delete that branch on origin, or change the plan to task delivery; the branch is created once the name is free.", ""))
}

// findBranch ends a missing or moved branch's hold once the branch is at
// its recorded tip again, and otherwise keeps it.
func (c *Coordinator) findBranch(b planBranch, got hostops.Branched) (bool, error) {
	in := b.v.Integration
	switch {
	case got.Code == hostops.BranchPresent && got.Tip == in.Tip:
		return true, c.Service.RecordBranch(b.v.Plan, in.Base, in.Tip)
	case got.Code == hostops.BranchMissing:
		return false, c.Service.RecordBranchMissing(b.v.Plan, got.Reason+".")
	}
	return false, c.Service.RecordBranchMoved(b.v.Plan, got.Tip, got.Reason+".")
}

// integrateHead records q's integrate call, then makes it on its task's
// host and records the outcome. A failed call is unknown: the recorded
// call is settled, by a read, before anything else is admitted.
func (c *Coordinator) integrateHead(b planBranch, q reconcile.QueueItem, cfg *hosts.Config) error {
	in, ev := b.v.Integration, q.Request.Evidence
	host, ok := cfg.Hosts[q.Host]
	if !ok {
		why := fmt.Sprintf("its task's host %q is not in hosts.toml", q.Host)
		if err := c.notice(q.Task, "integrate-host/"+q.Host, control.NoticeOf(control.NoticeGeneric, q.Task+" left its plan's integration queue.", why, "")); err != nil {
			return err
		}
		return c.Service.RecordIntegrateRefused(q.Task, q.Request.ID, why)
	}
	if q.Failures >= reconcile.GhFailures {
		return c.failedHead(q)
	}
	call := control.BranchCall{Task: q.Task, Request: q.Request.ID, ExpectedTip: in.Tip, Head: ev.Head, Form: ev.Form, Host: host.Name}
	if err := c.Service.RecordBranchCall(b.v.Plan, call); err != nil {
		return err
	}
	got, err := remote.Integrate(c.Client(host), b.integrationRequest(*ev))
	var refused *hostops.RefusedError
	var outdated *remote.OutdatedError
	var unreachable *remote.UnreachableError
	switch {
	case errors.As(err, &outdated) && verified(ev.Form):
		return c.Service.RecordIntegrateRefused(q.Task, q.Request.ID, outdated.Error()+". Run the full gate if the host cannot be updated")
	case errors.As(err, &outdated), errors.As(err, &refused):
		// The host changed nothing: its setup is the operator's to fix.
		if err := c.hostFailed(b.v.Plan, host.Name, "integrate", err); err != nil {
			return err
		}
		return c.Service.AnswerBranchCall(b.v.Plan, call)
	case errors.As(err, &unreachable):
		return c.hostFailed(b.v.Plan, host.Name, "integrate", err)
	case err != nil:
		if _, err := c.Service.RecordIntegrateFailure(q.Task, q.Request.ID, err.Error()); err != nil {
			return err
		}
		return c.hostFailed(b.v.Plan, host.Name, "integrate", err)
	}
	if err := c.answered(b); err != nil {
		return err
	}
	return c.answerIntegrate(b.v.Plan, call, got)
}

// failedHead ends q's request after its integrate calls failed
// reconcile.GhFailures times with no known outcome, each found, by a read,
// to have left the branch where it was: its executor and the operator are
// told why.
func (c *Coordinator) failedHead(q reconcile.QueueItem) error {
	why := fmt.Sprintf("integrating %s failed %d times on host %s with no known outcome: %s", q.Request.Evidence.Head, q.Failures, q.Host, q.Reason)
	if err := c.notice(q.Task, fmt.Sprintf("integrate-failed/%d", q.Request.ID), control.NoticeOf(control.NoticeGeneric,
		q.Task+" left its plan's integration queue.", why, "Check engine setup and git access on host "+q.Host+".")); err != nil {
		return err
	}
	return c.Service.RecordIntegrateRefused(q.Task, q.Request.ID, why)
}

// answered ends the plan's spell of failed host ops, if one is recorded:
// a host op on its branch replied.
func (c *Coordinator) answered(b planBranch) error {
	if b.v.Integration.FailSince.IsZero() {
		return nil
	}
	return c.Service.ClearBranchFailure(b.v.Plan)
}

// answerIntegrate records what the integrate op replied to call. A tip the
// branch moved to without engine holds the plan, as a missing branch does;
// a reply it cannot read leaves the call to be settled by a read.
func (c *Coordinator) answerIntegrate(plan string, call control.BranchCall, got hostops.Integrated) error {
	var err error
	switch got.Code {
	case hostops.IntegrateDone, hostops.IntegrateAlready:
		return c.Service.RecordIntegrated(call.Task, call.Request, call.ExpectedTip, got.Reason)
	case hostops.IntegrateInvalid:
		return c.Service.RecordIntegrateRefused(call.Task, call.Request, got.Reason)
	case hostops.IntegrateStale:
		err = c.Service.RecordBranchMoved(plan, got.Tip, got.Reason+".")
	case hostops.IntegrateMissing:
		err = c.Service.RecordBranchMissing(plan, got.Reason+".")
	default:
		// An unknown reply is an unknown outcome, counted as a failure.
		why := fmt.Errorf("unreadable reply %q: %s", got.Code, got.Reason)
		if _, err := c.Service.RecordIntegrateFailure(call.Task, call.Request, why.Error()); err != nil {
			return err
		}
		return c.hostFailed(plan, call.Host, "integrate", why)
	}
	if err != nil {
		return err
	}
	return c.Service.AnswerBranchCall(plan, call)
}

// hostFailed handles a failed host op on plan's branch. A refusal, an older
// host's included, changed nothing and is the operator's to fix: they are
// told once per distinct reason. Any other failure is an unknown outcome,
// settled or retried on the next pass; once such failures have lasted
// reconcile.HostWait, the operator is told, once per spell.
func (c *Coordinator) hostFailed(plan, host, op string, err error) error {
	var refused *hostops.RefusedError
	var outdated *remote.OutdatedError
	if !errors.As(err, &refused) && !errors.As(err, &outdated) {
		c.log("integration %s: %s on %s: outcome unknown: %v", plan, op, host, err)
		since, ferr := c.Service.RecordBranchFailure(plan)
		if ferr != nil || c.now().Sub(since) < reconcile.HostWait {
			return errors.Join(ferr, c.keepFound(plan, func(o control.Cause) bool { return strings.HasPrefix(o.Key, "integration-host/") }))
		}
		return c.raise(plan, control.Cause{Item: plan, Reason: control.StuckBlocked, Key: fmt.Sprintf("integration-failing/%d", since.Unix()), Since: since,
			Next: "engine setup --host " + host}, control.NoticeOf(control.NoticeStuck,
			fmt.Sprintf("%s's integration branch ops have failed for %s with no known outcome, so its integrations wait.", plan, reconcile.HostWait),
			fmt.Sprintf("The latest, the %s on host %s: %v", op, host, err), "Check engine setup and git access on host "+host+"."))
	}
	return c.raise(plan, control.Cause{Item: plan, Reason: control.StuckBlocked, Key: "integration-host/" + distinct(err.Error()),
		Next: "engine setup --host " + host}, control.NoticeOf(control.NoticeStuck,
		fmt.Sprintf("Host %s refused the %s of %s's integration branch, so its integrations wait.", host, op, plan), err.Error(), ""))
}

// deliveryKickoff names the task's role and recorded integration base.
func deliveryKickoff(in *control.Integration, acceptance bool) string {
	role := "task"
	if acceptance {
		role = "final acceptance task"
	}
	return fmt.Sprintf(" For plan delivery as the %s (integration branch %s, recorded tip %s), read the engine skill's references/delivery.md before working.",
		role, in.Branch, in.Tip)
}
