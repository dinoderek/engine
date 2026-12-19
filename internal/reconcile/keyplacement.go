package reconcile

import (
	"fmt"
	"slices"

	"github.com/dinoderek/engine/internal/control"
)

func (f Fleet) hostVerdict(w Want, h HostLoad, harness string, probed map[pair]bool) verdict {
	if (w.Host != "" && h.Name != w.Host) || h.Name == w.Avoid {
		return f.verdict(w, h, harness, probed)
	}
	if why := h.KeyProblem(w.APIKeyName, harness, f.CheckKeyHost); why != "" {
		return verdict{lack: why}
	}
	return f.verdict(w, h, harness, probed)
}

// KeyProblem checks the current declaration and requires an affirmative
// readiness advertisement. Older hosts have no entry and cannot run a key.
func (h HostLoad) KeyProblem(name, harness string, check func(string, string, string) error) string {
	if name == "" {
		return ""
	}
	if check == nil {
		return fmt.Sprintf("%s: no fleet declaration for api key %q", h.Name, name)
	}
	if err := check(name, harness, h.Name); err != nil {
		return h.Name + ": " + err.Error()
	}
	if h.Unreachable != "" {
		return fmt.Sprintf("%s is unreadable and cannot advertise readiness for api key %q", h.Name, name)
	}
	for _, k := range h.Status.APIKeys {
		if k.Name == name && k.Harness == harness {
			if k.Ready {
				return ""
			}
			return fmt.Sprintf("%s: api key %q is unready (%s)", h.Name, name, k.Reason)
		}
	}
	return fmt.Sprintf("%s does not advertise readiness for api key %q on %s", h.Name, name, harness)
}

func (f Fleet) placementLimit(w Want, h HostLoad, harness string, probed map[pair]bool) string {
	if w.LimitMove {
		if _, recorded := f.limitFor(h.Name, harness); w.APIKeyName == "" && (recorded || f.nearFull(harness)) ||
			h.limitedUsing(harness, w.APIKeyName) {
			return fmt.Sprintf("%s on %s is not clear of usage limits", harness, h.Name)
		}
	}
	if w.APIKeyName != "" {
		return ""
	}
	if probed[pair{h.Name, harness}] {
		return fmt.Sprintf("%s on %s is being probed after a usage limit", harness, h.Name)
	}
	return f.limitWait(h.Name, harness)
}

// KeyWaits is the current placement reason of each ready keyed task that
// did not fit, keyed by task ID.
func KeyWaits(v View) map[string]string {
	if !slices.ContainsFunc(v.Tasks, func(t Item) bool {
		key, _ := control.DispatchAuthentication(t.Item, t.Current)
		return key != ""
	}) {
		return nil
	}
	tasks, placed := placements(v)
	reasons := map[string]string{}
	for i, p := range placed {
		t := tasks[i]
		key, _ := control.DispatchAuthentication(t.Item, t.Current)
		if key != "" && p.Wait != "" {
			reasons[t.ID] = p.Wait
		}
	}
	return reasons
}
