package reconcile

import (
	"cmp"
	"fmt"
	"math/big"
	"slices"
	"strings"

	"github.com/dinoderek/engine/internal/control"
)

// harnesses orders unpinned choices by live load divided by weight, with
// near-full harnesses last unless every harness is near full, and returns
// the placement rule they come from. Rational arithmetic keeps ties exact
// even for large integer weights.
func (f Fleet) harnesses(w Want, running map[string]int) ([]string, string, error) {
	if w.Invalid != nil {
		return nil, "", w.Invalid
	}
	if w.Harness != "" {
		return []string{w.Harness}, cmp.Or(w.Pin, control.RuleCard), nil
	}
	if w.APIKeyName != "" {
		return nil, "", fmt.Errorf("api key %q needs an explicit harness", w.APIKeyName)
	}
	if len(f.HarnessRatio) == 0 {
		return []string{f.DefaultHarness}, control.RuleDefault, nil
	}
	var names []string
	for name, weight := range f.HarnessRatio {
		if weight > 0 {
			names = append(names, name)
		}
	}
	score := func(name string) *big.Rat {
		return new(big.Rat).SetFrac(big.NewInt(int64(running[name])+1), big.NewInt(int64(f.HarnessRatio[name])))
	}
	slices.SortFunc(names, func(a, b string) int {
		return cmp.Or(score(a).Cmp(score(b)), cmp.Compare(preference(a, f.DefaultHarness), preference(b, f.DefaultHarness)), strings.Compare(a, b))
	})
	return f.preferRoom(names), control.RuleRatio, nil
}

// choose tries every eligible harness before holding an item back, and
// returns its placement but for its ID. Notify is true only when no choice
// could fit even with every slot free.
func (f Fleet) choose(w Want, free map[string]slots, running map[string]int, probed map[pair]bool) Placement {
	names, rule, err := f.harnesses(w, running)
	if err != nil {
		return Placement{Wait: "no host can take it: " + err.Error(), Notify: true}
	}
	var reasons []string
	var refusing []Refusing
	possible := false
	for _, name := range names {
		fits, why, probing, refused := f.fits(w, name, probed)
		refusing = append(refusing, refused...)
		if why != "" {
			reasons = append(reasons, "no host can take it: "+why)
			possible = possible || probing
			continue
		}
		possible = true
		if limit := f.Caps[name]; running[name] >= limit {
			reasons = append(reasons, fmt.Sprintf("%s is at its cap of %d sessions", name, limit))
			continue
		}
		if best, ok := pick(fits, free, f.heavy(w), w.Memory); ok {
			return Placement{Host: best.Name, Harness: name, Rule: rule}
		}
		reasons = append(reasons, "no free "+slotKind(f.heavy(w))+" on "+slotList(fits, free, f.heavy(w)))
	}
	refusing = slices.DeleteFunc(refusing, func(r Refusing) bool {
		return free[r.Host].left(f.heavy(w)) < 1 || running[r.Harness] >= f.Caps[r.Harness]
	})
	p := Placement{Wait: strings.Join(reasons, "; "), Notify: !possible, Refusing: refusing}
	if p.Notify {
		p.Ways = f.ways(w, names)
	}
	return p
}

func preference(name, fallback string) int {
	if name == fallback {
		return 0
	}
	return 1
}
