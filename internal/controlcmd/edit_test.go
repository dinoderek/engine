package controlcmd

import (
	"strings"
	"testing"
)

func TestAnEditRefusesFlagsThatChangeNoField(t *testing.T) {
	e, _ := environment(t)
	for _, tc := range []struct{ args, want string }{
		{"task edit t3 --version 1", "at least one field"},
		{"task edit t3 --version 1 --pin-reason why", "requires --harness"},
		{"task edit t3 --alone --plan p9", "cannot be combined"},
		{"plan edit p2 --version 1 --priority P1 --state done", "cannot change --state"},
	} {
		if _, err := Parse(strings.Fields(tc.args), e); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", tc.args, err, tc.want)
		}
	}
}

func TestTaskPlanEditFlags(t *testing.T) {
	e, _ := environment(t)
	for _, f := range []string{"--plan p9", "--alone"} {
		r, err := Parse(strings.Fields("task edit t3 "+f+" --title revised --tier deep"), e)
		if err != nil || r.Item.Title != "revised" || r.Item.Tier != "deep" || len(r.Set) != 3 || r.Set[0] != strings.TrimPrefix(strings.Fields(f)[0], "--") || (f == "--alone") != (r.Item.Plan == "") {
			t.Fatalf("%s: %+v %v", f, r, err)
		}
	}
	for _, f := range []string{"task edit t3 --plan=", "task edit t3 --alone=false", "plan edit p2 --plan p3", "plan edit p2 --alone"} {
		if _, err := Parse(strings.Fields(f), e); err == nil {
			t.Errorf("accepted %s", f)
		}
	}
}
