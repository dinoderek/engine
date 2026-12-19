package hosts

import (
	"slices"

	"github.com/dinoderek/engine/internal/recovery"
)

// decodeRecovery reads the optional [recovery] table on its own validator,
// so its violation never fails the rest of the file. With one, the policy is
// recovery.Off and the error says why; the caller keeps whatever policy it
// held.
func decodeRecovery(r *reader) (recovery.Policy, *Error) {
	r.used["recovery"] = true
	n := r.n.entries["recovery"]
	if n == nil {
		return recovery.Default(), nil
	}
	v := &validator{}
	if n.kind != kTable {
		v.fail(n.pos, "top level: recovery must be a table")
		return recovery.Off(), v.first()
	}
	s := v.recoverySettings(n)
	if bad := v.first(); bad != nil {
		return recovery.Off(), bad
	}
	return recovery.Effective(s), nil
}

// recoverySettings reads the global keys, then each class table.
func (v *validator) recoverySettings(n *node) recovery.Settings {
	r := v.reader(n, "recovery")
	s := recovery.Settings{Limits: map[string]int{}, Classes: map[recovery.Class]recovery.Stated{}}
	s.Mode = v.recoveryMode(r)
	for _, b := range recovery.Bounds {
		at := r.lookup(b.Key, kInt, false)
		if at == nil {
			continue
		}
		if err := b.Check(at.num); err != nil {
			v.fail(at.pos, "recovery: %v", err)
		}
		s.Limits[b.Key] = at.num
	}
	s.Actions = v.recoveryActions(r, "")
	for _, name := range n.order {
		child := n.entries[name]
		if r.used[name] || child.kind != kTable {
			continue
		}
		r.used[name] = true
		class, err := recovery.ParseClass(name)
		if err != nil {
			v.fail(child.pos, "recovery: %v", err)
			continue
		}
		cr := v.reader(child, "recovery."+name)
		s.Classes[class] = recovery.Stated{Mode: v.recoveryMode(cr), Actions: v.recoveryActions(cr, class)}
		cr.finish()
	}
	r.finish()
	return s
}

func (v *validator) recoveryMode(r *reader) recovery.Mode {
	text, at := r.text("mode", false)
	if at == nil || text == "" {
		return ""
	}
	m, err := recovery.ParseMode(text)
	if err != nil {
		v.fail(at.pos, "%s: %v", r.where, err)
	}
	return m
}

// recoveryActions reads an optional allowlist: each action known, supported
// by class when one is named, and listed once.
func (v *validator) recoveryActions(r *reader, class recovery.Class) recovery.Allowlist {
	list, at := r.list("actions", false)
	if at == nil {
		return recovery.Allowlist{}
	}
	out := recovery.Allowlist{Set: true, Actions: []recovery.Action{}}
	for i, name := range list {
		a, err := recovery.ParseAction(class, name)
		switch {
		case err != nil:
			v.fail(at.pos, "%s: %v", r.where, err)
		case slices.Contains(list[:i], name):
			v.fail(at.pos, "%s: actions lists %q twice", r.where, name)
		default:
			out.Actions = append(out.Actions, a)
		}
	}
	return out
}
