package recovery

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
)

// Bound is one numeric key of the [recovery] table: its default and the
// range a host config may set.
type Bound struct {
	Key     string
	Default int
	Min     int
	Max     int
}

// The numeric keys.
const (
	MaxConcurrent    = "max_concurrent"
	DiagnosisSeconds = "diagnosis_seconds"
	MaxDiagnoses     = "max_diagnoses"
	MaxInterventions = "max_interventions"
	MaxWaitMinutes   = "max_wait_minutes"
)

// Bounds lists every numeric key, in the order the policy shows them.
var Bounds = []Bound{
	{MaxConcurrent, 1, 1, 16},
	{DiagnosisSeconds, 120, 10, 1800},
	{MaxDiagnoses, 3, 1, 10},
	{MaxInterventions, 2, 0, 10},
	{MaxWaitMinutes, 30, 1, 1440},
}

// Check returns why n is out of the bound's range, or nil.
func (b Bound) Check(n int) error {
	if n < b.Min || n > b.Max {
		return fmt.Errorf("%s must be from %d to %d", b.Key, b.Min, b.Max)
	}
	return nil
}

// Allowlist is a stated list of actions. A list not Set leaves the actions
// unrestricted; a Set, empty one permits no intervention.
type Allowlist struct {
	Set     bool
	Actions []Action
}

// Stated is a class table's settings, as written.
type Stated struct {
	// Mode is empty when the table names none.
	Mode    Mode
	Actions Allowlist
}

// Settings is a [recovery] table, as written: what it leaves out keeps its
// default.
type Settings struct {
	// Mode is empty when the table names none: DefaultMode.
	Mode Mode
	// Limits holds the numeric keys the table sets, by key.
	Limits  map[string]int
	Actions Allowlist
	Classes map[Class]Stated
}

// ClassPolicy is one class's effective mode and the actions it may take,
// Escalate always among them, in canonical order.
type ClassPolicy struct {
	Mode    Mode
	Actions []Action
}

// Policy is the effective recovery policy: every class's mode and actions,
// and every numeric key's value. Revision names it: two settings with the
// same effect share it.
type Policy struct {
	Mode     Mode
	Limits   map[string]int
	Classes  map[Class]ClassPolicy
	Revision string
}

// Default is the policy of a host config with no [recovery] table.
func Default() Policy { return Effective(Settings{}) }

// Off is the policy with every class at legacy: what an invalid [recovery]
// table at first load yields.
func Off() Policy { return Effective(Settings{Mode: Legacy}) }

// Effective computes the policy the settings state. The global mode is a
// ceiling a class mode only narrows. A class's actions are those it
// supports, narrowed by the global and the class allowlists, with Escalate
// always kept.
func Effective(s Settings) Policy {
	p := Policy{Mode: s.Mode, Limits: map[string]int{}, Classes: map[Class]ClassPolicy{}}
	if p.Mode == "" {
		p.Mode = DefaultMode
	}
	for _, b := range Bounds {
		p.Limits[b.Key] = b.Default
		if n, ok := s.Limits[b.Key]; ok {
			p.Limits[b.Key] = n
		}
	}
	for _, c := range Classes {
		stated := s.Classes[c]
		cp := ClassPolicy{Mode: p.Mode}
		if stated.Mode != "" {
			cp.Mode = Narrower(p.Mode, stated.Mode)
		}
		for _, a := range supported[c] {
			if s.Actions.allows(a) && stated.Actions.allows(a) {
				cp.Actions = append(cp.Actions, a)
			}
		}
		cp.Actions = append(cp.Actions, Escalate)
		p.Classes[c] = cp
	}
	p.Revision = revision(p)
	return p
}

func (l Allowlist) allows(a Action) bool { return !l.Set || slices.Contains(l.Actions, a) }

// Class is c's effective mode and actions.
func (p Policy) Class(c Class) ClassPolicy { return p.Classes[c] }

// Limit is a numeric key's effective value.
func (p Policy) Limit(key string) int { return p.Limits[key] }

// Allows reports whether class c may take action a.
func (p Policy) Allows(c Class, a Action) bool { return slices.Contains(p.Classes[c].Actions, a) }

// revision is a short, stable hash of the policy's canonical text.
func revision(p Policy) string {
	sum := sha256.Sum256([]byte(p.canonical()))
	return hex.EncodeToString(sum[:6])
}

// canonical writes the effective values in a fixed order, one per line.
func (p Policy) canonical() string {
	var b strings.Builder
	fmt.Fprintf(&b, "mode=%s\n", p.Mode)
	for _, bound := range Bounds {
		fmt.Fprintf(&b, "%s=%d\n", bound.Key, p.Limits[bound.Key])
	}
	for _, c := range Classes {
		cp := p.Classes[c]
		fmt.Fprintf(&b, "%s.mode=%s\n%s.actions=%s\n", c, cp.Mode, c, join(cp.Actions))
	}
	return b.String()
}
