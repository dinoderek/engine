package codex

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/session"
)

func TestKeyedTurnAuthenticationUsesTypedProviderFailure(t *testing.T) {
	st := session.HarnessState{State: session.StateWaiting, TurnID: "turn-a", At: time.Unix(1001, 0)}
	for _, tc := range []struct {
		info, status, want string
	}{
		{`"unauthorized"`, "failed", session.KeyAuthRejected},
		{`{"responseStreamConnectionFailed":{"httpStatusCode":401}}`, "failed", session.KeyAuthRejected},
		{`{"responseTooManyFailedAttempts":{"httpStatusCode":403}}`, "failed", session.KeyAuthRejected},
		{`{"responseStreamConnectionFailed":{"httpStatusCode":429}}`, "failed", ""},
		{`"usageLimitExceeded"`, "failed", ""},
		{`null`, "completed", session.KeyAuthAccepted},
	} {
		turn := strings.NewReplacer(`"usageLimitExceeded"`, tc.info, `"failed"`, `"`+tc.status+`"`).Replace(failedCodexTurn)
		if got := keyedTurnAuth(json.RawMessage(turn), st, time.Unix(899, 0)); got != tc.want {
			t.Errorf("%s %s => %q, want %q", tc.info, tc.status, got, tc.want)
		}
		if got := keyedTurnAuth(json.RawMessage(turn), st, time.Unix(901, 0)); got != "" {
			t.Errorf("pre-spawn turn => %q", got)
		}
	}
}
