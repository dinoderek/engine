package recovery

import (
	"slices"
	"time"
)

// Check rejects an answer the bundle and policy p do not make a decision:
// an action the class does not support, or that p or the bundle does not
// allow, or any action while the class is or was legacy; a target not in the
// bundle, or of a kind the action cannot act on; a probe the bundle does
// not list, of the wrong kind, or named by an action other than probe; an
// evidence reference the bundle lacks; or a next check later than the
// bundle's and p's bound and every window the answer cites. Text inside the bundle's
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
	if by := b.CheckBy(a.Evidence, p); b.Now.Add(time.Duration(a.NextCheck) * time.Minute).After(by) {
		return Reject(TooLate, "next check in %d minutes is after %s", a.NextCheck, by.Format(time.RFC3339))
	}
	return nil
}

// checkAction rejects an action the class does not support, or one its
// policy does not allow now or did not when the bundle was built, and any
// action while the class is, or was then, legacy.
func (b Bundle) checkAction(a Action, p Policy) error {
	switch {
	case !slices.Contains(Supported(b.Class), a):
		return Reject(UnsupportedAction, "class %s does not take %s", b.Class, a)
	case !deciding(Narrower(b.Mode, p.Class(b.Class).Mode)):
		return Reject(NotPermitted, "class %s was or is legacy: recovery decides nothing", b.Class)
	case !p.Allows(b.Class, a) || !slices.Contains(b.Allowed, a):
		return Reject(NotPermitted, "the policy does not allow %s for class %s", a, b.Class)
	}
	return nil
}

// deciding reports whether a class in mode m takes decisions.
func deciding(m Mode) bool { return m == Advise || m == Auto }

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

// CheckBy is the latest next check an answer citing refs may set under
// policy p: the smaller of MaxWaitMinutes and p's max_wait_minutes from
// Now, or the end of the latest window of the bundle it cites, when that
// is later.
func (b Bundle) CheckBy(refs []string, p Policy) time.Time {
	by := b.Now.Add(time.Duration(min(b.MaxWaitMinutes, p.Limit(MaxWaitMinutes))) * time.Minute)
	for _, w := range b.Windows {
		if slices.Contains(refs, w.Ref) && w.Until.After(by) {
			by = w.Until
		}
	}
	return by
}
