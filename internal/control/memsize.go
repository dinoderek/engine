package control

import "fmt"

// MemorySize is a byte count in the largest binary unit that keeps it at 1 or
// more, with one decimal from KiB up: how a notice and the host status show a
// memory peak.
func MemorySize(n int64) string {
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
