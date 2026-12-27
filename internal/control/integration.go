package control

import (
	"fmt"
	"strings"
	"time"
)

// The updates of a plan's integration queue. A worker writes the request;
// the coordinator writes the others, each of which wakes the task's
// executor.
const (
	KindIntegrateRequest   = "integrate-request"
	KindIntegrated         = "integrated"
	KindIntegrateTurn      = "integrate-turn"
	KindIntegrateRefused   = "integrate-refused"
	KindIntegrateWithdrawn = "integrate-withdrawn"
)

// Integration candidate forms: one task commit, or a merge of the default
// branch.
const (
	FormTask = "task"
	FormSync = "sync"
	// FormRefresh and FormEdit are the stored forms of a sync and of the
	// acceptance task's own candidate that ran less than the full gate: the
	// host verifies more of them.
	FormRefresh = "acceptance-refresh"
	FormEdit    = "acceptance-edit"
)

// Gate scopes, narrowest first. A documentation-only candidate changes only
// Markdown and ran the repository's static checks, no test command.
const (
	ScopeDocs    = "docs"
	ScopeFocused = "focused"
	ScopeFull    = "full"
)

// Evidence sources: what a worker attests, or what engine read on a host.
const (
	EvidenceWorker  = "worker"
	EvidenceMachine = "machine"
)

// Evidence is one record of what admitted a candidate: a worker's
// attestation of its gate and review, or what engine verified on a host.
// It is stored on its update and never rewritten: a head gated again gets
// another record.
type Evidence struct {
	// Source is EvidenceWorker or EvidenceMachine; the server sets it.
	Source string `json:"source"`
	// Base is the plan tip the candidate was built on, Head the candidate
	// and Tree the tree its gate tested.
	Base string `json:"base,omitempty"`
	Head string `json:"head"`
	Tree string `json:"tree,omitempty"`
	// RefreshBase is the default-branch parent of a sync that ran less than
	// the full gate.
	RefreshBase string `json:"refresh_base,omitempty"`
	// PriorTree is the tree tested on Base (gateChain.proof), set by Engine.
	PriorTree string `json:"prior_tree,omitempty"`
	// Form is FormTask, FormSync, FormRefresh or FormEdit; empty is FormTask.
	Form string `json:"form,omitempty"`
	// Scope is the gate's: ScopeDocs, ScopeFocused or ScopeFull.
	Scope string `json:"scope,omitempty"`
	// Runs are the commands the gate ran and their results.
	Runs    []GateRun `json:"runs,omitempty"`
	Verdict string    `json:"verdict,omitempty"`
	Text    string    `json:"text,omitempty"`
	// Started and Ended bound the gate's run.
	Started time.Time `json:"started,omitzero"`
	Ended   time.Time `json:"ended,omitzero"`
}

func (ev Evidence) sync() bool { return ev.Form == FormSync || ev.Form == FormRefresh }

// GateRun is one gate command and its result: RunPassed or RunFailed.
type GateRun struct {
	Command string `json:"command"`
	Result  string `json:"result"`
}

// The results of a gate command.
const (
	RunPassed = "passed"
	RunFailed = "failed"
)

// TaskIntegration is an integrated task's record: the commit it put on its
// plan's integration branch, the tip it was built on, and the request whose
// evidence admitted it.
type TaskIntegration struct {
	Commit  string `json:"commit"`
	Base    string `json:"base"`
	Request int    `json:"request"`
}

// integrateRequest records a worker's request to integrate its own task's
// reviewed commit into its plan's integration branch, and puts the task in
// its plan's integration queue. An unchanged repeat returns the request it
// repeats.
func (s Service) integrateRequest(tx *Tx, a Actor, r Request) (Response, error) {
	item, ok := tx.Item(r.ID)
	if a.Role != "worker" || !ok || item.Kind != "task" || item.Attempt != a.Attempt {
		return Response{}, problem(403, "only the task's execution can request its integration")
	}
	plan := Root(tx, item)
	if EffectiveDelivery(plan) != DeliveryPlan {
		return Response{}, problem(409, "%s is in task delivery: request a merge with merge-ready", plan.ID)
	}
	ev, err := validEvidence(r.Evidence)
	if err != nil {
		return Response{}, err
	}
	ev.PriorTree = ""
	result := strings.TrimSpace(r.Result)
	if ev.Form == FormEdit {
		ev.Form = FormTask // the server decides (allowStep)
	}
	if err := integrable(tx, item, plan, &ev); err != nil {
		return Response{}, err
	}
	e, queued := tx.QueueEntry(item.ID)
	if queued && e.Plan == "" && !finalEntry(tx, item, e) {
		return Response{}, problem(409, "%s is in its repository's merge queue", item.ID)
	}
	if prior := tx.update(e.Request); queued && e.Plan != "" && e.Phase != QueueRefresh && prior.Evidence != nil && fingerprint(*prior.Evidence) == fingerprint(ev) && prior.Result == result {
		return Response{Updates: []Update{prior}, Queue: []QueueEntry{e}}, nil
	}
	text := fmt.Sprintf("Ready to integrate %s on %s (%s gate); review %s.", ev.Head, ev.Base, ev.Scope, ev.Verdict)
	if voidFinal(tx, item) {
		// The integration moves the tip the final request names, which
		// leaves the merge queue.
		text += " The final request on the old tip is void."
		e, queued = tx.QueueEntry(item.ID)
	}
	if !ev.sync() {
		finishReplay(tx, &item)
	}
	tx.dropCauses(deliveryPrefix + item.ID)
	u := tx.AppendUpdate(a, Request{ID: item.ID}, KindIntegrateRequest, text, s.now())
	u.Evidence, u.Result = &ev, result
	tx.PutUpdate(u)
	if !queued || e.Phase == QueueRefresh {
		e = QueueEntry{Task: item.ID, Repo: item.Repo, Plan: plan.ID, Seq: u.ID, Phase: QueueWaiting}
	}
	e.Request, e.Head, e.CheckedAt, e.WaitSince, e.Reason = u.ID, ev.Head, time.Time{}, time.Time{}, ""
	e.Failures, e.FailSince = 0, time.Time{}
	tx.PutQueueEntry(e)
	return Response{Updates: []Update{u}, Queue: []QueueEntry{e}}, nil
}

// validEvidence is a worker's evidence, whole and passing, as the server
// stores it.
func validEvidence(in *Evidence) (Evidence, error) {
	if in == nil {
		return Evidence{}, problem(400, "an integration request needs its evidence: base, head, tree, scope, runs, verdict and text")
	}
	ev := *in
	ev.Source, ev.Text, ev.Form = EvidenceWorker, strings.TrimSpace(ev.Text), cmpForm(ev.Form)
	if ev.Form == FormSync && ev.RefreshBase != "" {
		ev.Form = FormRefresh
	}
	switch {
	case !headRe.MatchString(ev.Base) || !headRe.MatchString(ev.Head) || !headRe.MatchString(ev.Tree):
		return ev, problem(400, "base, head and tree must be full 40-character object names")
	case ev.Head == ev.Base:
		return ev, problem(400, "the head is its base: there is nothing to integrate")
	case ev.Form != FormTask && ev.Form != FormEdit && !ev.sync():
		return ev, problem(400, "form is %s or %s", FormTask, FormSync)
	case ev.Scope != ScopeDocs && ev.Scope != ScopeFocused && ev.Scope != ScopeFull:
		return ev, problem(400, "scope is %s, %s or %s", ScopeDocs, ScopeFocused, ScopeFull)
	case ev.Form == FormRefresh && (ev.Scope == ScopeFull || !headRe.MatchString(ev.RefreshBase)):
		return ev, problem(400, "refresh-base is a full default-branch commit, for a sync that ran less than the full gate")
	case !ev.sync() && ev.RefreshBase != "":
		return ev, problem(400, "refresh-base is only for a sync")
	case ev.Text == "":
		return ev, problem(400, "an integration request needs its evidence text")
	case ev.Started.IsZero() || ev.Ended.Before(ev.Started):
		return ev, problem(400, "the gate's start and end are required, its end no earlier than its start")
	case len(ev.Runs) == 0:
		return ev, problem(400, "an integration request needs the gate commands it ran")
	case ev.Verdict != "APPROVED":
		return ev, problem(409, "integration needs the fresh reviewer's APPROVED verdict")
	}
	for _, run := range ev.Runs {
		switch {
		case strings.TrimSpace(run.Command) == "" || run.Result == "":
			return ev, problem(400, "each gate run needs its command and result")
		case run.Result == RunFailed:
			return ev, problem(409, "gate command %q failed: a failed result is never admitted", run.Command)
		case run.Result != RunPassed:
			return ev, problem(400, "a gate run's result is %s or %s", RunPassed, RunFailed)
		}
	}
	return ev, nil
}

func cmpForm(form string) string {
	if form == "" {
		return FormTask
	}
	return form
}

// integrable refuses ev for item when the task, its plan or the scope does
// not allow it.
func integrable(tx *Tx, item, plan Item, ev *Evidence) error {
	switch {
	case item.State != "in-review":
		return problem(409, "an integration request needs the task in-review, not %s", item.State)
	case OwnQuestion(tx, item.ID) > 0:
		return problem(409, "operator question is unresolved")
	case plan.State != "planned" || !plan.Coordinating:
		return problem(409, "%s is not planned and running", plan.ID)
	case plan.Integration == nil || plan.Integration.Tip == "":
		return problem(409, "%s's integration branch has no recorded tip yet", plan.ID)
	case ev.Base != plan.Integration.Tip:
		return problem(409, "the base is not %s's integration tip %s: rebuild on it", plan.ID, plan.Integration.Tip)
	}
	// A plan with no single final task still takes its other tasks' work.
	acceptance, _ := planAcceptance(tx, plan)
	own := item.ID == acceptance
	switch {
	case ev.Scope == ScopeFull && ev.sync() && !own:
		if plan.Gates == nil || !ranGate(*ev, plan.Gates.Full) {
			return problem(409, "%s's sync needs %s's registered full command among its passed runs", item.ID, plan.ID)
		}
	case ev.Scope == ScopeFull:
	case own:
		return acceptanceChain(plan, item.ID).allowStep(tx, item.ID, ev)
	case ev.sync():
		return planChain(tx, plan).allowStep(tx, item.ID, ev)
	case ev.Scope != RequiredScope(plan, false):
		return problem(409, "%s's candidate needs the %s gate, not the %s one", item.ID, RequiredScope(plan, false), ev.Scope)
	}
	return nil
}

// RequiredScope is the gate a task's own candidate needs with no recorded
// full pass. After one, the acceptance task's candidate, and any clean sync,
// can run less (gateChain.allowStep).
func RequiredScope(plan Item, acceptance bool) string {
	if acceptance || plan.Gates == nil || plan.Gates.Focused == "" {
		return ScopeFull
	}
	return ScopeFocused
}

// EvidenceOf is every evidence record of task's head, oldest first.
func EvidenceOf(tx *Tx, task, head string) []Evidence {
	var out []Evidence
	for u := range tx.UpdatesAfter(0, task) {
		if u.Evidence != nil && u.Evidence.Head == head {
			out = append(out, *u.Evidence)
		}
	}
	return out
}
