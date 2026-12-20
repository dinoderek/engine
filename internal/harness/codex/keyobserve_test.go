package codex

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/session"
)

func TestKeyedTurnAuthenticationUsesTypedProviderFailure(t *testing.T) {
	t.Parallel()
	st := session.HarnessState{State: session.StateWaiting, TurnID: "turn-a", At: time.Unix(1001, 0)}
	for _, tc := range []struct {
		info, status, wantAuth, wantState string
	}{
		{`"unauthorized"`, "failed", session.KeyAuthRejected, session.StateWaiting},
		{`{"responseStreamConnectionFailed":{"httpStatusCode":401}}`, "failed", session.KeyAuthRejected, session.StateWaiting},
		{`{"responseTooManyFailedAttempts":{"httpStatusCode":403}}`, "failed", session.KeyAuthRejected, session.StateWaiting},
		{`{"responseStreamConnectionFailed":{"httpStatusCode":429}}`, "failed", "", session.StateLimited},
		{`"usageLimitExceeded"`, "failed", "", session.StateLimited},
		{`null`, "completed", session.KeyAuthAccepted, session.StateWaiting},
	} {
		turn := strings.NewReplacer(`"usageLimitExceeded"`, tc.info, `"failed"`, `"`+tc.status+`"`).Replace(failedCodexTurn)
		got, ok := keyedProbe(json.RawMessage(turn), st, time.Unix(899, 0))
		if !ok || got.State != tc.wantState || got.KeyAuth != tc.wantAuth {
			t.Errorf("%s %s => %+v, want state %q and auth %q", tc.info, tc.status, got, tc.wantState, tc.wantAuth)
		}
		got, _ = keyedProbe(json.RawMessage(turn), st, time.Unix(901, 0))
		if got.State != session.StateWaiting || got.KeyAuth != "" {
			t.Errorf("pre-spawn turn => %+v", got)
		}
	}
}
