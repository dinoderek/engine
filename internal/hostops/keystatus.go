package hostops

import (
	"context"
	"os"
	"time"

	"github.com/dinoderek/engine/internal/harness"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/keys"
	"github.com/dinoderek/engine/internal/session"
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

// observableRuns includes recent keyed runs even when their window closed
// before the host observed the authentication result. Historical runs
// outside the pane-tail interval need no new observation.
func observableRuns(harness string, windows []session.WindowInfo, runs map[string]session.Run, now time.Time) map[string]session.Run {
	mine := map[string]session.Run{}
	for _, w := range windows {
		if r, ok := runs[w.Name]; ok && r.Record.Harness == harness && (!w.Dead || r.Record.APIKeyName != "") {
			mine[w.Name] = r
		}
	}
	for name, r := range runs {
		if _, seen := mine[name]; seen || r.Record.Harness != harness || r.Record.APIKeyName == "" {
			continue
		}
		if st, ok := session.ReadHarnessState(r.Dir); ok && !st.At.IsZero() && now.Sub(st.At) <= PaneTailAge {
			mine[name] = r
		}
	}
	return mine
}
