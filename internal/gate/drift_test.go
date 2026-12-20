package gate

import (
	"reflect"
	"testing"
)

// The measurements these tests judge: the run, the unit lane, a package
// and a test.
const (
	runKey  = "run"
	unitKey = "unit"
	pkgKey  = "package"
	testKey = "test"
)

// key is the measurement a name above stands for.
func key(name string) Key {
	return map[string]Key{runKey: {Kind: KindRun}, unitKey: {Kind: KindLane, Name: "unit"},
		pkgKey: {Kind: KindPackage, Lane: "unit", Name: "internal/cli"}, testKey: {Kind: KindTest, Lane: "unit", Name: "internal/cli TestRun"}}[name]
}

// baseline is one measure map per value, newest first, each holding key.
func baseline(k Key, values ...float64) []map[Key]float64 {
	out := make([]map[Key]float64, len(values))
	for i, v := range values {
		out[i] = map[Key]float64{k: v}
	}
	return out
}

func TestDrifts(t *testing.T) {
	t.Parallel()
	steady := baseline(key(runKey), 100, 101, 99, 100, 102)
	noisy := baseline(key(runKey), 60, 140, 80, 120, 100)
	cases := []struct {
		name    string
		now     float64
		history []map[Key]float64
		rules   Rules
		want    bool
	}{
		{name: "up beyond the spread", now: 130, history: steady, want: true},
		{name: "down beyond the spread", now: 70, history: steady, want: true},
		{name: "under the threshold", now: 115, history: steady},
		{name: "past the threshold but inside a noisy spread", now: 130, history: noisy},
		{name: "too few baseline runs", now: 130, history: steady[:4]},
		{name: "under the floor before and after", now: 1.9, history: baseline(key(runKey), 1, 1, 1, 1, 1)},
		{name: "a threshold from the record", now: 130, history: steady, rules: Rules{DriftPercent: ptr(50.0)}},
		{name: "a history window from the record", now: 130, history: steady[:3], rules: Rules{HistoryRuns: ptr(3)}},
		{name: "a history window counts the newest runs only", now: 130,
			history: append(baseline(key(runKey), 130, 129, 131), steady...), rules: Rules{HistoryRuns: ptr(3)}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			got := Drifts(map[Key]float64{key(runKey): c.now}, c.history, c.rules.Limits())
			if (len(got) > 0) != c.want {
				t.Fatalf("drift %+v, want drift: %v", got, c.want)
			}
			if c.want && (got[0].Seconds != c.now || got[0].Baseline != quantile(valuesOf(c.history, c.rules.Limits().History), baselineQuantile) || got[0].Kind != KindRun) {
				t.Errorf("drift %+v", got[0])
			}
		})
	}
}

func valuesOf(history []map[Key]float64, n int) []float64 {
	var out []float64
	for _, h := range history[:min(n, len(history))] {
		out = append(out, h[key(runKey)])
	}
	return out
}

// Tests are hints: named after the drift they explain, never alone, and
// at most MaxTestHints of them, after at most MaxDrift others.
func TestTestsAreHints(t *testing.T) {
	t.Parallel()
	history := make([]map[Key]float64, 5)
	now := map[Key]float64{key(runKey): 100, key(pkgKey): 60, key(testKey): 30}
	for i := range history {
		history[i] = map[Key]float64{key(runKey): 100, key(pkgKey): 30, key(testKey): 10}
	}
	for i := range MaxTestHints + 2 {
		k := Key{Kind: KindTest, Lane: "unit", Name: string(rune('a' + i))}
		now[k] = 15 + float64(i)
		for _, h := range history {
			h[k] = 10
		}
	}
	got := Drifts(now, history, Defaults())
	if len(got) != 1+MaxTestHints || got[0].Kind != KindPackage || got[1].Key() != key(testKey) {
		t.Errorf("drift %+v: want the package, then the %d tests furthest moved, %s first", got, MaxTestHints, key(testKey).Name)
	}
	for i := range MaxDrift {
		k := Key{Kind: KindPackage, Lane: "unit", Name: string(rune('A' + i))}
		now[k] = 60
		for _, h := range history {
			h[k] = 30
		}
	}
	if got = Drifts(now, history, Defaults()); len(got) != MaxDrift+MaxTestHints || got[MaxDrift].Kind != KindTest {
		t.Errorf("%d drifting packages: %d drift, want %d packages and %d tests", MaxDrift+1, len(got), MaxDrift, MaxTestHints)
	}
	for k := range now {
		if k.Kind == KindPackage {
			delete(now, k)
		}
	}
	if got = Drifts(now, history, Defaults()); got != nil {
		t.Errorf("tests alone: %+v, want no drift", got)
	}
}

// Key is the measurement a drift names.
func (d Drift) Key() Key { return Key{Kind: d.Kind, Lane: d.Lane, Name: d.Name} }

func TestMeasures(t *testing.T) {
	t.Parallel()
	rec := Record{Run: Run{Seconds: 90, Result: Pass},
		Lanes:    []Lane{{Name: "lint", Seconds: 90, Result: Pass}, {Name: "unit", Seconds: 80, Result: Pass}, {Name: "race", Seconds: 70, Result: Skip}},
		Packages: []Package{{Lane: "unit", Name: "internal/cli", Seconds: 40, Result: Pass}, {Lane: "unit", Name: "internal/ui", Seconds: 9, Result: Fail}},
		Tests:    []Test{{Lane: "unit", Name: "internal/cli TestRun", Seconds: 3, Result: Pass}, {Lane: "lint", Name: "x T", Seconds: 3, Result: Pass}}}
	all := map[Key]float64{key(runKey): 90, {Kind: KindLane, Name: "lint"}: 90, key(unitKey): 80, key(pkgKey): 40, key(testKey): 3,
		{Kind: KindTest, Lane: "lint", Name: "x T"}: 3}
	if got := Measures(rec, Defaults()); !reflect.DeepEqual(got, all) {
		t.Errorf("every lane:\n got %v\nwant %v", got, all)
	}
	counted := map[Key]float64{key(runKey): 80, key(unitKey): 80, key(pkgKey): 40, key(testKey): 3}
	if got := Measures(rec, Rules{Lanes: []string{"unit"}}.Limits()); !reflect.DeepEqual(got, counted) {
		t.Errorf("counted lanes:\n got %v\nwant %v", got, counted)
	}
	if got := Measures(rec, Rules{Lanes: []string{"e2e"}}.Limits()); len(got) != 0 {
		t.Errorf("no counted lane ran: %v", got)
	}
}

// A measured run's own seconds are its run measurement; counting only some
// lanes takes the longest of them instead.
func TestMeasuresOfAMeasuredRun(t *testing.T) {
	t.Parallel()
	rec := Record{Run: Run{Seconds: 12, Result: Pass},
		Lanes: []Lane{{Name: "a", Seconds: 8, Result: Pass}, {Name: "b", Seconds: 5, Result: Pass}, {Name: "c", Seconds: 4, Result: Pass}}}
	if got := Measures(rec, Defaults())[key(runKey)]; got != 12 {
		t.Errorf("every lane: run %v, want 12", got)
	}
	if got := Measures(rec, Rules{Lanes: []string{"b", "c"}}.Limits())[key(runKey)]; got != 5 {
		t.Errorf("lanes b and c: run %v, want 5", got)
	}
}

func TestJudge(t *testing.T) {
	t.Parallel()
	rec := Record{Run: judgedRun(), Lanes: []Lane{{Name: "unit", Seconds: 300, Result: Pass}}}
	history := baseline(key(runKey), 100, 101, 99, 100, 102)
	got := Judge(rec, history, Defaults())
	if got.Baseline != 5 || len(got.Drift) != 1 || got.Drift[0].Kind != KindRun {
		t.Errorf("a passing run: %+v", got)
	}
	rec.Run.Result = Fail
	if got = Judge(rec, history, Defaults()); got.Drift != nil {
		t.Errorf("a failed run: %+v", got)
	}
}

func TestLowerQuartile(t *testing.T) {
	t.Parallel()
	for n, want := range map[int]float64{1: 1, 2: 1.25, 4: 1.75, 5: 2, 20: 5.75} {
		values := make([]float64, n)
		for i := range values {
			values[i] = float64(n - i)
		}
		if got := quantile(values, baselineQuantile); got != want {
			t.Errorf("%d values: %v want %v", n, got, want)
		}
	}
}
func TestSlowHistory(t *testing.T) {
	t.Parallel()
	k := key(runKey)
	history := baseline(k, 160, 160, 160, 160, 160, 160, 160, 160, 100, 100, 100, 100, 100, 100, 100, 100, 100, 100, 100, 100)
	for _, v := range []float64{70, 100, 130} {
		got := Drifts(map[Key]float64{k: v}, history, Defaults())
		if v == 100 && len(got) != 0 || v != 100 && (len(got) != 1 || got[0].Baseline != 100 || got[0].Change() != (v-100)/100) {
			t.Errorf("%v: %+v", v, got)
		}
	}
}
