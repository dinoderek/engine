package controlrun

import (
	"testing"

	"github.com/dinoderek/engine/internal/control"
)

func TestPriorTaskBranchUsesNewestRecordOrStartedLegacyAttempt(t *testing.T) {
	item := control.Item{ID: "t3"}
	current := control.Attempt{ID: "a8", Item: item.ID}
	older := control.Attempt{ID: "a4", Item: item.ID, Window: "@1", Branch: "engine/p2-t3"}
	newer := control.Attempt{ID: "a5", Item: item.ID, Window: "@2", Branch: "engine/p2-t3-2"}
	legacy := control.Attempt{ID: "a6", Item: item.ID, Window: "@3"}
	refused := control.Attempt{ID: "a7", Item: item.ID, Reason: control.EndRefused}
	later := control.Attempt{ID: "a9", Item: item.ID, Window: "@4", Branch: "engine/p2-t3-3"}
	for _, tt := range []struct {
		name     string
		attempts []control.Attempt
		want     string
	}{
		{"newest recorded branch", []control.Attempt{older, newer, legacy, refused, current, later}, newer.Branch},
		{"legacy attempt opened a window", []control.Attempt{legacy, refused, current, later}, "task/demo-3"},
		{"no earlier branch or window", []control.Attempt{refused, current, later}, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			store := seeded(t, []control.Item{item}, tt.attempts)
			inTx(t, store, func(tx *control.Tx) {
				if got := priorTaskBranch(tx, current, "task/demo-3"); got != tt.want {
					t.Errorf("prior branch %q, want %q", got, tt.want)
				}
			})
		})
	}
}
