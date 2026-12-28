package control

import (
	"fmt"
	"time"
)

// HostRecord is what the coordinator saved of one host.
type HostRecord struct {
	// Paused is the host's pause, the operator's or recovery's (Recovery
	// says whose): placement starts nothing new on the host while it is set
	// (hostpause.go). PausedAt is when it was set.
	Paused   bool      `json:"paused,omitempty"`
	PausedAt time.Time `json:"paused_at,omitzero"`
	// PauseSubscriptionsOnly allows keyed placement during a group move
	// triggered by a subscription limit. A manual pause blocks both.
	PauseSubscriptionsOnly bool `json:"pause_subscriptions_only,omitempty"`
	// Changes counts the changes of the host's pause and the moves off it:
	// an intervention on the host compares it (incident_action.go).
	Changes int `json:"changes,omitempty"`
	// TmuxStart is when the host's session tmux server started, in epoch
	// seconds, as the last successful read that found a server saw it.
	TmuxStart int64 `json:"tmux_start,omitempty"`
	// UnreachableSince is the first failed read of the host's current
	// unreachable stretch; zero while it answers (unreachable.go).
	UnreachableSince time.Time `json:"unreachable_since,omitzero"`
	// Question is the fleet question asked about that stretch, at most one,
	// and Tasks the tasks it named. Acted is set once the coordinator has run
	// the operator's answer to it.
	Question int      `json:"question,omitempty"`
	Tasks    []string `json:"tasks,omitempty"`
	Acted    bool     `json:"acted,omitempty"`
	// Limits are the fleet questions about the host's task sessions at a
	// usage limit, by harness (limitask.go).
	Limits map[string]LimitAsk `json:"limits,omitempty"`
	// Refusals are the items the host keeps from starting by refusing their
	// launch, and the fleet questions about them, by harness
	// (refusedask.go).
	Refusals map[string]RefusedAsk `json:"refusals,omitempty"`
	// Recovery, while Paused, says the pause is recovery's, set for one
	// incident: only recovery lifts it, and the operator's pause, resume or
	// move takes it over (host_recovery.go).
	Recovery *RecoveryPause `json:"recovery_pause,omitempty"`
	// TakenOver is the incident whose pause the operator last took over:
	// recovery does not pause the host again for it.
	TakenOver string `json:"recovery_taken_over,omitempty"`
	// LostAt is the host's latest host-wide loss, and Lost the attempts it
	// took (SawTmux). Deaths are its sessions' recent crashes and early
	// deaths, newest last (noteDeath).
	LostAt time.Time   `json:"lost_at,omitzero"`
	Lost   []HostEvent `json:"lost,omitempty"`
	Deaths []HostEvent `json:"deaths,omitempty"`
	// Upgrade is an upgrade's hold on the host, apart from its pause:
	// placement starts nothing new there while it is set (upgradehold.go).
	Upgrade *UpgradeHold `json:"upgrade_hold,omitempty"`
	// ReadyGen moves on with each upgrade hold set or lifted: a readiness
	// answer asked under another generation places no work on the host.
	ReadyGen int `json:"ready_gen,omitempty"`
	// Quiet is the last quiet hold on the host, apart from its pause and an
	// upgrade's hold. Read it with QuietAt: it may have ended (quiethold.go).
	Quiet *QuietHold `json:"quiet_hold,omitempty"`
}

// HostEvent is one attempt a host event took: its item, and when.
type HostEvent struct {
	Item    string    `json:"item"`
	Attempt string    `json:"attempt"`
	At      time.Time `json:"at"`
}

// LaunchPaused reports whether this pause, an upgrade's hold or a quiet hold
// applies to a launch on key at now.
func (h HostRecord) LaunchPaused(key string, now time.Time) bool {
	return h.Upgrade != nil || h.QuietAt(now) != nil || h.Paused && (key == "" || !h.PauseSubscriptionsOnly)
}

// TmuxRead is what a successful read of a host showed of its tmux server.
type TmuxRead struct {
	// Known is false when no tmux server runs, and Start then zero.
	Known bool
	Start int64
	// Next is what follows a loss for its tasks, as the host's notice says
	// it; empty, they resume.
	Next string
}

// SawTmux records a successful read of host's tmux server, and settles a
// host-wide loss it shows, in one transaction. The start time is saved
// whenever a server runs.
//
// A read is a host-wide loss when every attempt of the host last seen live
// has lost its window (alive says whether it still has one), and either the
// server's start time differs from the saved one or no server runs. Each
// attempt of the host whose window is gone is then marked HostLost, with
// when the loss was settled (LostAt), so its death ends outside the cap,
// the host record keeps the loss (LostAt, Lost),
// and the operator gets one notice for the host.
// A server with no saved time to compare, and a host with no attempt last
// seen live, are no loss: tmux exits after its last window. It returns how
// many attempts the loss marked.
func (s Service) SawTmux(host string, read TmuxRead, alive func(*Tx, Attempt) bool) (int, error) {
	marked := 0
	err := s.write(func(tx *Tx) error {
		saved, now := tx.Host(host).TmuxStart, s.now()
		var lost []HostEvent
		for _, at := range hostLoss(tx, host, read, saved, alive) {
			at.HostLost, at.LostAt = true, now
			tx.PutAttempt(at)
			lost = append(lost, HostEvent{Item: at.Item, Attempt: at.ID, At: now})
			marked++
		}
		rec := tx.Host(host)
		if marked > 0 {
			rec.LostAt, rec.Lost = now, lost
		}
		if read.Known && read.Start != saved || marked > 0 {
			if read.Known {
				rec.TmuxStart = read.Start
			}
			tx.PutHost(host, rec)
		}
		if marked > 0 {
			next := fmt.Sprintf("%d tasks will resume", marked)
			if read.Next != "" {
				next = fmt.Sprintf("%d tasks lost: %s", marked, read.Next)
			}
			s.hostNote(tx, host, fmt.Sprintf("%s's tmux restarted; %s.", host, next))
		}
		return nil
	})
	return marked, err
}

// hostLoss lists the attempts of host a read shows lost with its tmux
// server, none when it shows no host-wide loss. An attempt already marked
// belongs to a loss settled before, and a dispatch still in flight has no
// window to lose. An attempt whose work is done is no part of a loss: a
// planner closes its own window once its plan is planned, and when that was
// the last window tmux exits with it.
func hostLoss(tx *Tx, host string, read TmuxRead, saved int64, alive func(*Tx, Attempt) bool) []Attempt {
	if read.Known && (saved == 0 || read.Start == saved) {
		return nil
	}
	var gone []Attempt
	seen := false
	for _, at := range tx.AttemptsOnHost(host) {
		if at.State == "ended" || at.State == "dispatching" || at.Window == "" || at.HostLost || tx.item(at.Item).Attempt != at.ID || workDone(tx.item(at.Item)) {
			continue
		}
		up := alive(tx, at)
		switch {
		case up && !at.LiveAt.IsZero():
			return nil
		case !up:
			gone = append(gone, at)
		}
		seen = seen || !at.LiveAt.IsZero()
	}
	if !seen {
		return nil
	}
	return gone
}
