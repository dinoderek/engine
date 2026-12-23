package control

import "strings"

// PinDecision records a change to a card's backend. An empty harness
// restores automatic placement. The update carries the operator and time.
type PinDecision struct {
	Harness string `json:"harness,omitempty"`
	Reason  string `json:"reason"`
}

// cardPinReason checks changes to persisted plan and task pins. Ordinary
// edits can keep legacy pins without supplying a new decision.
func cardPinReason(a Actor, before, after, reason string) (string, error) {
	if before == after {
		if reason != "" {
			return "", problem(400, "--pin-reason requires a change to the card's harness")
		}
		return "", nil
	}
	if err := operator(a); err != nil {
		return "", err
	}
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return "", problem(400, "adding, changing or clearing a harness pin requires --pin-reason")
	}
	return reason, nil
}

func pinFields(r Request) error {
	if r.PinReason != "" && r.Op != "create" && r.Op != "edit" && r.Op != "do" {
		return problem(400, "--pin-reason is only for plan and task creation or edits")
	}
	return nil
}
