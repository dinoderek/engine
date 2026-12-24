package control

import (
	"fmt"
	"strings"
)

const reasonKeyMove = "key-move-incompatible"

func (s Service) checkMoveTarget(fleet HostStatus, at Attempt, move MoveRequest) error {
	if at.APIKeyName == "" {
		if move.Host != "" {
			return knownHost(fleet, move.Host)
		}
		return nil
	}
	if move.Harness != "" && move.Harness != at.Harness {
		return keyMoveProblem("api key %q on host %s is pinned to harness %q; cannot move to %q", at.APIKeyName, at.Host, at.Harness, move.Harness)
	}
	if fleet.At.IsZero() {
		return keyMoveProblem("cannot move api key %q off %s: the coordinator has not read readiness", at.APIKeyName, at.Host)
	}
	var reasons []string
	for _, h := range fleet.Hosts {
		if move.Host != "" && h.Name != move.Host || move.Host == "" && h.Name == at.Host {
			continue
		}
		why := s.keyMoveWait(h, at)
		if why == "" {
			return nil
		}
		reasons = append(reasons, h.Name+": "+why)
	}
	if len(reasons) == 0 {
		reasons = append(reasons, "no other host is configured")
		if move.Host != "" {
			reasons = []string{move.Host + " is not configured"}
		}
	}
	return keyMoveProblem("cannot move api key %q from %s: %s", at.APIKeyName, at.Host, strings.Join(reasons, "; "))
}

func (s Service) keyMoveWait(host HostRow, at Attempt) string {
	if s.CheckAPIKeyHost == nil {
		return "no fleet key declarations available"
	}
	if err := s.CheckAPIKeyHost(at.APIKeyName, at.Harness, host.Name); err != nil {
		return err.Error()
	}
	if host.Unreachable != "" {
		return "host is unreadable"
	}
	for _, key := range host.APIKeys {
		if key.Name == at.APIKeyName && key.Harness == at.Harness {
			if key.Ready {
				return ""
			}
			if key.Reason != "" {
				return key.Reason
			}
			return "host reports the key is unready"
		}
	}
	return "host does not advertise readiness for the key and harness"
}

func keyMoveProblem(format string, args ...any) error {
	return &Problem{Status: 409, Reason: reasonKeyMove, Message: fmt.Sprintf(format, args...)}
}

// describeWait sets a task's status to why the latest pass did not start it,
// else, on a named key, to where that key runs it and how.
func (s Service) describeWait(tx *Tx, item *Item) {
	if item.Kind != "task" {
		return
	}
	if s.PlacementWait != nil {
		if why := s.PlacementWait(*item); why != "" && Root(tx, *item).Coordinating {
			item.Status = why
			return
		}
	}
	at := tx.attempt(item.Attempt)
	if at.APIKeyName == "" {
		return
	}
	location := fmt.Sprintf("api key %q on %s", at.APIKeyName, at.Host)
	switch {
	case item.Status != "":
		item.Status += " (" + location + ")"
	case at.APIKeyRejected:
		item.Status = fmt.Sprintf("API rejected the credential (%s)", location)
	case at.Reason == EndRefused && at.Refusal != "":
		item.Status = fmt.Sprintf("refused (%s): %s", location, at.Refusal)
	case at.State != "ended":
		item.Status = fmt.Sprintf("%s (%s)", item.State, location)
	}
}
