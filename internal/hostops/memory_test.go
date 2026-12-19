package hostops

import (
	"errors"
	"testing"
)

// The kernel's MemAvailable estimate is the host's available memory, in
// bytes; anything else leaves it unknown.
func TestMemoryAvailableReadsTheKernelsEstimate(t *testing.T) {
	t.Parallel()
	meminfo := "MemTotal:       32617860 kB\nMemFree:         1204496 kB\nMemAvailable:   20971520 kB\nBuffers:          123 kB\n"
	cases := []struct {
		name string
		goos string
		out  string
		err  error
		want int64
	}{
		{"linux", "linux", meminfo, nil, 20971520 * 1024},
		{"not linux", "darwin", meminfo, nil, 0},
		{"unreadable", "linux", "", errors.New("cat: /proc/meminfo: No such file"), 0},
		{"no estimate", "linux", "MemTotal: 32617860 kB\n", nil, 0},
		{"garbled", "linux", "MemAvailable: lots kB\n", nil, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var ran []string
			d := Deps{Exec: func(name string, args ...string) (string, error) {
				ran = append(ran, name)
				return c.out, c.err
			}}
			if got := d.memoryAvailable(c.goos); got != c.want {
				t.Errorf("memory available %d, want %d (ran %v)", got, c.want, ran)
			}
		})
	}
	if got := (Deps{}).memoryAvailable("linux"); got != 0 {
		t.Errorf("no runner read %d", got)
	}
}
