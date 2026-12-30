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
// upgrade's hold, which it never sets or lifts. Initiative is whose session
// holds the host, empty for the operator, and By names the holder.
type QuietHold struct {
	Planning   string    `json:"planning,omitempty"`
	Initiative string    `json:"initiative,omitempty"`
	By         string    `json:"by"`
	Why        string    `json:"why"`
	Since      time.Time `json:"since"`
	Until      time.Time `json:"until"`
}

func (q QuietHold) key() string { return cmp.Or(q.Planning, q.Initiative) }

// Text says who holds the host, and until when, as in "devbox is " + Text.
func (q QuietHold) Text() string {
	return fmt.Sprintf("held quiet for %s until %s", q.By, q.Until.UTC().Format("15:04 UTC"))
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
// operator or an initiative's session. Its reply lists the sessions that still
// run there, which carry on.
func (s Service) quietHost(tx *Tx, a Actor, r Request) (Response, error) {
	if err := directs(tx, a); err != nil {
		return Response{}, err
	}
	if r.ID == "" {
		return Response{}, problem(400, "%s names a host", r.Op)
	}
	own, now := initiativeSession(tx, a), s.now()
	key := own.ID
	if own.ID != "" {
		key = tx.attempt(a.Attempt).sessionKey()
	}
	held := tx.Host(r.ID).QuietAt(now)
	if held == nil || r.Op == OpHostQuiet {
		if err := knownHost(s.fleet(), r.ID); err != nil {
			return Response{}, err
		}
	}
	change := HostChange{Name: r.ID}
	switch {
	case r.Op == OpHostQuiet:
		if err := s.holdQuiet(tx, own, key, r, held); err != nil {
			return Response{}, err
		}
	case r.Op == OpHostQuietEnd && held != nil:
		if own.ID != "" && held.key() != key {
			return Response{}, problem(403, "host %s is %s: a session ends only its own hold", r.ID, held.Text())
		}
		setQuiet(tx, r.ID, nil)
		change.QuietEnded = held
	}
	rec := tx.Host(r.ID)
	change.Paused, change.PausedAt, change.Upgrade, change.Quiet = rec.Paused, rec.PausedAt, rec.Upgrade, rec.QuietAt(now)
	change.Running, change.Kept = s.runningOn(tx, r.ID), s.keptOn(tx, r.ID, key)
	return Response{Host: &change}, nil
}

// holdQuiet starts the hold r asks for, or, when held is already its holder's,
// moves its end. The operator is told of a session's new hold, once.
func (s Service) holdQuiet(tx *Tx, own Item, key string, r Request, held *QuietHold) error {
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
	hold := QuietHold{Initiative: own.ID, By: "the operator", Why: why, Since: now, Until: now.Add(time.Duration(r.QuietSeconds) * time.Second)}
	if own.ID != "" {
		hold.By = WorkName(tx.item(own.Repo), tx.item(key))
		if key != own.ID {
			hold.Planning = key
		}
	}
	if held != nil {
		if held.key() != key {
			return problem(409, "host %s is already %s", r.ID, held.Text())
		}
		if last := held.Since.Add(QuietLimit); hold.Until.After(last) {
			return problem(400, "host %s has been held quiet since %s: its hold ends by %s at the latest", r.ID,
				held.Since.UTC().Format("15:04 UTC"), last.UTC().Format("15:04 UTC"))
		}
		hold.Since = held.Since
	}
	setQuiet(tx, r.ID, &hold)
	if held == nil && own.ID != "" {
		tx.AppendMessage(coordinatorActor, Request{ID: own.ID, Recipient: "operator"}, "say", NoticeOf(NoticeSession,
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
func (s Service) runningOn(tx *Tx, host string) []HostSession {
	out := []HostSession{}
	for _, at := range tx.AttemptsOnHost(host) {
		item := tx.item(at.Item)
		if at.State == "ended" || item.Attempt != at.ID {
			continue
		}
		state := ""
		if s.Observe != nil {
			state = s.Observe(at.ID).State
		}
		out = append(out, hostSession(tx, item, at, state))
	}
	return out
}

// keptOn lists the initiatives' sessions on host but own's, and the helpers,
// apart from the others since they stay open for good: a holder waits until none works, not
// until none is there.
func (s Service) keptOn(tx *Tx, host, key string) []HostSession {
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
		out = append(out, hostSession(tx, tx.item(k.Key()), at, state))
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
func hostSession(tx *Tx, item Item, at Attempt, seen string) HostSession {
	if seen == "" || seen == "unknown" {
		seen = at.State
	}
	return HostSession{Name: WorkName(tx.item(item.Repo), item), State: seen, Since: at.Started}
}

// quietField refuses a hold's length on any operation but its start.
func quietField(r Request) error {
	if r.QuietSeconds != 0 && r.Op != OpHostQuiet {
		return problem(400, "only %s takes a length", OpHostQuiet)
	}
	return nil
}
