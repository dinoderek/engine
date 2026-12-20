package gate

import "testing"

// A judgement reads as its verdict, its reasons and each drift, or no drift.
func TestAJudgementsText(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		j    Judgement
		want string
	}{
		{Judgement{Verdict: Quiet}, "quiet, no drift"},
		{Judgement{Verdict: Contended, Reasons: []string{"a", "b"}}, "contended (a; b), no drift"},
		{Judgement{Verdict: Quiet, Drift: []Drift{{Kind: KindRun, Seconds: 150, Baseline: 100}, {Kind: KindLane, Name: "unit", Seconds: 50, Baseline: 100},
			{Kind: KindTest, Lane: "unit", Name: "p TestX", Seconds: 3, Baseline: 2}}}, "quiet, drift: run +50%, lane unit -50%, test unit/p TestX +50%"},
	} {
		if got := c.j.Text(); got != c.want {
			t.Errorf("%+v: %q, want %q", c.j, got, c.want)
		}
	}
}
