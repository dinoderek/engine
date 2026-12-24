package reconcile

import (
	"fmt"
	"slices"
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
		return h.unreadKey(name)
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

// unreadKey is the KeyProblem of a host the key may run on that could not
// be read.
func (h HostLoad) unreadKey(name string) string {
	return fmt.Sprintf("%s is unreadable and cannot advertise readiness for api key %q", h.Name, name)
}

// keyUnread reports whether keyed item w may only wait for a host to be
// read: one it could go to, which its key may run on, was not.
func (f Fleet) keyUnread(w Want) bool {
	return w.APIKeyName != "" && slices.ContainsFunc(f.Hosts, func(h HostLoad) bool {
		return (w.Host == "" || h.Name == w.Host) && h.Name != w.Avoid && slices.Contains(h.Harnesses, w.Harness) &&
			h.KeyProblem(w.APIKeyName, w.Harness, f.CheckKeyHost) == h.unreadKey(w.APIKeyName)
	})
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
