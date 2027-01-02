package control

import (
	"cmp"
	"fmt"
	"time"
)

// The operations on a host's quiet hold: start it or move its end, end it,
// and read it.
const (
	OpHostQuiet     = "host-quiet"
	OpHostQuietEnd  = "host-quiet-end"
	OpHostQuietShow = "host-quiet-show"
)

// QuietLimit is how long after its beginning a quiet hold ends at the latest.
const QuietLimit = 3 * time.Hour

// QuietHold keeps a host quiet for a time, so that its holder can measure on
// it: placement starts nothing new there, and a dispatch is refused, until
// Until. It is apart from the operator's and recovery's pause and an
// upgrade's hold, which it never sets or lifts. Kept sessions hold across
// resumes. Other work sessions hold only for their current attempt.
type QuietHold struct {
	// KnownHost records fleet confirmation for auditing after host removal.
	KnownHost  bool      `json:"known_host,omitempty"`
	Attempt    string    `json:"attempt,omitempty"`
	Planning   string    `json:"planning,omitempty"`
	Initiative string    `json:"initiative,omitempty"`
	By         string    `json:"by"`
	Why        string    `json:"why"`
	Since      time.Time `json:"since"`
	Until      time.Time `json:"until"`
}

func (q QuietHold) key() string { return cmp.Or(q.Attempt, q.Planning, q.Initiative) }

// Text says who holds the host, and until when, as in "devbox is " + Text.
func (q QuietHold) Text() string {
	return fmt.Sprintf("held quiet for %s until %s", q.By, q.Until.UTC().Format("15:04 UTC"))
}

// WaitText describes a placement delay that any repository can see.
func (q QuietHold) WaitText() string {
	return "held quiet until " + q.Until.UTC().Format("15:04 UTC")
}

// QuietAt is the host's quiet hold in force at now, or nil. The end is
// applied here, when the record is read, so that no stopped pass prolongs it.
func (h HostRecord) QuietAt(now time.Time) *QuietHold {
	if h.Quiet == nil || !now.Before(h.Quiet.Until) {
		return nil
	}
	return h.Quiet
}

// HostSession is a session running on a host, as its holder may know of it.
type HostSession struct {
	Name string `json:"name"`
	// State is what the host last showed of it, else the attempt's.
	State string    `json:"state"`
	Since time.Time `json:"since"`
}

// quietHost runs an operation on the quiet hold of the host r names, for the
// operator or a work session. Its reply lists the sessions that still
// run there, which carry on.
func (s Service) quietHost(tx *Tx, a Actor, r Request) (Response, error) {
	if err := manages(a); err != nil {
		return Response{}, err
	}
	if r.ID == "" {
		return Response{}, problem(400, "%s names a host", r.Op)
	}
	now := s.now()
	holder := quietHolder(tx, a)
	key, reads := holder.key(), reachOf(tx, a)
	held := tx.Host(r.ID).QuietAt(now)
	if held == nil || r.Op == OpHostQuiet {
		fleet := s.fleet()
		if err := knownHost(fleet, r.ID); err != nil {
			return Response{}, err
		}
		holder.KnownHost = !fleet.At.IsZero()
	}
	change := HostChange{Name: r.ID}
	switch {
	case r.Op == OpHostQuiet:
		if held != nil && held.key() != key {
			return Response{}, problem(409, "host %s is already %s", r.ID, held.visibleTo(tx, reads, key).Text())
		}
		if err := s.holdQuiet(tx, holder, r, held); err != nil {
			return Response{}, err
		}
	case r.Op == OpHostQuietEnd && held != nil:
		if key != "" && held.key() != key {
			return Response{}, problem(403, "host %s is %s: a session ends only its own hold", r.ID, held.visibleTo(tx, reads, key).Text())
		}
		setQuiet(tx, r.ID, nil)
		change.QuietEnded = held
	}
	rec := tx.Host(r.ID)
	change.Paused, change.PausedAt, change.Upgrade, change.Quiet = rec.Paused, rec.PausedAt, rec.Upgrade, rec.QuietAt(now).visibleTo(tx, reads, key)
	change.Running, change.Kept = s.runningOn(tx, r.ID, key, reads), s.keptOn(tx, r.ID, key, reads)
	return Response{Host: &change}, nil
}

// visibleTo shows the reason only to the holder and operator. A shared
// host exposes occupancy, not another repository's work or attempts.
func (q *QuietHold) visibleTo(tx *Tx, reads reach, key string) *QuietHold {
	if q == nil || reads.all || q.key() == key {
		return q
	}
	owner := q.Initiative
	if q.Attempt != "" {
		owner = tx.attempt(q.Attempt).Item
	}
	if q.key() != "" && !reads.item(tx.subject(owner)) {
		return &QuietHold{By: "another repository", Since: q.Since, Until: q.Until}
	}
	shown := *q
	shown.Why = ""
	return &shown
}

// Only the operator has an empty key. A dispatched planner and a kept
// planning session may name the same plan, but never share a hold.
func quietHolder(tx *Tx, a Actor) QuietHold {
	if a.Role != "worker" {
		return QuietHold{By: "the operator"}
	}
	if own := initiativeSession(tx, a); own.ID != "" {
		return QuietHold{Initiative: own.ID, Planning: tx.attempt(a.Attempt).Planning, By: sessionName(tx, a)}
	}
	return QuietHold{Attempt: a.Attempt, By: sessionName(tx, a)}
}

// holdQuiet starts the hold r asks for, or, when held is already its holder's,
// moves its end. The operator is told of a session's new hold, once.
func (s Service) holdQuiet(tx *Tx, hold QuietHold, r Request, held *QuietHold) error {
	why, err := stopWhy(r)
	if err != nil {
		return err
	}
	if why == "" {
		return problem(400, "say why with --why")
	}
	if r.QuietSeconds <= 0 || r.QuietSeconds > int(QuietLimit/time.Second) {
		return problem(400, "a host is held quiet for more than 0 and at most %d hours", int(QuietLimit/time.Hour))
	}
	now := s.now()
	key := hold.key()
	hold.Why, hold.Since, hold.Until = why, now, now.Add(time.Duration(r.QuietSeconds)*time.Second)
	if held != nil {
		if last := held.Since.Add(QuietLimit); hold.Until.After(last) {
			return problem(400, "host %s has been held quiet since %s: its hold ends by %s at the latest", r.ID,
				held.Since.UTC().Format("15:04 UTC"), last.UTC().Format("15:04 UTC"))
		}
		hold.Since = held.Since
		hold.KnownHost = hold.KnownHost || held.KnownHost
	}
	setQuiet(tx, r.ID, &hold)
	if held == nil && key != "" {
		owner := hold.Initiative
		if hold.Attempt != "" {
			owner = tx.attempt(hold.Attempt).Item
		}
		tx.AppendMessage(coordinatorActor, Request{ID: owner, Recipient: "operator"}, "say", NoticeOf(NoticeSession,
			fmt.Sprintf("The session of %s holds host %s quiet until %s.", hold.By, r.ID, hold.Until.UTC().Format("15:04 UTC")),
			Paragraphs("Why: "+why, "No new session starts there until then. Those running carry on."),
			"engine host quiet "+r.ID+" --end"), now)
	}
	return nil
}

func setQuiet(tx *Tx, host string, q *QuietHold) {
	rec := tx.Host(host)
	rec.Quiet = q
	tx.PutHost(host, rec)
}

// endQuietOf ends every quiet hold of initiative's session, which is closed
// for good.
func endQuietOf(tx *Tx, initiative string) {
	for host, rec := range tx.HostRecords() {
		if rec.Quiet != nil && rec.Quiet.key() == initiative {
			setQuiet(tx, host, nil)
		}
	}
}

// runningOn lists the sessions of plans and tasks on host, by name, state and
// start only.
func (s Service) runningOn(tx *Tx, host, key string, reads reach) []HostSession {
	out := []HostSession{}
	for _, at := range tx.AttemptsOnHost(host) {
		item := tx.item(at.Item)
		if at.ID == key || at.State == "ended" || item.Attempt != at.ID {
			continue
		}
		state := ""
		if s.Observe != nil {
			state = s.Observe(at.ID).State
		}
		out = append(out, reads.hostSession(tx, item, at, state))
	}
	return out
}

// keptOn lists the initiatives' sessions on host but own's, and the helpers,
// apart from the others since they stay open for good: a holder waits until none works, not
// until none is there.
func (s Service) keptOn(tx *Tx, host, key string, reads reach) []HostSession {
	out := []HostSession{}
	for _, k := range tx.KeptSessions() {
		item := tx.item(k.Initiative)
		at, _ := tx.Attempt(k.current(item))
		if k.Key() == key || at.ID == "" || at.State == "ended" || at.Host != host {
			continue
		}
		state := ""
		if s.Sight != nil {
			state = s.Sight(at.ID).State
		}
		out = append(out, reads.hostSession(tx, tx.item(k.Key()), at, state))
	}
	for _, a := range tx.OpenAssists() {
		if a.Host == host {
			state := "working"
			if !a.Idle.IsZero() {
				state = "waiting"
			}
			out = append(out, HostSession{Name: a.Session(), State: state, Since: a.Asked})
		}
	}
	return out
}

// hostSession is at's session of item, with the state its host last showed,
// else the attempt's.
func (r reach) hostSession(tx *Tx, item Item, at Attempt, seen string) HostSession {
	if seen == "" || seen == "unknown" {
		seen = at.State
	}
	name := "another repository"
	if r.item(item) {
		name = WorkName(tx.item(item.Repo), item)
	}
	return HostSession{Name: name, State: seen, Since: at.Started}
}

// quietField refuses a hold's length on any operation but its start.
func quietField(r Request) error {
	if r.QuietSeconds != 0 && r.Op != OpHostQuiet {
		return problem(400, "only %s takes a length", OpHostQuiet)
	}
	return nil
}
