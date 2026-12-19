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

// deathEnd is the EndAttempt of t's current attempt, whose window s shows
// gone, saying text: with its pane log's tail and, when its host recorded
// the OOM kill, that and the peak.
func deathEnd(t Item, s Session, text string) Action {
	a := Action{Kind: EndAttempt, Item: t.ID, Attempt: t.Current.ID, Text: text, Tail: s.PaneTail}
	if s.OOM != nil {
		a.OOM, a.MemoryPeak = true, s.OOM.MemoryPeak
	}
	return a
}
