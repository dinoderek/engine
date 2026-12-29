package controlcmd

import (
	"github.com/dinoderek/engine/internal/control"
	"strings"
	"testing"
)

func TestCheckpointsAndCIWaitCarryNoMergeApproval(t *testing.T) {
	t.Parallel()
	head := strings.Repeat("d", 40)
	env := Env{Getenv: func(string) string { return "" }}
	for _, op := range []string{"checkpoint", "final-wait"} {
		args := []string{"task", op, "t9", "--request-key", "check"}
		if op == "final-wait" {
			args = append(args, "--pr", "url", "--head", head)
		}
		r, err := Parse(args, env)
		if err != nil || r.ID != "t9" || r.Op != op || r.Key != "check" || !strings.Contains(Usage, "engine task "+op) {
			t.Fatalf("%+v %v", r, err)
		}
		if op == "final-wait" && (r.Merge == nil || *r.Merge != (control.MergeRequest{PR: "url", Head: head})) {
			t.Fatal(r.Merge)
		}
		args[0] = "plan"
		if _, err = Parse(args, env); err == nil {
			t.Fatal("accepted a plan")
		}
	}
}
