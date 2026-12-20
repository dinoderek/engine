package gate

import "testing"

func TestAJudgementsText(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		j    Judgement
		want string
	}{
		{Judgement{Baseline: 4}, "no drift (4 baseline runs)"},
		{Judgement{Baseline: 5}, "no drift"},
		{Judgement{Drift: []Drift{{Kind: KindRun, Seconds: 150, Baseline: 100}, {Kind: KindLane, Name: "unit", Seconds: 50, Baseline: 100},
			{Kind: KindTest, Lane: "unit", Name: "p TestX", Seconds: 3, Baseline: 2}}}, "drift: run +50%, lane unit -50%, test unit/p TestX +50%"},
	} {
		if got := c.j.Text(nil, 0); got != c.want {
			t.Errorf("%+v: %q, want %q", c.j, got, c.want)
		}
	}
}
