package reconcile

import (
	"fmt"
	"maps"
)

// Credit replaces exactly one charged holder, on its host and harness.
// Matching weight keeps an ordinary start from consuming a heavy reserve.
type Credit struct {
	Attempt, Host, Harness string
	Heavy                  bool
}

// borrow runs the ordinary eligibility and placement rules again with
// only this credit available. The fleet totals already charge the owner.
func (f Fleet) borrow(w Want, running map[string]int, probed map[pair]bool, used map[string]bool) Placement {
	names, rule, err := f.harnesses(w, running)
	if err == nil {
		for _, name := range names {
			w.Harness, w.Pin = name, rule
			if p := f.matchCredit(w, running, probed, used); p.Lender != "" {
				return p
			}
		}
	}
	return Placement{Wait: "no compatible loan"}
}

func (f Fleet) matchCredit(w Want, running map[string]int, probed map[pair]bool, used map[string]bool) Placement {
	for _, c := range f.Credits {
		if c.Harness != w.Harness || used[c.Attempt] || c.Heavy != f.heavy(w) || running[c.Harness] < 1 {
			continue
		}
		// A subscription probe cannot promise a working checkpoint.
		if f.loanProbe(w, c.Host) {
			continue
		}
		load := maps.Clone(running)
		load[c.Harness]--
		p := f.choose(w, map[string]slots{c.Host: {all: 1, heavy: 1}}, load, probed)
		if p.Wait == "" && p.Host == c.Host && p.Harness == c.Harness {
			used[c.Attempt] = true
			p.Lender = c.Attempt
			return p
		}
	}
	return Placement{}
}

// Place walks the wanted items in start order and gives each the eligible
// host with the most free slots, then the fewest capabilities, then the
// lowest name. A heavy item counts only a host's free heavy slots. An item
// no host can take now waits, with the reason.
func (f Fleet) Place(wants []Want) []Placement {
	free := map[string]slots{}
	for _, h := range f.Hosts {
		free[h.Name] = h.free()
	}
	running := f.Running()
	probed := map[pair]bool{}
	used := map[string]bool{}
	var out []Placement
	for _, w := range wants {
		p := f.choose(w, free, running, probed)
		if p.Wait != "" && w.Executor && len(f.Credits) > 0 {
			if loan := f.borrow(w, running, probed, used); loan.Wait == "" {
				p = loan
			}
		}
		p.ID = w.ID
		if p.Wait != "" && w.APIKeyName != "" {
			p.Wait = fmt.Sprintf("waiting for api key %q: %s", w.APIKeyName, p.Wait)
		}
		out = append(out, p)
		if p.Wait != "" {
			continue
		}
		if p.Lender == "" {
			free[p.Host] = free[p.Host].take(f.heavy(w))
			running[p.Harness]++
		}
		if _, one, _ := f.gate(p.Host, p.Harness); one && w.APIKeyName == "" {
			probed[pair{p.Host, p.Harness}] = true
		}
	}
	return out
}

// CanReplayLoan repeats placement eligibility for a charged reservation.
// The dispatch path handles key readiness immediately before launch.
func (f Fleet) CanReplayLoan(w Want, h HostLoad) bool {
	v := f.verdict(w, h, w.Harness, nil)
	return !v.skip && v.lack == "" && v.wait == "" && !f.loanProbe(w, h.Name)
}

func (f Fleet) loanProbe(w Want, host string) bool {
	_, one, _ := f.gate(host, w.Harness)
	return one && w.APIKeyName == ""
}
