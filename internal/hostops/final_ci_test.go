package hostops

import (
	"context"
	"errors"
	"fmt"
	"github.com/dinoderek/engine/internal/session"
	"strings"
	"testing"
	"time"
)

func TestFinalCIOnlyConfirmsPendingAtBoundTip(t *testing.T) {
	t.Parallel()
	head := strings.Repeat("b", 40)
	r := MergeRequest{Repo: "org/repo", PR: 1, Head: head, Plan: &PlanMerge{Branch: "candidate", Tip: head, Checks: []string{"gate"}}}
	for _, tc := range []struct {
		status, conclusion, head, name string
		pending                        bool
	}{
		{"IN_PROGRESS", "", head, "gate", true},
		{"COMPLETED", "SUCCESS", head, "gate", false},
		{"COMPLETED", "FAILURE", head, "gate", false},
		{"COMPLETED", "SKIPPED", head, "gate", false},
		{"IN_PROGRESS", "", head, "other", false},
		{"IN_PROGRESS", "", "moved", "gate", false},
		{"", "", head, "gate", false},
		{"timeout", "", head, "gate", false},
	} {
		d := Deps{RunWithin: func(_ context.Context, limit time.Duration) session.RunFunc {
			if limit <= 0 || limit > time.Minute {
				t.Fatal(limit)
			}
			return func(_ string, _ []string, name string, args ...string) (string, error) {
				if name != "gh" || args[1] != "view" {
					t.Fatalf("unexpected %s %v", name, args)
				}
				if args[0] == "repo" {
					return "main", nil
				}
				if tc.status == "timeout" {
					return "", context.DeadlineExceeded
				}
				return fmt.Sprintf(`{"state":"OPEN","baseRefName":"main","headRefName":"candidate","headRepository":{"name":"repo"},"headRepositoryOwner":{"login":"org"},"headRefOid":%q,"statusCheckRollup":[{"name":%q,"status":%q,"conclusion":%q}]}`, tc.head, tc.name, tc.status, tc.conclusion), nil
			}
		}}
		got, err := FinalCI(d, r)
		if got != tc.pending || errors.Is(err, context.DeadlineExceeded) != (tc.status == "timeout") {
			t.Errorf("%+v: %v %v", tc, got, err)
		}
	}
}
