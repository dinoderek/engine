package control

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// HostChange is what a host-pause, host-resume, host-move or quiet hold did to
// one host: whether it is paused now and since when, and for a move the tasks
// it moved and those it could not.
type HostChange struct {
	Name     string    `json:"name"`
	Paused   bool      `json:"paused"`
	PausedAt time.Time `json:"paused_at,omitzero"`
	// Upgrade is the upgrade hold left on the host, and Released the one an
	// upgrade release or a resume lifted.
	Upgrade  *UpgradeHold `json:"upgrade_hold,omitempty"`
	Released *UpgradeHold `json:"released,omitempty"`
	// Quiet is the quiet hold on the host now, and QuietEnded the one its end
	// or a resume ended. In a quiet hold's reply only, Running are the
	// sessions of plans and tasks still on the host, and Kept those of
	// initiatives, less the asker's own.
	Quiet      *QuietHold    `json:"quiet_hold,omitempty"`
	QuietEnded *QuietHold    `json:"quiet_ended,omitempty"`
	Running    []HostSession `json:"running,omitzero"`
	Kept       []HostSession `json:"kept,omitzero"`
	// Moved are the tasks moved off the host, in task order. Left are the
	// ones whose dispatch was still in flight: they have no session to
	// move yet, and a later host move takes them.
	Moved []string `json:"moved,omitempty"`
	Left  []string `json:"left,omitempty"`
}

// pauseHost is the operator's pause or resume of a host, in one transaction.
// A paused host takes no new session: placement skips it, and a dispatch of
// a pass that read the record earlier is refused (reserve). Sessions already
// running there carry on. Pausing a paused host, or resuming one that is not,
// changes nothing. A resume lifts an upgrade's hold and a quiet hold too.
func (s Service) pauseHost(tx *Tx, a Actor, r Request) (Response, error) {
	resume := r.Op == "host-resume"
	if err := s.hostTarget(tx, a, r, resume); err != nil {
		return Response{}, err
	}
	held, quiet := tx.Host(r.ID).Upgrade, tx.Host(r.ID).QuietAt(s.now())
	change := s.setPaused(tx, r.ID, !resume, false)
	if resume && held != nil {
		liftUpgrade(tx, r.ID)
		change.Released = held
	}
	if resume && quiet != nil {
		setQuiet(tx, r.ID, nil)
		change.QuietEnded = quiet
	}
	change.Upgrade, change.Quiet = tx.Host(r.ID).Upgrade, tx.Host(r.ID).QuietAt(s.now())
	return Response{Host: &change}, nil
}

// hostTarget checks that an operator names a host hosts.toml has. A resume
// also takes a paused or held host the file no longer has, so that can be lifted.
func (s Service) hostTarget(tx *Tx, a Actor, r Request, resume bool) error {
	if err := operator(a); err != nil {
		return err
	}
	if r.ID == "" {
		return problem(400, "%s names a host", r.Op)
	}
	if rec := tx.Host(r.ID); resume && (rec.Paused || rec.Upgrade != nil || rec.QuietAt(s.now()) != nil) {
		return nil
	}
	return knownHost(s.fleet(), r.ID)
}

// setPaused sets host's pause, keeping the time of one already set. The
// pause is then the operator's: one recovery held becomes theirs, so
// recovery never lifts it.
func (s Service) setPaused(tx *Tx, host string, paused, subscriptionOnly bool) HostChange {
	rec := tx.Host(host)
	scoped := paused && subscriptionOnly && (!rec.Paused || rec.PauseSubscriptionsOnly)
	if rec.Paused != paused {
		rec.PausedAt = time.Time{}
		if paused {
			rec.PausedAt = s.now()
		}
	}
	if rec.Paused != paused || rec.PauseSubscriptionsOnly != scoped || rec.Recovery != nil {
		if rec.Recovery != nil {
			rec.TakenOver = rec.Recovery.Incident
		}
		rec.Paused, rec.PauseSubscriptionsOnly, rec.Recovery = paused, scoped, nil
		rec.Changes++
		tx.PutHost(host, rec)
	}
	return HostChange{Name: host, Paused: rec.Paused, PausedAt: rec.PausedAt}
}

// dispatchTarget refuses a dispatch of item to a paused or held host, or
// anywhere its move does not send it.
func (s Service) dispatchTarget(tx *Tx, item Item, host, harness, key string) error {
	rec, now := tx.Host(host), s.now()
	if quiet := rec.QuietAt(now); quiet != nil {
		return problem(409, "host %s is %s", host, quiet.WaitText())
	}
	if rec.LaunchPaused(key, now) {
		return problem(409, "host %s is paused", host)
	}
	return moveDestination(tx, item, host, harness)
}

// moveHost is the operator's evacuation of a host, in one transaction: the
// host is paused, and every task running there, or only those on
// move.Harness, is moved off it as taskMove does, to any other host and the
// task's own choice of harness. A host the latest pass did not read may still
// run those sessions: the whole move is refused with ReasonMoveUnconfirmed
// until the request confirms it, once for the host, and each task is then
// moved blind. Tasks already moved are not moved again, so a repeat moves only
// what started since.
func (s Service) moveHost(tx *Tx, a Actor, r Request) (Response, error) {
	return s.moveHostTasks(tx, a, r, false)
}

func (s Service) moveHostTasks(tx *Tx, a Actor, r Request, subscriptionOnly bool) (Response, error) {
	if err := s.hostTarget(tx, a, r, false); err != nil {
		return Response{}, err
	}
	if r.Move == nil || r.Move.Host != "" {
		return Response{}, problem(400, "a host move names its harness filter, even if empty, and no destination")
	}
	tasks := hostTasks(tx, r.ID, r.Move.Harness, subscriptionOnly)
	fleet := s.fleet()
	if err := s.checkHostMove(tx, fleet, tasks); err != nil {
		return Response{}, err
	}
	if len(tasks) > 0 && !r.Move.Confirm && !fleet.read(r.ID) {
		return Response{}, &Problem{Status: 409, Reason: ReasonMoveUnconfirmed, Message: fmt.Sprintf(
			"the coordinator's latest pass did not read host %s: the sessions of its %d tasks (%s) may still be running and pushing to their branches, "+
				"though their credentials are revoked; confirm to move them anyway", r.ID, len(tasks), strings.Join(tasks, ", "))}
	}
	change := s.setPaused(tx, r.ID, true, subscriptionOnly)
	rec := tx.Host(r.ID)
	rec.Changes++
	tx.PutHost(r.ID, rec)
	for _, id := range tasks {
		_, err := s.moveTaskOn(tx, a, Request{Op: "task-move", ID: id, Move: &MoveRequest{Confirm: true}}, fleet, true)
		var p *Problem
		switch {
		case err == nil:
			change.Moved = append(change.Moved, id)
		case errors.As(err, &p) && p.Status == 409:
			change.Left = append(change.Left, id)
		default:
			return Response{}, err
		}
	}
	return Response{Host: &change}, nil
}

// checkHostMove preflights every keyed destination before any task is ended
// or the source host is paused, including moves from an answered question.
func (s Service) checkHostMove(tx *Tx, fleet HostStatus, tasks []string) error {
	for _, id := range tasks {
		at := tx.attempt(tx.item(id).Attempt)
		if at.State == "dispatching" && !RefusedDispatch(at) {
			continue // still in flight, so the host move leaves it where it is
		}
		if err := s.checkMoveTarget(fleet, at, MoveRequest{}); err != nil {
			return err
		}
	}
	return nil
}

// hostTasks lists, in task order, the tasks whose current attempt is a live
// or starting session on host, only those of harness when it is set. A
// refused dispatch the operator already stopped or moved (Attempt.Ending)
// is left out: it ends on the next pass.
func hostTasks(tx *Tx, host, harness string, subscriptionOnly bool) []string {
	var out []string
	for _, at := range tx.AttemptsOnHost(host) {
		if subscriptionOnly && at.APIKeyName != "" {
			continue
		}
		item := tx.item(at.Item)
		if at.State != "ended" && at.Ending == "" && item.Kind == "task" && item.Attempt == at.ID && (harness == "" || at.Harness == harness) {
			out = append(out, item.ID)
		}
	}
	slices.SortFunc(out, func(a, b string) int { return Number(a) - Number(b) })
	return out
}
