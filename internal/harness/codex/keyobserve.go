package codex

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/dinoderek/engine/internal/harness"
	"github.com/dinoderek/engine/internal/session"
)

// keyedProbe reads typed authentication and quota results from the keyed
// turn. Provider messages may contain credentials and are ignored.
func keyedProbe(data json.RawMessage, st session.HarnessState, spawned time.Time) (harness.State, bool) {
	out := harness.State{State: st.State}
	if st.State == session.StateEnded {
		out.State = ""
	}
	if st.State == session.StateLimited {
		out.ResetsAt = st.ResetsAt
	}
	if t, ok := latestKeyedTurn(data, st, spawned); ok {
		out = keyedTurnState(t, out)
	}
	return out, out.State != "" || out.KeyAuth != ""
}

func latestKeyedTurn(data json.RawMessage, st session.HarnessState, spawned time.Time) (observedTurn, bool) {
	t, ok := latestFinishedTurn(data, st)
	if !ok || t.StartedAt < spawned.Unix() || st.At.Before(spawned) {
		return observedTurn{}, false
	}
	return t, st.TurnID != "" || st.State != session.StateWorking || *t.CompletedAt >= st.At.Unix()
}

func keyedTurnState(t observedTurn, out harness.State) harness.State {
	switch t.Status {
	case "completed":
		out.KeyAuth = session.KeyAuthAccepted
	case "failed":
		info, status := string(t.Error.Info), providerStatus(t.Error.Info)
		switch {
		case info == `"unauthorized"` || status == http.StatusUnauthorized || status == http.StatusForbidden:
			out.KeyAuth = session.KeyAuthRejected
			if out.State != "" {
				out.State, out.ResetsAt = session.StateWaiting, 0
			}
		case info == `"usageLimitExceeded"` || info == `"rateLimitExceeded"` || status == http.StatusTooManyRequests:
			out.State = session.StateLimited
		}
	}
	return out
}

func providerStatus(info json.RawMessage) int {
	var details map[string]struct {
		Status int `json:"httpStatusCode"`
	}
	if json.Unmarshal(info, &details) == nil {
		for _, code := range []string{"httpConnectionFailed", "responseStreamConnectionFailed", "responseStreamDisconnected", "responseTooManyFailedAttempts"} {
			if status := details[code].Status; status != 0 {
				return status
			}
		}
	}
	return 0
}
