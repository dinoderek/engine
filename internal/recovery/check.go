package recovery

import (
	"slices"
	"time"
)

// Check rejects an answer the bundle and policy p do not make a decision:
// an action the class does not support, or that p or the bundle does not
// allow, or any action while the class is legacy; a target not in the
// bundle, or of a kind the action cannot act on; a probe the bundle does
// not list, of the wrong kind, or named by an action other than probe; an
// evidence reference the bundle lacks; or a next check later than the
// policy's bound and every window in the bundle. Text inside the bundle's
// entries plays no part: only its targets, probes, references, windows and
// allowed actions do.
func (b Bundle) Check(a Answer, p Policy) error {
	if err := b.checkAction(a.Action, p); err != nil {
		return err
	}
	t, ok := b.Target(a.Target)
	switch {
	case !ok:
		return Reject(UnknownTarget, "target %q is not in the bundle", a.Target)
	case !ActsOn(a.Action, t.Kind):
		return Reject(WrongTarget, "%s does not act on %s %s", a.Action, t.Kind, t.ID)
	}
	if err := b.checkProbe(a, t); err != nil {
		return err
	}
	refs := b.Refs()
	for _, r := range a.Evidence {
		if !refs[r] {
			return Reject(UnknownEvidence, "reference %q is not in the bundle", r)
		}
	}
	if next := b.Now.Add(time.Duration(a.NextCheck) * time.Minute); next.After(b.CheckBy()) {
		return Reject(TooLate, "next check in %d minutes is after %s", a.NextCheck, b.CheckBy().Format(time.RFC3339))
	}
	return nil
}

// checkAction rejects an action the class does not support, or one its
// policy does not allow now or did not when the bundle was built.
func (b Bundle) checkAction(a Action, p Policy) error {
	switch {
	case !slices.Contains(Supported(b.Class), a):
		return Reject(UnsupportedAction, "class %s does not take %s", b.Class, a)
	case p.Class(b.Class).Mode == Legacy:
		return Reject(NotPermitted, "class %s is legacy: recovery decides nothing", b.Class)
	case !p.Allows(b.Class, a) || !slices.Contains(b.Allowed, a):
		return Reject(NotPermitted, "the policy does not allow %s for class %s", a, b.Class)
	}
	return nil
}

// checkProbe rejects a probe the bundle does not list or that reads
// another kind of target, and a probe named by another action.
func (b Bundle) checkProbe(a Answer, t Target) error {
	switch {
	case a.Action != Probe && a.Probe != "":
		return Reject(UnknownProbe, "only a probe action names a probe, not %s", a.Action)
	case a.Action != Probe:
		return nil
	case !slices.Contains(b.Probes, a.Probe):
		return Reject(UnknownProbe, "probe %q is not in the bundle", string(a.Probe))
	case ProbeKind(a.Probe) != t.Kind:
		return Reject(WrongTarget, "probe %s does not read %s %s", a.Probe, t.Kind, t.ID)
	}
	return nil
}

// Target is the bundle's target whose Ref is ref.
func (b Bundle) Target(ref string) (Target, bool) {
	i := slices.IndexFunc(b.Targets, func(t Target) bool { return t.Ref == ref })
	if i < 0 {
		return Target{}, false
	}
	return b.Targets[i], true
}

// CheckBy is the latest next check the bundle allows: MaxWaitMinutes from
// Now, or the end of its latest window when that is later.
func (b Bundle) CheckBy() time.Time {
	by := b.Now.Add(time.Duration(b.MaxWaitMinutes) * time.Minute)
	for _, w := range b.Windows {
		if w.Until.After(by) {
			by = w.Until
		}
	}
	return by
}
