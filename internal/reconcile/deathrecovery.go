package reconcile

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/recovery"
)

// The death class's incident causes: how a session died, as its ended
// attempt records it. Outside legacy, recovery chooses what follows each
// in place of the dispatch that otherwise follows at once.
const (
	// CauseEarlyDeath is a session that died before claiming its task, the
	// first time, or a planner that died without writing a task.
	CauseEarlyDeath = "early-death"
	// CauseCrash is a session that died after claiming its task, short of
	// control.DeathCap in a row.
	CauseCrash = "crash"
	// CauseOOM is either of those killed by the kernel's OOM killer.
	CauseOOM = "oom"
	// CauseUpgrade is a session that died while engine upgrade ran.
	CauseUpgrade = "upgrade"
	// CauseHostLoss is a host-wide loss: one incident per host and loss,
	// for every session lost there.
	CauseHostLoss = "host-loss"
)

// Advised is the action of the release advise makes once a round ended
// that proposed no action of its own: a wait, probe or escalation.
const Advised = "advised"

// correlateWithin is how close in time another death on the same host is
// told to the diagnosis as a related event.
const correlateWithin = 10 * time.Minute

// DeathTrigger is the death class's detection: an item whose current
// attempt ended in a death that legacy dispatches again at once, until
// recovery releases that dispatch (Item.Revival). A death that failed its
// task or stopped its plan's coordination is the cap's, never recovery's.
type DeathTrigger struct{}

// Class is death.
func (DeathTrigger) Class() recovery.Class { return recovery.Death }

// Observe is every death in v not yet followed by a dispatch: one
// incident per dead item, and one per host-wide loss for every item it
// ended. A death stays observed once recovery released its dispatch, so
// its incident stays open until the dispatch happens, but only an
// unreleased one is held.
func (DeathTrigger) Observe(v View) []Observation {
	var out []Observation
	type loss struct{ host, gen string }
	lost := map[loss][]Item{}
	var losses []loss
	for _, t := range v.items() {
		if !v.undispatched(t) {
			continue
		}
		if !t.Current.HostLost {
			out = append(out, v.deathObservation(t))
			continue
		}
		l := loss{t.Current.Host, LossGeneration(t.Current.LostAt)}
		if _, ok := lost[l]; !ok {
			losses = append(losses, l)
		}
		lost[l] = append(lost[l], t)
	}
	for _, l := range losses {
		out = append(out, v.lossObservation(l.host, l.gen, lost[l]))
	}
	return out
}

// awaitsRevival reports whether t's death waits on recovery: undispatched
// and not yet released.
func (v View) awaitsRevival(t Item) bool { return t.Revival.Action == "" && v.undispatched(t) }

// undispatched reports whether t's current attempt ended in a death its
// next dispatch follows: a task's that legacy dispatches again (Vanished),
// or a planner's that wrote no task, on its plan still approved; at no
// usage limit (the limit class's), not held and not settled.
// Only a crash, an early death, a host-wide loss or an upgrade death is
// one: a session that ended vanished as coordination stopped is not.
func (v View) undispatched(t Item) bool {
	at := t.Current
	switch {
	case at.State != "ended" || at.Limited || t.Held || t.Settled:
		return false
	case !Died(at) || control.StoppedDuring(v.Root.Item, at):
		return false
	case t.Kind == "plan":
		return t.ID == v.Root.ID && t.State == "approved" && len(v.Tasks) == 0 && at.Reason == control.EndEarlyDeath
	}
	return t.Vanished && (at.Reason == control.EndVanished || at.Reason == control.EndEarlyDeath)
}

// DeathKey is the death class's incident key for item's death in at: its
// host's loss, for an attempt lost in one, else the attempt's own.
func DeathKey(item string, at control.Attempt) control.IncidentKey {
	if at.HostLost {
		return control.IncidentKey{Class: string(recovery.Death), Cause: CauseHostLoss, Host: at.Host, Generation: LossGeneration(at.LostAt)}
	}
	return control.IncidentKey{Class: string(recovery.Death), Cause: DeathCause(at), Target: item, Generation: at.ID}
}

// Settled reports whether one of incidents, those keyed by the death of
// t's current attempt, applied a hold of t, the control server's hold
// having taken it: the death is then the operator's, never recovery's
// again.
func Settled(t Item, incidents []control.Incident) bool {
	return slices.ContainsFunc(incidents, func(inc control.Incident) bool {
		return slices.ContainsFunc(inc.Actions, func(a control.RecoveryAction) bool {
			return a.Action == string(recovery.Hold) && a.Target == t.ID && (a.Status == control.ActionApplied || a.Status == control.ActionVerified)
		})
	})
}

// DeathCause is how attempt at died, as the death class's incident names
// it.
func DeathCause(at control.Attempt) string {
	switch {
	case at.HostLost:
		return CauseHostLoss
	case at.Upgraded:
		return CauseUpgrade
	case at.OOM:
		return CauseOOM
	case at.Crashed:
		return CauseCrash
	}
	return CauseEarlyDeath
}

// deathObservation is the incident of t's death, keyed by its attempt.
// Its summary is the attempt's record, and its references add the deaths
// near it on its host: a near death dispatched again drops out of them,
// which is no new evidence, so only another death is.
func (v View) deathObservation(t Item) Observation {
	at := t.Current
	refs := []string{"item:" + t.ID, "attempt:" + at.ID}
	for _, o := range v.nearDeaths(t) {
		refs = append(refs, "item:"+o)
	}
	summary := fmt.Sprintf("%s's session %s on host %s (%s) %s", t.ID, at.ID, at.Host, at.Harness, deathWhat(t))
	holds := v.deathHolds(t)
	return Observation{IncidentKey: control.IncidentKey{Class: string(recovery.Death), Cause: DeathCause(at), Target: t.ID, Generation: at.ID},
		Attempt: at.ID, Run: at.RunID, Holds: holds, Waits: len(holds) == 0, Evidence: control.RecoveryEvidence{Summary: summary, Refs: refs}}
}

// deathHolds is t, as the dispatch a death observation holds, while its death awaits
// recovery; none once recovery released it.
func (v View) deathHolds(t Item) []string {
	if v.awaitsRevival(t) {
		return []string{t.ID}
	}
	return nil
}

// deathWhat says how t's current attempt died and what its death counts
// toward.
func deathWhat(t Item) string {
	at := t.Current
	what := "died"
	if at.OOM {
		what = "was killed for running out of memory"
		if at.MemoryPeak > 0 {
			what += " (memory peak " + control.MemorySize(at.MemoryPeak) + ")"
		}
	}
	switch {
	case at.Upgraded:
		return what + " while engine upgrade ran, which counts toward no cap: an engine bug"
	case at.Crashed:
		return fmt.Sprintf("%s after claiming its work: crash %d in a row; %d in a row fail it", what, t.Crashes, control.DeathCap)
	case t.Kind == "plan":
		return what + " before writing any task; a second such death stops the plan's coordination"
	}
	return what + " before claiming its task; a second such death fails it"
}

// nearDeaths are the other items of v whose sessions died on t's host
// within correlateWithin of t's.
func (v View) nearDeaths(t Item) []string {
	at := t.Current
	var out []string
	for _, o := range v.items() {
		oa := o.Current
		if o.ID == t.ID || oa.State != "ended" || oa.Host != at.Host || !Died(oa) {
			continue
		}
		if d := oa.Ended.Sub(at.Ended); d < correlateWithin && d > -correlateWithin {
			out = append(out, o.ID)
		}
	}
	return out
}

// lossObservation is host h's host-wide loss settled at generation gen,
// one incident for every item of every view it ended. Its summary and
// references are the same in every view, so a view's items dispatched
// again are no new evidence; it holds this view's items.
func (v View) lossObservation(h, gen string, items []Item) Observation {
	refs := []string{"host:" + h}
	var holds []string
	for _, t := range items {
		holds = append(holds, v.deathHolds(t)...)
	}
	summary := fmt.Sprintf("host %s's tmux server was lost (settled %s), ending every session there; a loss counts toward no cap or strike,"+
		" and a decision resumes or waits on host %s as one, never on a lost item alone", h, orUnknown(gen), h)
	return Observation{IncidentKey: control.IncidentKey{Class: string(recovery.Death), Cause: CauseHostLoss, Host: h, Generation: gen},
		Holds: holds, Waits: len(holds) == 0, Evidence: control.RecoveryEvidence{Summary: summary, Refs: refs}}
}

// LossGeneration is the generation of the host-wide loss settled at
// lostAt: its time to the second, or "" when unknown.
func LossGeneration(lostAt time.Time) string {
	if lostAt.IsZero() {
		return ""
	}
	return lostAt.UTC().Format(time.RFC3339)
}

// inLoss reports whether attempt at was lost in host-wide loss inc: on
// its host, settled at its generation, so another loss's attempts are
// another incident's.
func inLoss(inc control.Incident, at control.Attempt) bool {
	return inc.Class == string(recovery.Death) && inc.Cause == CauseHostLoss && at.HostLost && at.Host == inc.Host &&
		LossGeneration(at.LostAt) == inc.Generation
}

func orUnknown(s string) string {
	if s == "" {
		return "at an unknown time"
	}
	return "at " + s
}

// Replaces is the dispatch of an item the incident holds: recovery
// chooses what follows its death instead.
func (DeathTrigger) Replaces(o Observation, a Action) bool {
	return a.Kind == Dispatch && slices.Contains(o.Holds, a.Item)
}

// Verified reports whether action a of incident inc met its success
// signal in v. A hold holds the item. A host's resume has every item lost
// there dispatched again. An item's resume, restart or move has a newer
// execution of the item that claimed its work, on the dead one's host for
// a restart and elsewhere for a move: progress resets the budget, so a
// replacement dying before it claims never counts.
func (DeathTrigger) Verified(v View, inc control.Incident, a control.RecoveryAction) (bool, string) {
	act := recovery.Action(a.Action)
	if act == recovery.Hold {
		return v.Replaced(a.Target, a)
	}
	if inc.Target == "" && a.Target == inc.Host {
		if left := v.lostOn(inc); len(left) > 0 {
			return false, fmt.Sprintf("%s still wait to be dispatched again", strings.Join(left, ", "))
		}
		return true, "every item lost on host " + inc.Host + " was dispatched again"
	}
	it, ok := v.recoveryItem(a.Target)
	at := it.Current
	switch {
	case !ok:
		return false, a.Target + " is no longer in the plan"
	case control.Number(at.ID) <= control.Number(a.Seen.Attempt):
		return false, a.Target + " has not been dispatched again yet"
	case act == recovery.Restart && at.Host != a.Seen.Host, act == recovery.Move && at.Host == a.Seen.Host:
		return false, fmt.Sprintf("%s runs again as %s, but on host %s", a.Target, at.ID, at.Host)
	case !it.Claimed:
		return false, fmt.Sprintf("%s runs again as %s on host %s, but has not claimed its work", a.Target, at.ID, at.Host)
	}
	return true, fmt.Sprintf("%s runs again as %s on host %s and claimed its work", a.Target, at.ID, at.Host)
}

// ReleaseFailed says why item release a, a resume, restart or move after
// a death, can no longer verify: the item's newer execution ended before
// it claimed its work, so its death is a new one. Empty while it can.
func (v View) ReleaseFailed(a control.RecoveryAction) string {
	if !slices.Contains([]recovery.Action{recovery.Resume, recovery.Restart, recovery.Move}, recovery.Action(a.Action)) {
		return ""
	}
	it, ok := v.recoveryItem(a.Target)
	at := it.Current
	if !ok || control.Number(at.ID) <= control.Number(a.Seen.Attempt) || at.State != "ended" || it.Claimed {
		return ""
	}
	return fmt.Sprintf("%s's new execution %s ended before it claimed its work", a.Target, at.ID)
}

// lostOn are the items of v lost in host-wide loss inc whose dispatch has
// not followed: their current attempt is still the one the loss ended.
func (v View) lostOn(inc control.Incident) []string {
	var out []string
	for _, t := range v.items() {
		at := t.Current
		if inLoss(inc, at) && at.State == "ended" && !at.Limited && !t.Held && (t.Vanished || t.Kind == "plan" && at.Reason == control.EndEarlyDeath) {
			out = append(out, t.ID)
		}
	}
	return out
}

// Recheck refuses a decision whose death no longer waits on recovery: a
// host's resume, but for a host-wide loss with an item still lost there; an
// item's action, once it is dispatched again, held or released; and a
// planner's hold, as only a task is held.
func (DeathTrigger) Recheck(v View, d Decision) string {
	if d.Target.Kind == recovery.HostTarget {
		switch {
		case d.Action != recovery.Resume:
			return ""
		case d.Cause != CauseHostLoss:
			return fmt.Sprintf("only a host-wide loss resumes host %s", d.Host)
		case !slices.ContainsFunc(v.items(), func(t Item) bool {
			return v.awaitsRevival(t) && t.Current.HostLost && t.Current.Host == d.Host
		}):
			return fmt.Sprintf("no item lost on host %s waits on recovery", d.Host)
		}
		return ""
	}
	it, ok := v.recoveryItem(d.Item)
	switch {
	case !ok || d.Item == "":
		return ""
	case it.Kind == "plan" && d.Action == recovery.Hold:
		return fmt.Sprintf("%s is a plan: only a task is held", d.Item)
	case !v.awaitsRevival(it):
		return fmt.Sprintf("%s no longer waits on recovery after its death", d.Item)
	}
	return ""
}

// Revival is the action among incidents, the open ones, that releases
// t's next dispatch after its current attempt's death: the newest one
// about that death, on t or, in a host-wide loss, on its host, that was
// applied or verified (a resume, restart or move) or proposed. In advise,
// recovery only advises, so a round that has ended releases it too, as
// the Advised proposal. Zero when none does.
func Revival(t Item, incidents []control.Incident, advise bool) control.RecoveryAction {
	at := t.Current
	for _, inc := range incidents {
		if inc.Class != string(recovery.Death) || !deathOf(inc, t) {
			continue
		}
		for i := len(inc.Actions) - 1; i >= 0; i-- {
			a := inc.Actions[i]
			if releases(a, advise) && (a.Target == t.ID || inc.Target == "" && a.Target == at.Host) {
				if advise {
					// Advise never pins placement, even to what auto applied.
					a.Status = control.ActionProposed
				}
				return a
			}
		}
		if r, ok := endedRound(inc); ok && advise {
			return control.RecoveryAction{Key: r.Key, Action: Advised, Target: t.ID, Status: control.ActionProposed}
		}
	}
	return control.RecoveryAction{}
}

// endedRound is inc's latest round that has ended, if any: once advise
// has advised, a later round running holds nothing again.
func endedRound(inc control.Incident) (control.RecoveryRound, bool) {
	for i := len(inc.Rounds) - 1; i >= 0; i-- {
		if !inc.Rounds[i].Ended.IsZero() {
			return inc.Rounds[i], true
		}
	}
	return control.RecoveryRound{}, false
}

// deathOf reports whether incident inc is about the death of t's current
// attempt: keyed by it, or the host-wide loss of its host.
func deathOf(inc control.Incident, t Item) bool {
	at := t.Current
	if inc.Target != "" {
		return inc.Target == t.ID && inc.Generation == at.ID
	}
	return inc.Cause == CauseHostLoss && inLoss(inc, at)
}

// releases reports whether action a releases its target's next dispatch:
// a proposal only while recovery advises.
func releases(a control.RecoveryAction, advise bool) bool {
	switch a.Status {
	case control.ActionProposed:
		return advise
	case control.ActionApplied, control.ActionVerified:
		return slices.Contains([]recovery.Action{recovery.Resume, recovery.Restart, recovery.Move}, recovery.Action(a.Action))
	}
	return false
}

// Died is whether at ended in a death legacy dispatches again after: a
// crash, an early death, a host-wide loss or an upgrade's.
func Died(at control.Attempt) bool { return at.Crashed || at.Early || at.HostLost || at.Upgraded }
