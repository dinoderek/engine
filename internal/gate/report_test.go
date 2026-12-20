package gate

import (
	"reflect"
	"testing"
)

// A key's text reads back as the same key, separators and escapes in its
// lane and name included.
func TestKeyTextRoundTrips(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		key  Key
		text string
	}{
		{Key{Kind: KindRun}, "run"},
		{Key{Kind: KindLane, Name: "unit"}, "lane:unit"},
		{Key{Kind: KindLane, Name: "a:b"}, `lane:a\:b`},
		{Key{Kind: KindPackage, Lane: "unit", Name: "internal/cli"}, "package:unit:internal/cli"},
		{Key{Kind: KindTest, Lane: "unit", Name: "internal/cli TestRun/sub"}, "test:unit:internal/cli TestRun/sub"},
		{Key{Kind: KindTest, Lane: `l:\`, Name: `pkg Test/a:b\c::`}, `test:l\:\\:pkg Test/a\:b\\c\:\:`},
	} {
		if got := c.key.String(); got != c.text {
			t.Errorf("%+v reads %q, want %q", c.key, got, c.text)
		}
		back, err := ParseKey(c.text)
		if err != nil || !reflect.DeepEqual(back, c.key) {
			t.Errorf("%q parses to %+v, %v; want %+v", c.text, back, err, c.key)
		}
	}
}

// ParseKey refuses text no key writes.
func TestParseKeyRefusesMalformedText(t *testing.T) {
	t.Parallel()
	for _, text := range []string{"", "file:unit:x", "run:x", "lane", "lane:", "lane:a:b", "package:unit", "package::x", "test:unit:",
		"test:unit:a:b", `lane:a\b`, `lane:a\`, "RUN"} {
		if k, err := ParseKey(text); err == nil {
			t.Errorf("%q parses to %+v", text, k)
		}
	}
}

// Median and the lower quartile interpolate between sorted values.
func TestMedianAndLowerQuartile(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		values         []float64
		median, assert float64
	}{
		{nil, 0, 0},
		{[]float64{7}, 7, 7},
		{[]float64{5, 1, 4, 2, 3}, 3, 2},
		{[]float64{4, 1, 3, 2}, 2.5, 1.75},
	} {
		if got := Median(c.values); got != c.median {
			t.Errorf("median of %v: %g, want %g", c.values, got, c.median)
		}
		if got := LowerQuartile(c.values); got != c.assert {
			t.Errorf("lower quartile of %v: %g, want %g", c.values, got, c.assert)
		}
	}
}

// A straggler is over both twice its prior lower quartile and that
// quartile plus a second, with at least five earlier measurements.
func TestStragglers(t *testing.T) {
	t.Parallel()
	tens := baseline(key(testKey), 10, 10, 10, 10, 10)
	halves := baseline(key(testKey), 0.5, 0.5, 0.5, 0.5, 0.5)
	cases := []struct {
		name    string
		now     float64
		history []map[Key]float64
		rules   Rules
		want    bool
	}{
		{name: "exactly twice the quartile", now: 20, history: tens},
		{name: "just over twice the quartile", now: 20.01, history: tens, want: true},
		{name: "twice the quartile but exactly a second over it", now: 1.5, history: halves},
		{name: "twice the quartile and just over a second over it", now: 1.51, history: halves, want: true},
		{name: "over a second but under twice the quartile", now: 19, history: tens},
		{name: "four earlier measurements", now: 100, history: tens[:4]},
		{name: "five earlier measurements, one run without it", now: 100,
			history: append(tens, map[Key]float64{key(runKey): 3}), want: true},
		{name: "only the run's history window counts", now: 100, history: tens, rules: Rules{HistoryRuns: ptr(4)}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			got := Stragglers(map[Key]float64{key(testKey): c.now}, c.history, c.rules.Limits())
			if (len(got) > 0) != c.want {
				t.Fatalf("stragglers %+v, want one: %v", got, c.want)
			}
		})
	}
}

// Stragglers name every straggling measurement, beyond drift's caps, by
// kind, then most times their reference, then lane and name, with their
// reference and how many runs gave it.
func TestStragglersComeByKindThenRatio(t *testing.T) {
	t.Parallel()
	var history []map[Key]float64
	now := map[Key]float64{key(runKey): 30, key(unitKey): 9}
	for range 5 {
		h := map[Key]float64{key(runKey): 10, key(unitKey): 10}
		for i := range MaxTestHints + 5 {
			h[Key{Kind: KindTest, Lane: "unit", Name: string(rune('a' + i))}] = 1
		}
		history = append(history, h)
	}
	for i := range MaxTestHints + 5 {
		now[Key{Kind: KindTest, Lane: "unit", Name: string(rune('a' + i))}] = float64(3 + i%2)
	}
	got := Stragglers(now, history, Defaults())
	if len(got) != MaxTestHints+6 {
		t.Fatalf("%d stragglers, want every test and the run: %+v", len(got), got)
	}
	if got[0] != (Straggler{Key: key(runKey), Seconds: 30, Reference: 10, Runs: 5}) {
		t.Errorf("first straggler %+v", got[0])
	}
	if got[1].Name != "b" || got[2].Name != "d" || got[len(got)-1].Name != "o" || got[len(got)-1].Seconds != 3 {
		t.Errorf("tests are not ordered by ratio, then name: %+v", got[1:])
	}
}
