package hostops

import (
	"context"
	"os"

	"github.com/dinoderek/engine/internal/harness"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/keys"
)

// KeyStatus is a host's offline readiness for one declared key and harness.
type KeyStatus struct {
	Name    string `json:"name"`
	Harness string `json:"harness"`
	Ready   bool   `json:"ready"`
	Reason  string `json:"reason,omitempty"`
}

func keyStatus(home string, cfg *hosts.Config, host hosts.Host, adapters harness.Adapters) []KeyStatus {
	read := keys.HostStatus(context.Background(), keys.Deps{Home: home, Harnesses: adapters, UID: os.Getuid()}, cfg, host)
	var out []KeyStatus
	for _, r := range read {
		entry := KeyStatus{Name: r.Name, Harness: r.Harness}
		switch {
		case !host.Runs(r.Harness):
			entry.Reason = "this host does not run the harness"
		case r.Err != nil:
			entry.Reason = keys.FleetReason(r.Err)
		default:
			k, _ := harness.Keyed(adapters, r.Harness) // readiness already checked adapter support
			if err := k.CheckKeyLaunch(cfg.Harnesses[r.Harness].Launch); err != nil {
				entry.Reason = "the harness launch options are incompatible with named API keys"
			} else {
				entry.Ready = true
			}
		}
		out = append(out, entry)
	}
	return out
}
