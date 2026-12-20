package ui

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

// Gate runs are submitted by executions and read through the token-gated
// CLI only: the dashboard forwards neither operation.
func TestTheDashboardForwardsNoGateOperation(t *testing.T) {
	t.Parallel()
	rc := &recorder{aggregates: true}
	up := newUpstream(rc, time.Now, nil)
	for _, op := range []string{"gate-submit", "gate-runs"} {
		if _, err := up.call(context.Background(), control.Request{Op: op, ID: "r1"}); err == nil || !strings.Contains(err.Error(), "not a dashboard read") {
			t.Errorf("%s: %v", op, err)
		}
	}
}
