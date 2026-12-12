package reconcile

import (
	"fmt"

	"github.com/dinoderek/engine/internal/control"
)

// DeathText says how the session of who, whose window is gone, died: it ran
// out of memory, with the most it held, when its host's systemd recorded the
// kernel's OOM kill in its scope, else only that it died.
func DeathText(who string, s Session) string {
	if s.OOM == nil {
		return who + " has died"
	}
	if s.OOM.MemoryPeak <= 0 {
		return who + " was killed for running out of memory"
	}
	return fmt.Sprintf("%s was killed for running out of memory (memory peak %s)", who, control.MemorySize(s.OOM.MemoryPeak))
}
