package reconcile

import (
	"slices"
	"strings"

	"github.com/dinoderek/engine/internal/control"
)

// signedOutWay is what closes a way while harness is signed out on host.
func signedOutWay(host, harness string) string { return "signed-out/" + host + "/" + harness }

// ways are the ways to start w on one of harnesses that nothing but a repair
// opens, each as what closes it (control.Cause.Ways): those that need the
// fewest repairs. Where the configuration or w itself closes every one, they
// are all of them. They leave slots, caps and usage limits aside, so they are
// the same for as long as nothing is repaired.
func (f Fleet) ways(w Want, harnesses []string) []string {
	var all, repairs [][]string
	for _, harness := range harnesses {
		if _, ok := f.Caps[harness]; !ok {
			all = append(all, []string{"undefined/" + harness})
			continue
		}
		for _, h := range f.Hosts {
			if w.Host != "" && h.Name != w.Host {
				continue
			}
			broken, lacking := f.closes(w, h, harness)
			if len(broken)+len(lacking) == 0 {
				return nil // the host has yet to say what does
			}
			all = append(all, slices.Concat(broken, lacking))
			if len(lacking) == 0 {
				repairs = append(repairs, broken)
			}
		}
	}
	if len(all) == 0 {
		all = [][]string{{"no-host/" + w.Host}}
	}
	if len(repairs) > 0 {
		all = repairs
	}
	fewest := len(slices.MinFunc(all, func(a, b []string) int { return len(a) - len(b) }))
	var out []string
	for _, way := range all {
		if len(way) == fewest {
			out = append(out, strings.Join(way, "&"))
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// closes is all that keeps w from starting on h with harness: what is broken
// there, and what the configuration or w itself rules out.
func (f Fleet) closes(w Want, h HostLoad, harness string) (broken, lacking []string) {
	on := h.Name + "/" + harness
	if h.Name == w.Avoid {
		lacking = append(lacking, "moved-off/"+h.Name+"/"+w.ID)
	}
	if h.KeyProblem(w.APIKeyName, harness, f.CheckKeyHost) != "" {
		lacking = append(lacking, "api-key/"+on+"/"+w.APIKeyName)
	}
	if !slices.Contains(h.Harnesses, harness) {
		lacking = append(lacking, "not-run/"+on)
	}
	for _, r := range w.Requires {
		if !h.has(r) {
			lacking = append(lacking, "lacks/"+h.Name+"/"+r)
		}
	}
	if _, refused := f.refused(w, h.Name, harness); refused || h.Unlaunchable(harness) != "" {
		broken = append(broken, control.RefusedWay(h.Name, harness, w.APIKeyName))
	}
	if h.Unready() != "" {
		broken = append(broken, "unready/"+h.Name)
	}
	if w.APIKeyName == "" && h.SignedOut(harness) {
		broken = append(broken, signedOutWay(h.Name, harness))
	}
	if h.readiness(w.Repo).Unready != "" {
		broken = append(broken, "unready/"+h.Name+"/"+w.Repo)
	}
	return broken, lacking
}
