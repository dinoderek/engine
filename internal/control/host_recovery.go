package control

import (
	"cmp"
	"fmt"
	"slices"
	"time"
)

// RecoveryPause is the recovery incident a host's pause was set for: its
// ID, and the cause and generation it is keyed by. Only recovery lifts that
// pause; the operator's own pause, resume or move off the host takes it
// over (setPaused), so recovery never lifts a pause the operator holds.
type RecoveryPause struct {
	Incident   string `json:"incident"`
	Cause      string `json:"cause"`
	Generation string `json:"generation,omitempty"`
}

// Who holds a host's pause, as a host status row shows it.
const (
	PausedByOperator = "operator"
	PausedByRecovery = "recovery"
)

// PausedBy is who holds the host's pause, or empty when it is not paused.
func (h HostRecord) PausedBy() string {
	switch {
	case !h.Paused:
		return ""
	case h.Recovery != nil:
		return PausedByRecovery
	}
	return PausedByOperator
}

// hostOps are recovery's transitions of a host, which take the host as
// their ID: its own pause, and lifting it.
var hostOps = []string{"recovery-pause", "recovery-unpause"}

// recoveryHostPause is recovery's pause of the host r names, or its lift,
// for the incident r.Transition.Pause names. A pause sets nothing on a host
// already paused: an operator's pause stays theirs, and recovery's own
// stays with the incident that set it. A lift clears only the pause that
// incident set, never an operator's or another incident's. A pause is for
// an open incident of that host only: closing it lifts the pause in the
// same write (liftRecoveryPause), so none outlives it. Either tells the
// operator what changed, once; applied again under its key, it replays.
func (s Service) recoveryHostPause(tx *Tx, r Request) (Response, error) {
	own := r.Transition.Pause
	if r.ID == "" || own == nil || own.Incident == "" || own.Cause == "" {
		return Response{}, problem(400, "%s names a host and the incident it is for", r.Op)
	}
	if err := identifiers(r.ID, own.Incident, own.Cause, own.Generation); err != nil {
		return Response{}, err
	}
	rec, now := tx.Host(r.ID), s.now()
	if r.Op == "recovery-pause" {
		if inc, ok := tx.Incident(own.Incident); !ok || inc.State == IncidentClosed || inc.Class != "host" || inc.Host != r.ID || inc.Target != "" {
			return Response{}, problem(409, "incident %s is no open host incident of %s", own.Incident, r.ID)
		}
		if rec.TakenOver == own.Incident {
			return Response{}, problem(409, "the operator took over incident %s's pause of %s", own.Incident, r.ID)
		}
		if err := knownHost(s.fleet(), r.ID); err != nil || rec.Paused {
			return Response{Host: &HostChange{Name: r.ID, Paused: rec.Paused, PausedAt: rec.PausedAt}}, err
		}
		rec.Paused, rec.PausedAt, rec.PauseSubscriptionsOnly, rec.Recovery = true, now, false, own
		rec.Changes++
		tx.PutHost(r.ID, rec)
		s.hostNote(tx, r.ID, fmt.Sprintf("Recovery paused %s for its incident %s (%s): no new session starts there until recovery lifts the pause once the host is healthy, or `engine host resume %s`.\n\n%s",
			r.ID, own.Incident, own.Cause, r.ID, cmp.Or(r.Transition.Reason, "No reason given.")))
		return Response{Host: &HostChange{Name: r.ID, Paused: true, PausedAt: now}}, nil
	}
	s.liftRecoveryPause(tx, r.ID, own.Incident, r.Transition.Reason)
	rec = tx.Host(r.ID)
	return Response{Host: &HostChange{Name: r.ID, Paused: rec.Paused, PausedAt: rec.PausedAt}}, nil
}

// liftRecoveryPause lifts host's pause if recovery set it for incident,
// telling the operator why; any other pause, or none, is left as it is.
func (s Service) liftRecoveryPause(tx *Tx, host, incident, reason string) {
	rec := tx.Host(host)
	if rec.PausedBy() != PausedByRecovery || rec.Recovery.Incident != incident {
		return
	}
	cause := rec.Recovery.Cause
	rec.Paused, rec.PausedAt, rec.Recovery = false, time.Time{}, nil
	rec.Changes++
	tx.PutHost(host, rec)
	s.hostNote(tx, host, fmt.Sprintf("Recovery lifted its pause of %s, set for its incident %s (%s): new sessions may start there again.\n\n%s",
		host, incident, cause, cmp.Or(reason, "No reason given.")))
}

// deathMemory is how long a host record keeps a session's death, and
// maxDeaths how many: enough for recovery to see a burst of them.
const (
	deathMemory = time.Hour
	maxDeaths   = 10
)

// noteDeath keeps at's death, a crash or an early death, on its host's
// record, dropping those older than deathMemory and beyond maxDeaths.
func noteDeath(tx *Tx, at Attempt) {
	if at.Host == "" {
		return
	}
	rec := tx.Host(at.Host)
	rec.Deaths = slices.DeleteFunc(append(rec.Deaths, HostEvent{Item: at.Item, Attempt: at.ID, At: at.Ended}),
		func(e HostEvent) bool { return at.Ended.Sub(e.At) > deathMemory })
	rec.Deaths = rec.Deaths[max(0, len(rec.Deaths)-maxDeaths):]
	tx.PutHost(at.Host, rec)
}
