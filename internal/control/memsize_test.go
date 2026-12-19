package control

import "testing"

func TestMemorySizeUsesTheLargestUnit(t *testing.T) {
	t.Parallel()
	for n, want := range map[int64]string{1: "1 B", 1023: "1023 B", 1024: "1.0 KiB", 1536 << 10: "1.5 MiB", 5 << 30: "5.0 GiB", 3 << 40: "3.0 TiB", 2048 << 40: "2048.0 TiB"} {
		if got := MemorySize(n); got != want {
			t.Errorf("%d: %q, want %q", n, got, want)
		}
	}
}
