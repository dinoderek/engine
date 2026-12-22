package controlcmd

import (
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
)

func TestFollowUpFlags(t *testing.T) {
	t.Parallel()
	args := []string{"follow-up", "t1", "--title", "Fix", "--fingerprint", "parser", "--body-file", "-", "--version", "2"}
	r, err := Parse(args, Env{In: strings.NewReader("card")})
	if err != nil || r.FollowUp.Body != "card" || r.FollowUp.Blocking || r.Key == "" {
		t.Fatalf("%+v %v", r, err)
	}
	for _, bad := range [][]string{args[:1], args[:8], args, append(args, "--repo", "r2"), {"repo", "follow-ups", "r1", "yes"}} {
		if _, err := Parse(bad, Env{In: strings.NewReader(strings.Repeat("x", control.MaxRepairBody+1))}); err == nil {
			t.Fatalf("accepted %v", bad)
		}
	}
}
