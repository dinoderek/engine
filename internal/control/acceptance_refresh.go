package control

import "slices"

// gateChain reads the gate evidence that lets a plan's candidate run less
// than the full gate: a recorded full pass, and since then only integrated
// steps, each naming the tested head it was built on.
type gateChain struct {
	plan Item
	// tasks are those whose evidence counts.
	tasks []string
}

// acceptanceChain is the chain of plan's acceptance task: its evidence alone
// says the plan was accepted.
func acceptanceChain(plan Item, task string) gateChain {
	return gateChain{plan: plan, tasks: []string{task}}
}

// planChain is the chain another task's sync builds on: the full passes and
// host-verified steps of every task. A task's own focused candidate is
// neither, so it breaks the chain.
func planChain(tx *Tx, plan Item) gateChain {
	c := gateChain{plan: plan}
	for _, t := range tx.ItemsOfPlan(plan.ID) {
		if t.Kind == "task" {
			c.tasks = append(c.tasks, t.ID)
		}
	}
	return c
}

// narrows reports whether the plan's contract lets a step run less than the
// full command.
func (c gateChain) narrows() bool {
	gates := c.plan.Gates
	return gates != nil && !gates.FullRefresh && gates.Focused != ""
}

// allowStep admits ev, whose gate is narrower than the full one, when its
// base has a proof, and gives it the form its host verifies.
func (c gateChain) allowStep(tx *Tx, task string, ev *Evidence) error {
	switch {
	case !c.narrows():
		return problem(409, "%s needs the full gate, not the %s one: %s's gate contract asks for it", task, ev.Scope, c.plan.ID)
	case ev.Form == FormSync:
		return problem(409, "%s's sync needs the full gate, or --refresh-base with the default-branch commit Git merged cleanly", task)
	case ev.Scope == ScopeFocused && !ranGate(*ev, c.plan.Gates.Focused):
		return problem(409, "%s needs the registered focused command among its passed runs", task)
	}
	if ev.sync() {
		if err := checkTurn(tx, task, *ev); err != nil {
			return err
		}
	}
	previous, _ := c.proof(tx, ev.Base)
	if previous == nil || ev.Started.Before(previous.Ended) {
		return problem(409, "%s needs the full gate: no earlier full pass is recorded that leads to %s", task, ev.Base)
	}
	ev.PriorTree = previous.Tree
	if ev.Form == FormTask {
		ev.Form = FormEdit
	}
	return nil
}

// checkTurn refuses a sync on less than the full gate that the queue's last
// answer to task, with no sync integrated since, does not allow: it asked
// for the full command, or judged another default-branch commit.
func checkTurn(tx *Tx, task string, ev Evidence) error {
	turn := openTurn(tx, task)
	switch {
	case turn == nil:
		return nil
	case turn.Scope == ScopeFull:
		return problem(409, "%s's sync needs the full gate, as its merge turn says", task)
	case turn.Base != ev.RefreshBase:
		return problem(409, "%s's sync needs --refresh-base %s, the commit its merge turn judged, or the full gate", task, turn.Base)
	}
	return nil
}

// openTurn is what the merge turn that no integrated sync has answered yet
// asks task to test, or nil.
func openTurn(tx *Tx, task string) *MergeRefresh {
	for u := range tx.UpdatesAboutNewestFirst(task) {
		if u.Item == task && u.Kind == planMoved {
			break
		}
		if u.Item != task {
			continue
		}
		switch u.Kind {
		case MergeTurn:
			return u.Refresh
		case KindIntegrated:
			if req := tx.update(u.ReplyTo); req.Evidence != nil && req.Evidence.sync() {
				return nil
			}
		}
	}
	return nil
}

// proof is head's newest passing evidence, once its chain is read back to a
// full pass, and the default-branch commit the chain's newest focused sync
// took in, empty when it has none. A chain that breaks off proves nothing.
func (c gateChain) proof(tx *Tx, head string) (first *Evidence, main string) {
	for seen := map[string]bool{}; !seen[head]; {
		seen[head] = true
		ev := c.gateOn(tx, head, "")
		if ev == nil {
			break
		}
		if first == nil {
			first = ev
		}
		if main == "" {
			main = ev.RefreshBase
		}
		if ev.Scope == ScopeFull {
			return first, main
		}
		head = ev.Base
	}
	return nil, ""
}

// matchStep is the integrated step a final request's evidence ev repeats.
// Its base must be the default-branch commit the chain last took in; where
// the chain names none, a strict merge checks the base against the head.
func (c gateChain) matchStep(tx *Tx, ev Evidence) (*Evidence, error) {
	none := problem(409, "a plan's final request needs the full gate, or the evidence this head was integrated on, on an unbroken chain to a full pass")
	if !c.narrows() {
		return nil, none
	}
	step := c.gateOn(tx, ev.Head, ev.Scope)
	if step == nil || step.Tree != ev.Tree || !step.Started.Equal(ev.Started) || !step.Ended.Equal(ev.Ended) || !slices.Equal(step.Runs, ev.Runs) {
		return nil, none
	}
	previous, main := c.proof(tx, step.Base)
	if step.RefreshBase != "" {
		main = step.RefreshBase
	}
	switch {
	case previous == nil:
		return nil, none
	case main != "" && main != ev.Base:
		return nil, problem(409, "a plan's final request on less than the full gate needs --base %s, the default-branch commit its last sync took in", main)
	}
	return step, nil
}

// gateOn is the newest passing evidence for this exact head, at scope unless
// it is empty. A recorded failure on the head since then voids it.
func (c gateChain) gateOn(tx *Tx, head, scope string) *Evidence {
	var found *Evidence
	for _, task := range c.tasks {
		ev, failed := c.gateOf(tx, task, head, scope)
		if failed {
			return nil
		}
		if found == nil {
			found = ev
		}
	}
	return found
}

// gateOf is gateOn for one task's evidence, and whether its newest is a
// failure.
func (c gateChain) gateOf(tx *Tx, task, head, scope string) (found *Evidence, failed bool) {
	landed := make(map[int]string)
	for u := range tx.UpdatesAboutNewestFirst(task) {
		if u.Item == task && u.Kind == planMoved {
			break
		}
		ev := u.Evidence
		if u.Item != task || ev == nil || ev.Head != head {
			continue
		}
		if u.Kind == KindIntegrated && ev.Source == EvidenceMachine {
			landed[u.ReplyTo] = ev.RefreshBase
		}
		if u.Kind == KindFinalReleased && slices.ContainsFunc(ev.Runs, func(run GateRun) bool { return run.Result == RunFailed }) {
			return nil, true
		}
		if attests(u, landed) && (scope == "" || ev.Scope == scope) && c.passed(ev) {
			return ev, false
		}
	}
	return nil, false
}

// attests reports whether u's evidence can prove its head: an integration
// request's once it landed through the coordinator's host check, and a final
// request's or release's when it is of the full gate.
func attests(u Update, landed map[int]string) bool {
	switch u.Kind {
	case KindIntegrateRequest:
		refreshBase, ok := landed[u.ID]
		return ok && refreshBase == u.Evidence.RefreshBase
	case KindFinalReleased, "merge-request":
		return u.Evidence.Scope == ScopeFull
	}
	return false
}

// passed reports whether ev is a worker's passing gate of its scope.
func (c gateChain) passed(ev *Evidence) bool {
	if ev.Source != EvidenceWorker {
		return false
	}
	if _, err := validEvidence(ev); err != nil {
		return false
	}
	verified := ev.Form == FormRefresh || ev.Form == FormEdit
	switch ev.Scope {
	case ScopeFull:
		return ranGate(*ev, c.plan.Gates.Full)
	case ScopeFocused:
		return verified && ranGate(*ev, c.plan.Gates.Focused)
	}
	return verified
}

func ranGate(ev Evidence, command string) bool {
	return slices.Contains(ev.Runs, GateRun{Command: command, Result: RunPassed})
}
