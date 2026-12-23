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
		{"task edit t3 --version 1 --title x --plan p9", "cannot change --plan"},
		{"plan edit p2 --version 1 --priority P1 --state done", "cannot change --state"},
	} {
		if _, err := Parse(strings.Fields(tc.args), e); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", tc.args, err, tc.want)
		}
	}
}
