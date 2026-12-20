package control

import "slices"

// acceptanceGate reads gate evidence for an acceptance task and its plan.
type acceptanceGate struct {
	item, plan Item
}

func (a acceptanceGate) allowsFocused() bool {
	gates := a.plan.Gates
	return gates != nil && !gates.FullRefresh && gates.Focused != ""
}

func allowAcceptanceRefresh(tx *Tx, item, plan Item, ev *Evidence) error {
	a := acceptanceGate{item: item, plan: plan}
	if !a.allowsFocused() || ev.RefreshBase == "" {
		return problem(409, "%s needs the full gate unless this is an eligible focused acceptance sync", item.ID)
	}
	if !ranGate(*ev, plan.Gates.Focused) {
		return problem(409, "%s's acceptance sync needs the registered focused gate", item.ID)
	}
	previous := a.gateOn(tx, ev.Base, "")
	if previous == nil || ev.Started.Before(previous.Ended) {
		return problem(409, "%s needs a recorded passing acceptance gate on %s before using a focused sync", item.ID, ev.Base)
	}
	ev.PriorTree = previous.Tree
	return nil
}

func (a acceptanceGate) matchRefresh(tx *Tx, ev Evidence) *Evidence {
	if !a.allowsFocused() {
		return nil
	}
	sync := a.gateOn(tx, ev.Head, ScopeFocused)
	if sync != nil && sync.RefreshBase == ev.Base && sync.Tree == ev.Tree &&
		sync.Started.Equal(ev.Started) && sync.Ended.Equal(ev.Ended) && slices.Equal(sync.Runs, ev.Runs) {
		return sync
	}
	return nil
}

// gateOn finds passing acceptance evidence for this exact head. A focused
// proof must have landed through the coordinator's sync check. Each focused
// sync must in turn name the validated tip it was built on.
func (a acceptanceGate) gateOn(tx *Tx, head, scope string) *Evidence {
	landed := make(map[int]string)
	for u := range tx.UpdatesAboutNewestFirst(a.item.ID) {
		ev := u.Evidence
		if u.Item != a.item.ID || ev == nil || ev.Head != head {
			continue
		}
		switch u.Kind {
		case KindIntegrated:
			if ev.Source == EvidenceMachine {
				landed[u.ReplyTo] = ev.RefreshBase
			}
			continue
		case KindIntegrateRequest:
			refreshBase, ok := landed[u.ID]
			if !ok || refreshBase != ev.RefreshBase {
				continue
			}
		case KindFinalReleased:
			if slices.ContainsFunc(ev.Runs, func(run GateRun) bool { return run.Result == RunFailed }) {
				return nil
			}
			if ev.Scope != ScopeFull {
				continue
			}
		case "merge-request":
			if ev.Scope != ScopeFull {
				continue
			}
		default:
			continue
		}
		if a.passingProof(ev, head, scope) {
			return ev
		}
	}
	return nil
}

func (a acceptanceGate) passingProof(ev *Evidence, head, scope string) bool {
	if ev == nil || ev.Source != EvidenceWorker || ev.Head != head || scope != "" && ev.Scope != scope {
		return false
	}
	if _, err := validEvidence(ev); err != nil {
		return false
	}
	if ev.Scope == ScopeFull {
		return ranGate(*ev, a.plan.Gates.Full)
	}
	return ev.Form == FormRefresh && ranGate(*ev, a.plan.Gates.Focused)
}

func ranGate(ev Evidence, command string) bool {
	return slices.Contains(ev.Runs, GateRun{Command: command, Result: RunPassed})
}
