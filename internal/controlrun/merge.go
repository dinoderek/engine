package controlrun

import (
	"errors"
	"fmt"
	"slices"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/reconcile"
	"github.com/dinoderek/engine/internal/remote"
)

// queues runs every repository's merge queue, before any plan's pass, so a
// merged task is done for the rest of the pass. Each repository's steps are
// applied until none is left, then its host calls are made. A merge runs on
// the task's host with that host's gh, as code: no agent's permission
// classifier judges it.
func (c *Coordinator) queues(cfg *hosts.Config) error {
	var repos []string
	err := read(c.Service.Store, func(tx *control.Tx) error { repos = tx.QueuedRepos(); return nil })
	if err != nil {
		return err
	}
	for _, repo := range repos {
		if err := c.queue(repo, cfg); err != nil {
			c.log("merge queue %s: %v", repo, err)
		}
	}
	return nil
}

// queue settles repo's queue's steps, then makes the head's host call. Each
// step can at most promote one head, unhead one entry or end one, so the
// loop ends within two rounds per entry.
func (c *Coordinator) queue(repo string, cfg *hosts.Config) error {
	for range 2*c.queued(repo) + 2 {
		v, err := c.queueView(repo)
		if err != nil {
			return err
		}
		acts := reconcile.DecideQueue(v)
		stepped, err := c.steps(acts)
		if err != nil {
			return err
		}
		if stepped {
			continue
		}
		for _, a := range acts {
			if err := c.call(repo, a, cfg); err != nil {
				c.log("merge %s: %v", a.Item, err)
			}
		}
		return nil
	}
	return nil
}

// queued is how many entries repo's merge queue holds, 0 when the store
// cannot be read.
func (c *Coordinator) queued(repo string) (n int) {
	_ = read(c.Service.Store, func(tx *control.Tx) error { n = len(tx.QueueOf(repo)); return nil })
	return n
}

// steps applies the queue steps among acts, and reports whether any did.
func (c *Coordinator) steps(acts []reconcile.Action) (bool, error) {
	stepped := false
	for _, a := range acts {
		if a.Kind != reconcile.QueueStep {
			continue
		}
		applied, err := c.Service.QueueStep(*a.Step)
		if err != nil {
			return stepped, err
		}
		stepped = stepped || applied
	}
	return stepped, nil
}

// call makes one host call of the queue, as reconcile decides on a reread
// just before it, so a question asked, a request made or a task withdrawn
// since the pass began holds or changes it. The reply is answered on what
// the server holds after the call.
func (c *Coordinator) call(repo string, a reconcile.Action, cfg *hosts.Config) error {
	v, err := c.queueView(repo)
	if err != nil {
		return err
	}
	fresh := reconcile.DecideQueue(v)
	at := slices.IndexFunc(fresh, func(b reconcile.Action) bool {
		return b.Kind == reconcile.Merge && b.Entry == a.Entry
	})
	if at < 0 {
		return nil
	}
	a = fresh[at]
	if refused, err := c.unchecked(a); refused || err != nil {
		return err
	}
	behind, ok, err := c.reserveBehind(v.Repository, &a)
	if !ok || err != nil {
		return err
	}
	release, err := c.Service.BeginMerge(a.Entry, behind != nil && behind.Readback != nil)
	if err != nil || release == nil {
		return err
	}
	defer release()
	p := c.probe(v.Repository.Slug, a, cfg, behind)
	if a.Bind != nil && noMerge(behind, p) {
		// Nothing is left to read back, and the permission must not claim a
		// merge made elsewhere.
		if err := c.Service.SettleFinal(a.Entry); err != nil {
			return err
		}
		a.Entry.PendingRule, a.Entry.PendingApproval = 0, 0
	}
	if v, err = c.queueView(repo); err != nil {
		return err
	}
	i := slices.IndexFunc(v.Entries, func(q reconcile.QueueItem) bool { return q.Task == a.Item })
	if i < 0 || v.Entries[i].QueueEntry != a.Entry {
		return c.raced(a, p)
	}
	if p.Reply.Code == hostops.CodeMerged {
		c.log("merged %s for %s: %s", a.Entry.PR, a.Item, p.Reply.Reason)
	}
	acts := reconcile.Answer(c.now(), v.Entries[i], p)
	if _, err = c.steps(acts); err != nil {
		return err
	}
	if a.Bind != nil {
		if err = write(c.Service.Store, func(tx *control.Tx) error {
			tx.QueueCI(a.Entry, p.Reply.RunningCI && p.Reply.Code == hostops.CodePendingChecks, c.now())
			return tx.Err()
		}); err != nil {
			return err
		}
	}
	return c.finals(acts)
}

// noMerge reports whether p shows that no call sent with behind merged the
// PR: the host said how the PR stands, or this call, the first with its
// permission, was refused or never made. A refused readback says nothing of
// the call it asks about.
func noMerge(behind *hostops.MergeBehind, p reconcile.Probe) bool {
	if p.Reply.Code != "" {
		return p.Reply.Code != hostops.CodeMerged
	}
	return (p.Refused || p.Missing) && behind != nil && behind.Readback == nil
}

// raced records a merge that landed while its entry changed during the
// call: a request, rework or withdrawal raced it. A plan's final PR is
// recorded as its delivery, verified as any other.
func (c *Coordinator) raced(a reconcile.Action, p reconcile.Probe) error {
	switch {
	case a.Bind != nil && p.Reply.Code == hostops.CodeMerged:
		return c.Service.RecordDelivered(a.Item, a.Entry.Request, p.Reply.Head, p.Reply.Commit, reconcile.Behind(a.Entry.Head, p.Reply))
	case a.Bind != nil && p.Reply.Code == hostops.CodeMergedOutside:
		return c.Service.RecordMergedOutside(a.Item, a.Entry.Request, p.Reply.Reason)
	case p.Reply.Code == hostops.CodeMerged:
		return c.Service.RecordMerged(a.Item, a.Entry.PR, "Merged "+a.Entry.PR+": "+p.Reply.Reason, a.Entry.Request, reconcile.Behind(a.Entry.Head, p.Reply))
	}
	return nil
}

// probe makes the host call: a failure or an unreachable host is what the
// queue reads, never an error of its own.
func (c *Coordinator) probe(slug string, a reconcile.Action, cfg *hosts.Config, behind *hostops.MergeBehind) reconcile.Probe {
	host, ok := cfg.Hosts[a.Host]
	if !ok {
		return reconcile.Probe{Missing: true}
	}
	method := "squash"
	if a.Request.Merge != nil {
		method = a.Request.Merge.Method
	}
	r := hostops.MergeRequest{Repo: slug, PR: control.PRNumber(a.Entry.PR), Head: a.Entry.Head, Method: method, Plan: a.Bind}
	r.Behind = behind
	got, err := remote.ControlMerge(c.Client(host), r)
	var unreachable *remote.UnreachableError
	switch {
	case errors.As(err, &unreachable):
		return reconcile.Probe{Unreachable: true}
	case err != nil:
		var outdated *remote.OutdatedError
		var refused *hostops.RefusedError
		return reconcile.Probe{Err: err.Error(), Refused: errors.As(err, &outdated) || errors.As(err, &refused)}
	case a.Bind != nil && got.Code == hostops.CodeMerged && (got.Head != a.Entry.Head || got.Commit == ""):
		// Only a landed merge commit delivers a plan: a host that does not
		// verify one is an unknown outcome, read back on the next call.
		return reconcile.Probe{Err: fmt.Sprintf("host %s reported the plan's PR merged without verifying its landed merge commit; run: engine setup --host %s", host.Name, host.Name)}
	}
	return reconcile.Probe{Reply: got}
}

// queueView is repo's merge queue with the records it is decided on.
func (c *Coordinator) queueView(repo string) (reconcile.QueueView, error) {
	v := reconcile.QueueView{Now: c.now()}
	err := read(c.Service.Store, func(tx *control.Tx) error {
		r, _ := tx.Item(repo)
		v.Repository = r
		turns := tx.FinalByHost(r)
		v.Final = reservedHosts(turns)
		for _, e := range tx.QueueOf(repo) {
			item, _ := tx.Item(e.Task)
			at, _ := tx.Attempt(item.Attempt)
			q := reconcile.QueueItem{QueueEntry: e, State: item.State, Question: control.OwnQuestion(tx, item.ID),
				Deferred: at.State == "running" && at.DeferredRefresh == e.Request, Stopped: !coordinating(tx, item), Dropping: dropping(tx, item), Host: at.Host,
				Recovers: c.queueRecovers(tx, item), Approval: control.StandingApproval(tx, item, e.PR, e.Head, v.Now)}
			if e.Phase == control.QueueCheck {
				q.RefreshWindow = tx.RefreshWindow(item.ID)
			}
			if u, ok := control.PendingMerge(tx, item.ID); ok {
				q.Request = u
			}
			scoped := r.BehindMode == "relaxed" && r.BehindRule.Scopes()
			if scoped {
				q.Gates = r.Gates
			}
			if plan := control.Root(tx, item); control.EffectiveDelivery(plan) == control.DeliveryPlan {
				// Only the request standing on the turn its task holds is
				// a final request the queue merges, and only bound.
				q.Bind = bindFinal(plan, turns[at.Host].Holder, e, q.Request.Evidence)
				q.Unbound = q.Bind == nil
				if scoped {
					q.Gates = plan.Gates
				}
				// A final request is refused at its bounds, as its turn,
				// held meanwhile, pauses other merges there.
				q.Recovers = nil
			}
			v.Entries = append(v.Entries, q)
		}
		return nil
	})
	return v, err
}

// dropping reports whether a drop of task, or of its plan, waits to apply. No
// queue calls a host for it: the call could land what was dropped.
func dropping(tx *control.Tx, task control.Item) bool {
	return task.PlanMove != nil || task.Dropped != nil || control.Root(tx, task).Dropped != nil
}

// bindFinal is the host's binding of plan's final PR for e, while e is the
// final request standing on holder's turn: the plan's branch, its recorded
// tip and its gate contract's checks.
func bindFinal(plan control.Item, holder *control.FinalTurn, e control.QueueEntry, ev *control.Evidence) *hostops.PlanMerge {
	if holder == nil || holder.Task != e.Task || holder.Request != e.Request || plan.Integration == nil {
		return nil
	}
	b := &hostops.PlanMerge{Branch: plan.Integration.Branch, Tip: plan.Integration.Tip}
	if ev != nil && ev.Scope != control.ScopeFull {
		b.Base, b.Tree = ev.Base, ev.Tree
	}
	if plan.Gates != nil {
		b.Checks = slices.Clone(plan.Gates.Checks)
	}
	return b
}

// reserveBehind saves the authority before the host can act. An unanswered
// call first gets a read-only probe. If the PR is still open, the next pass
// starts afresh with the current policy and approval. A plan's rebase
// delivery gets none: its landed commit cannot show the base it landed on.
// Nor does a map that says nothing of refreshes cover a plan's final PR.
func (c *Coordinator) reserveBehind(repo control.Item, a *reconcile.Action) (*hostops.MergeBehind, bool, error) {
	e := a.Entry
	if a.Bind != nil && a.Request.Merge != nil && a.Request.Merge.Method == "rebase" {
		return nil, true, nil
	}
	if e.PendingRule != 0 || e.PendingApproval != 0 {
		return &hostops.MergeBehind{Readback: &hostops.LandedBehind{Rule: e.PendingRule, Approval: e.PendingApproval}}, true, nil
	}
	var behind hostops.MergeBehind
	switch rule := repo.BehindRule; {
	case a.Approval > 0:
		behind.Approval = a.Approval
		e.PendingApproval = a.Approval
	case repo.BehindMode == "relaxed" && rule != nil && repo.Gates != nil && (a.Bind == nil || rule.Scopes()):
		behind.Rule = &hostops.MergeRule{Version: rule.Version, Paths: rule.Paths, Leaf: rule.Leaf,
			Shareable: rule.Shareable, Exclusive: rule.Exclusive, Full: rule.Full, Checks: repo.Gates.Checks,
			Unlisted: rule.Unlisted, CommitLimit: rule.CommitLimit}
		e.PendingRule = rule.Version
	default:
		return nil, true, nil
	}
	ok, err := c.Service.QueueStep(control.QueueStep{From: a.Entry, To: &e, RepoVersion: repo.Version})
	a.Entry = e
	return &behind, ok, err
}

func reservedHosts(turns map[string]control.Finalisation) map[string]string {
	held := map[string]string{}
	for host, f := range turns {
		if h := f.Holder; h != nil && !h.Kept {
			held[host] = h.Task
		}
	}
	return held
}
