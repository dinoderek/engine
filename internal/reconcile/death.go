package reconcile

import (
	"fmt"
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
	return fmt.Sprintf("%s was killed for running out of memory (memory peak %s)", who, memorySize(s.OOM.MemoryPeak))
}

// memorySize is a byte count in the largest binary unit that keeps it at 1
// or more, with one decimal from KiB up.
func memorySize(n int64) string {
	units := []string{"B", "KiB", "MiB", "GiB", "TiB"}
	v, i := float64(n), 0
	for v >= 1024 && i < len(units)-1 {
		v /= 1024
		i++
	}
	if i == 0 {
		return fmt.Sprintf("%d B", n)
	}
	return fmt.Sprintf("%.1f %s", v, units[i])
}
