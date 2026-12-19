package controlrun

import (
	"cmp"
	"fmt"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/reconcile"
	"github.com/dinoderek/engine/internal/recovery"
)

// deathClass is the death class's recovery. Its trigger
// (reconcile.DeathTrigger) sees each death legacy would dispatch again at
// once, and a host-wide loss once for its host, after the death is
// recorded as legacy records it; it holds the dispatch back until recovery
// releases it. Resume, restart and move release it, the applied action
// being what placement follows (reconcile.Revival); hold holds the task.
type deathClass struct{ reconcile.DeathTrigger }

// DeathRecovery is the death class, for Coordinator.Recovery.
func DeathRecovery() RecoveryClass { return deathClass{} }

// Apply carries out d. A hold is the recovery-hold transition. A resume,
// restart or move took effect as the control server marked it applied:
// the next pass places the item as it says, and the item's thread records
// why. A host's resume releases every item its loss holds, recorded on the
// incident alone.
func (deathClass) Apply(c *Coordinator, d reconcile.Decision, key string, _ reconcile.View, _ *hosts.Config) error {
	switch d.Action {
	case recovery.Hold:
		return c.Replace(d, key)
	case recovery.Resume, recovery.Restart, recovery.Move:
		if d.Item == "" {
			return nil
		}
		return c.thread(d.Item, key, control.NoticeOf(control.NoticeSession, revivalLead(d), "Why: "+recovery.Clip(d.Reason, 600), "engine recovery status"))
	}
	return fmt.Errorf("the death class takes no %s action", d.Action)
}

// revivalLead says how recovery dispatches d's item again after its death.
func revivalLead(d reconcile.Decision) string {
	switch d.Action {
	case recovery.Restart:
		return fmt.Sprintf("Recovery dispatches %s again on host %s, after the death of %s there.", d.Item, d.Host, d.Attempt)
	case recovery.Move:
		return fmt.Sprintf("Recovery dispatches %s again on another host than %s, after the death of %s there.", d.Item, d.Host, d.Attempt)
	}
	return fmt.Sprintf("Recovery dispatches %s again where placement puts it, after the death of %s.", d.Item, d.Attempt)
}

// Failed says why an applied release of a death can no longer verify: its
// item died again before claiming its work (reconcile.View.ReleaseFailed),
// or the host class now handles an event on the dead session's host, whose
// pause the release would otherwise keep from taking effect. Settled
// failed, it holds neither the item nor that host.
func (deathClass) Failed(c *Coordinator, v reconcile.View, inc control.Incident, a control.RecoveryAction) string {
	if why := v.ReleaseFailed(a); why != "" {
		return why
	}
	host := cmp.Or(a.Seen.Host, inc.Host)
	if a.Action == string(recovery.Hold) || host == "" {
		return ""
	}
	takes := false
	if err := read(c.Service.Store, func(tx *control.Tx) error { takes = c.hostTakes(tx, host); return nil }); err != nil || !takes {
		return ""
	}
	return "the host class handles an event on host " + host + ", and legacy dispatches its deaths"
}

// Probe reads what the View holds (reconcile.View.DeathProbe).
func (deathClass) Probe(_ *Coordinator, v reconcile.View, d reconcile.Decision) recovery.ProbeResult {
	return v.DeathProbe(d)
}
