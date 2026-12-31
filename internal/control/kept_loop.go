package control

import (
	"cmp"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"
)

// SessionWork is one initiative's session as the session loop finds it.
type SessionWork struct {
	Kept KeptSession
	Item Item
	// Open is whether it is to be kept open, and Attempt its current
	// attempt, zero when it has none under way.
	Open    bool
	Attempt Attempt
	// Ends is set when the initiative no longer keeps the open session.
	Ends bool
	// Host is where a new conversation starts: empty is the server's own
	// host. Held is set while the current attempt's host takes no window,
	// for its pause or a hold, but the session's own quiet hold.
	Host string
	Held bool
	// Comments are the messages of the operator, and of the sessions of its
	// plans, that the session was not pointed to.
	Comments []Update
	// Round is the initiative's last round, zero when it had none, and
	// Upgraded is set when engine was upgraded since the window opened.
	Round    Round
	Upgraded bool
}

// SessionOpening is a window to open for a session: what the host is asked.
type SessionOpening struct {
	Kept       KeptSession
	Attempt    Attempt
	Item, Repo Item
	Credential string
}

// SessionWork is every session that is open or has a window left to close, as
// of now.
func (t *Tx) SessionWork(now time.Time) []SessionWork {
	var out []SessionWork
	settings := t.InitiativeSettings()
	for _, k := range t.KeptSessions() {
		if !k.Open && len(k.Left) == 0 {
			continue
		}
		w := SessionWork{Kept: k, Item: t.item(k.Initiative)}
		w.Open = k.Open && k.valid(t, w.Item)
		w.Ends = k.Open && !w.Open
		if at, _ := t.Attempt(k.current(w.Item)); at.State != "ended" {
			w.Attempt = at
			host := t.Host(at.Host)
			if host.Quiet != nil && host.Quiet.key() == k.Key() {
				host.Quiet = nil // its holder resumes, to go on and to end it
			}
			w.Held = host.LaunchPaused("", now)
		}
		w.Host = k.wants(w.Item, settings)
		if w.Open && w.Attempt.ID != "" && k.Plan == "" {
			w.Comments, w.Round = t.comments(k), t.round(k.Initiative)
			w.Upgraded = !k.OpenedAt.IsZero() && t.Upgrade().End.After(k.OpenedAt)
		}
		out = append(out, w)
	}
	return out
}

// wants is the host a new conversation of item's session k starts on, empty
// for the server's own: a copy's is where its source is.
func (k KeptSession) wants(item Item, settings InitiativeSettings) string {
	if k.Source != nil {
		return k.Source.Host
	}
	return cmp.Or(item.Host, settings.Host)
}

// comments are the messages of the operator, and of its repository's other sessions,
// on k's initiative that its session was not pointed to, but those a session is not to act on: its own
// questions' answers in the pane reached it there.
func (t *Tx) comments(k KeptSession) []Update {
	var out []Update
	for u := range t.UpdatesAfter(k.Pointed, k.Initiative) {
		at := t.attempt(u.Author)
		theirs := at.ID != "" && at.Item != k.Initiative
		if (u.Author == "operator" || theirs) && (u.Kind == "say" || u.Kind == "reply") && u.Recipient != "operator" {
			out = append(out, u)
		}
	}
	return out
}

// ReserveSession gives the open session of initiative, which has no attempt
// under way, one on host for a new conversation. Its credential is recovered
// from the receipt, as a dispatch's is, for as long as the attempt lasts. own
// is the server's own host.
func (s Service) ReserveSession(initiative, own, host, harness, conversation string) error {
	return s.write(func(tx *Tx) error {
		k, ok := tx.KeptSession(initiative)
		item := tx.item(k.Initiative)
		atNow, _ := tx.Attempt(k.current(item))
		if !ok || !k.Open || k.Halted || !k.valid(tx, item) || atNow.ID != "" && atNow.State != "ended" {
			return problem(409, "%s wants no new conversation now", initiative)
		}
		// The caller read what it asks for before: an attach, or a changed
		// host, may have come since.
		if cmp.Or(k.wants(item, tx.InitiativeSettings()), own) != host || k.Source != nil && k.Source.Harness != harness {
			return problem(409, "%s wants its conversation elsewhere now", initiative)
		}
		_, name, _ := cutSlug(tx.item(item.Repo).Slug)
		id, secret := tx.NextID("a"), Secret()
		at := Attempt{Planning: k.Plan, ID: id, Item: item.ID, Host: host, Harness: harness, RunID: fmt.Sprintf("%s-%d-%s", name, Number(item.ID), id), State: "dispatching", Started: s.now()}
		tx.PutCredential(digest([]byte(secret)), Actor{Name: id, Role: "worker", Attempt: id})
		tx.PutAttempt(at)
		tx.PutReceipt("session/"+id, receipt{Response: Response{Attempt: &at, Credential: secret}}, s.now())
		if k.Plan != "" {
			k.Current = id
		} else {
			item.Attempt = id
			tx.PutItem(item)
			// Its first message has it read the thread.
			for _, u := range tx.comments(k) {
				k.Pointed = u.ID
			}
		}
		k.Conversation, k.Request, k.Openings, k.Pending, k.Resume, k.Rehost = conversation, "", 0, false, false, false
		k.Shown, k.Cleared = "", 0
		tx.PutKeptSession(k)
		return nil
	})
}

// SessionBlocked records why the open session of initiative, which has no
// attempt, gets none, and tells the operator once for each reason.
func (s Service) SessionBlocked(initiative, why string) error {
	return s.write(func(tx *Tx) error {
		k, ok := tx.KeptSession(initiative)
		if !ok || !k.Open || k.Waiting == why && k.Told == why {
			return nil
		}
		k.Waiting = why
		notice := NoticeOf(NoticeSession, fmt.Sprintf("The session of %s cannot open.", k.Name), "Why: "+why+".", "engine initiative settings host <name>")
		s.tellKept(tx, tx.item(k.Initiative), &k, why, &notice)
		tx.PutKeptSession(k)
		return nil
	})
}

// EndClosed closes the session of initiative if that is not open any more.
func (s Service) EndClosed(initiative string) error {
	return s.write(func(tx *Tx) error {
		k, ok := tx.KeptSession(initiative)
		if item := tx.item(k.Initiative); ok && k.Open && !k.valid(tx, item) {
			s.closeKept(tx, coordinatorActor, k, "closed with the initiative")
		}
		return nil
	})
}

// changeKept changes the session whose current attempt is attempt: one that
// has ended since is a 409, and nothing changes.
func (s Service) changeKept(attempt string, change func(tx *Tx, item Item, at Attempt, k *KeptSession) error) error {
	return s.write(func(tx *Tx) error {
		at, _ := tx.Attempt(attempt)
		item := tx.item(at.Item)
		k, ok := tx.KeptSession(at.sessionKey())
		if !ok || at.ID == "" || at.State == "ended" || k.current(item) != at.ID {
			return problem(409, "the session of attempt %s has ended", attempt)
		}
		was := k
		if err := change(tx, item, at, &k); err != nil {
			return err
		}
		if !reflect.DeepEqual(was, k) {
			tx.PutKeptSession(k)
		}
		return nil
	})
}

// BeginOpening records that attempt's host is about to be asked for a window,
// and returns what to ask. An opening whose answer never came is asked for
// again under its own key, whatever resume says. short is how many resumes in
// a row ended early, and lasted that the conversation held.
func (s Service) BeginOpening(attempt string, resume bool, short int, lasted bool) (SessionOpening, error) {
	var out SessionOpening
	err := s.changeKept(attempt, func(tx *Tx, item Item, at Attempt, k *KeptSession) error {
		if !k.Pending {
			k.Openings++
			k.Request, k.Pending, k.Resume, k.Short = fmt.Sprintf("%s/%d", at.ID, k.Openings), true, resume, short
			k.Resumed = false // short counts it now, however often the next one is refused
			k.Replaced = k.Replaced && !lasted
		}
		tokens := tx.DispatchTokens(at.ID)
		if len(tokens) == 0 {
			return problem(409, "the credential of attempt %s is gone", at.ID)
		}
		out = SessionOpening{Kept: *k, Attempt: at, Item: item, Repo: tx.item(item.Repo), Credential: tokens[0]}
		return nil
	})
	return out, err
}

// SessionOpened records that attempt's window is open, as its host said.
func (s Service) SessionOpened(attempt, window, paneKey string) error {
	return s.changeKept(attempt, func(tx *Tx, item Item, at Attempt, k *KeptSession) error {
		at.State, at.Window, at.PaneKey = "running", cmp.Or(window, at.Window), cmp.Or(paneKey, at.PaneKey)
		tx.PutAttempt(at)
		text := "opened on "
		if k.Resume {
			text = "resumed on "
		}
		tx.AppendUpdate(coordinatorActor, Request{ID: item.ID}, "session", at.ID+": "+text+at.Host, s.now())
		k.Resumed = k.Resume
		k.Pending, k.OpenedAt, k.Lost, k.Waiting, k.Told = false, s.now(), false, "", ""
		return nil
	})
}

// SessionAlive records that attempt's window is alive, so whatever kept it
// shut is over, which window it is, which the operator may have moved, and
// which conversation it shows, which engine or they may have cleared.
// settled is set when the pass that saw it also looked for a
// changed host.
func (s Service) SessionAlive(attempt, window, conversation string, settled bool) error {
	return s.changeKept(attempt, func(tx *Tx, item Item, at Attempt, k *KeptSession) error {
		if window != "" && window != at.Window {
			at.Window = window
			tx.PutAttempt(at)
		}
		// An attempt begins with the one that engine named.
		if was := cmp.Or(k.Shown, k.Conversation); conversation != "" && conversation != k.Shown {
			if was != "" && was != conversation {
				k.Cleared = tx.AppendUpdate(coordinatorActor, Request{ID: item.ID}, "session", at.ID+": goes on in a new conversation", s.now()).ID
			}
			k.Shown = conversation
		}
		k.Waiting, k.Told, k.Rehost = "", "", k.Rehost && !settled
		return nil
	})
}

// SessionWaits records why attempt's session is not open or not known, and
// tells the operator notice, when it has one, once for each reason. answered
// is set when the host refused the opening it was asked for, so the next one
// is a new one.
func (s Service) SessionWaits(attempt, why string, notice *Parts, answered bool) error {
	return s.changeKept(attempt, func(tx *Tx, item Item, _ Attempt, k *KeptSession) error {
		k.Waiting = why
		k.Pending = k.Pending && !answered
		s.tellKept(tx, item, k, why, notice)
		return nil
	})
}

func (s Service) tellKept(tx *Tx, item Item, k *KeptSession, why string, notice *Parts) {
	if notice == nil || k.Told == why {
		return
	}
	k.Told = why
	tx.AppendMessage(coordinatorActor, Request{ID: item.ID, Recipient: "operator"}, "say", *notice, s.now())
}

// ReplaceSession ends attempt's conversation so that a new one starts from
// the brief. lost is set when it could not be resumed, which the new one says
// and the operator is told once; otherwise the session moves host.
func (s Service) ReplaceSession(attempt, why string, lost bool, notice *Parts) error {
	return s.changeKept(attempt, func(tx *Tx, item Item, _ Attempt, k *KeptSession) error {
		reason := EndClosed
		if lost {
			reason = EndLost
		}
		*k = s.endKept(tx, coordinatorActor, *k, reason, why)
		k.Open, k.Halted, k.Lost, k.Replaced = true, false, lost, lost
		s.tellKept(tx, item, k, why, notice)
		return nil
	})
}

// HaltSession stops opening attempt's session until the operator asks again.
func (s Service) HaltSession(attempt, why string, notice *Parts) error {
	return s.changeKept(attempt, func(tx *Tx, item Item, _ Attempt, k *KeptSession) error {
		k.Halted, k.Waiting = true, why
		s.tellKept(tx, item, k, why, notice)
		return nil
	})
}

// PointSession records that attempt's session was pointed to every comment up
// to update.
func (s Service) PointSession(attempt string, update int) error {
	return s.changeKept(attempt, func(_ *Tx, _ Item, _ Attempt, k *KeptSession) error {
		k.Pointed = max(k.Pointed, update)
		return nil
	})
}

// LeftClosed records that the windows of closed, ended sessions of initiative
// on one host, are closed. One that was left there since stays to be closed:
// what is to become of the worktree may have changed. kept is what its worktree there holds that kept it, or empty: the
// operator is told of that.
func (s Service) LeftClosed(initiative string, closed []LeftSession, kept string) error {
	return s.write(func(tx *Tx) error {
		k, ok := tx.KeptSession(initiative)
		if !ok {
			return problem(404, "%s has no session", initiative)
		}
		k.Left = slices.DeleteFunc(slices.Clone(k.Left), func(l LeftSession) bool { return slices.Contains(closed, l) })
		if kept != "" && len(closed) > 0 {
			host := closed[0].Host
			item := tx.item(k.Initiative)
			k.Worktree = fmt.Sprintf("kept on %s: %s", host, kept)
			tx.AppendMessage(coordinatorActor, Request{ID: NoticeItem(tx, item), Recipient: "operator"}, "say", NoticeOf(NoticeCleanup,
				fmt.Sprintf("The closed session of %s left changes in its worktree on %s.", k.Name, host),
				"The worktree is kept: "+strings.TrimSpace(kept), ""), s.now())
		}
		tx.PutKeptSession(k)
		return nil
	})
}
