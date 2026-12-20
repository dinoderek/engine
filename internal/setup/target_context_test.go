package setup

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/harness"
)

func TestSetupCleanupCommandCanRunAfterInterrupt(t *testing.T) {
	t.Parallel()
	ctx, stop := context.WithCancel(context.Background())
	stop()
	target := stepTarget{&runner{t: target{ctx: ctx}}}
	op := harness.SetupCommand{Operation: "restore test fixture", Line: "printf restored", Limit: time.Second}
	if _, err := target.Run(op); !errors.Is(err, context.Canceled) {
		t.Fatalf("ordinary command ignored cancellation: %v", err)
	}
	op.Cleanup = true
	if got, err := target.Run(op); err != nil || got.Code != 0 || got.Out != "restored" {
		t.Fatalf("cleanup returned %+v, %v", got, err)
	}
}
