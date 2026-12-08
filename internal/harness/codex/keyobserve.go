package codex

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/dinoderek/engine/internal/session"
)

// keyedTurnAuth uses the app server's typed error metadata from a real turn.
// Provider response text may contain credential material, so it is ignored.
func keyedTurnAuth(data json.RawMessage, st session.HarnessState, spawned time.Time) string {
	t, ok := latestFinishedTurn(data, st)
	if !ok || t.StartedAt < spawned.Unix() || st.At.Before(spawned) {
		return ""
	}
	if st.TurnID == "" && st.State == session.StateWorking && *t.CompletedAt < st.At.Unix() {
		return ""
	}
	switch {
	case t.Status == "completed":
		return session.KeyAuthAccepted
	case t.Status == "failed" && authRejected(t.Error.Info):
		return session.KeyAuthRejected
	}
	return ""
}

func authRejected(info json.RawMessage) bool {
	if string(info) == `"unauthorized"` {
		return true
	}
	var details map[string]struct {
		Status int `json:"httpStatusCode"`
	}
	if json.Unmarshal(info, &details) != nil {
		return false
	}
	for _, code := range []string{"httpConnectionFailed", "responseStreamConnectionFailed", "responseStreamDisconnected", "responseTooManyFailedAttempts"} {
		status := details[code].Status
		if status == http.StatusUnauthorized || status == http.StatusForbidden {
			return true
		}
	}
	return false
}
