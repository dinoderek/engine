package reconcile

import (
	"time"

	"github.com/dinoderek/engine/internal/control"
)

// HostEvents are the keys of the host class's fleet incidents that host's
// record shows at now, as its trigger keys them: its latest host-wide loss
// and its latest burst of deaths, each until HostSettle after it. A death
// there is the host class's while it handles one.
func HostEvents(host string, rec control.HostRecord, now time.Time) []control.IncidentKey {
	var out []control.IncidentKey
	if !rec.LostAt.IsZero() && now.Sub(rec.LostAt) < HostSettle {
		out = append(out, hostKey(host, CauseLost, generation(rec.LostAt)))
	}
	if b := Burst(rec.Deaths); len(b) >= FailureBurst && now.Sub(b[len(b)-1].At) < HostSettle {
		out = append(out, hostKey(host, CauseFailures, generation(b[0].At)))
	}
	return out
}
