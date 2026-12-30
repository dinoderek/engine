package control

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"
)

// AssistSettle is how long after a host was asked for a helper's window, and
// gave no answer, that window is left to open: longer than the server waits for
// any host call. The host may take longer yet, as over a slow clone, so it is
// also asked to close it, which waits for that, before another opens it.
const AssistSettle = 10 * time.Minute

// AssistTry is how long a host that does not open a helper is asked again. It
// is given up for another once AssistSettle has passed after that.
const AssistTry = 5 * time.Minute

// AssistPlace is where a helper is to open, and what it is told there. Seen is
// when the fleet that Host was picked from was read.
type AssistPlace struct {
	Host, Harness, Conversation, Kickoff string
	Seen                                 time.Time
}

// AssistOpening is a helper whose host is to be asked for its window. Asked is
// when it was asked before with no answer, or zero.
type AssistOpening struct {
	Assist Assist
	Repo   Item
	Asked  time.Time
}

// AssistSight is what its host showed of a helper's live window. Resting is
// whether it does nothing, Unknown whether that is not known, and Active when
// it last did something, or zero.
type AssistSight struct {
	Window, Dir, Address string
	Resting, Unknown     bool
	Active               time.Time
}

// changeAssist applies change to the helper called id, unless it is closed,
// and writes it only when that changed it.
func (s Service) changeAssist(id string, change func(*Tx, *Assist)) error {
	return s.write(func(tx *Tx) error {
		h, ok := tx.Assist(id)
		if !ok || !h.Closed.IsZero() {
			return tx.Err()
		}
		was := h
		was.Skipped = slices.Clone(h.Skipped)
		if change(tx, &h); !reflect.DeepEqual(was, h) {
			tx.putAssist(h)
		}
		return tx.Err()
	})
}

// assistTook refuses claim r while a helper took a slot of its host, or of its
// harness, after the fleet it was placed on was read: the next pass counts it.
// A lent slot is not a free one, so no helper takes it.
func (s Service) assistTook(tx *Tx, r Request) error {
	if r.Seen.IsZero() || r.Lender != "" {
		return nil
	}
	for _, h := range tx.ChargedAssists(s.now()) {
		if h.Placed.After(r.Seen) && (h.Host == r.Body || h.Harness == r.State) {
			return problem(409, "the troubleshooting session %s took a slot meanwhile", h.Session())
		}
	}
	return nil
}

// workTook reports whether a session of work took a slot of p's host, or of its
// harness, after p's fleet was read: it began, or was woken, whatever it is
// doing by now.
func workTook(tx *Tx, p AssistPlace) bool {
	return slices.ContainsFunc(tx.ActiveAttempts(), func(at Attempt) bool {
		return (at.Host == p.Host || at.Harness == p.Harness) && (at.Started.After(p.Seen) || at.Woke.After(p.Seen))
	})
}

// BeginAssist records that the host of p, or the one that was asked before, is
// asked for h's window: before it is, so that a restart asks for the same
// again. It refuses, and records nothing, once h is not to open any more, its
// intervention ended, or the host takes nothing new.
func (s Service) BeginAssist(id string, p AssistPlace) (AssistOpening, error) {
	var out AssistOpening
	var held error
	err := s.write(func(tx *Tx) error {
		s.followInterventions(tx)
		h, ok := tx.Assist(id)
		if !ok || h.State() != AssistWaiting && h.State() != AssistStarting || !h.Resolved.IsZero() {
			held = problem(409, "helper %s is not to open any more", id)
			return tx.Err() // what stands is kept
		}
		if h.Host == "" {
			h.Host, h.Harness, h.Conversation, h.Kickoff = p.Host, p.Harness, p.Conversation, p.Kickoff
			h.Placed = s.now()
			h.Openings++
			h.Request = fmt.Sprintf("assist/%s/%d", h.ID, h.Openings)
			if workTook(tx, p) {
				held = problem(409, "a session took a slot of host %s or its harness meanwhile", p.Host)
				return tx.Err()
			}
		}
		if tx.Host(h.Host).LaunchPaused("", s.now()) {
			held = problem(409, "host %s takes no new session now", h.Host)
			return tx.Err()
		}
		if h.Pending {
			out.Asked = h.Asked
		}
		h.Pending, h.Asked, h.Waiting = true, s.now(), ""
		tx.putAssist(h)
		out.Assist, out.Repo = h, tx.item(h.Repo)
		return tx.Err()
	})
	if err == nil {
		err = held
	}
	return out, err
}

// AssistRefused records that o's host refused to open it, for why. The host is
// given up, for good when config says that its own setup is the reason, unless
// an earlier request had no answer and may still open the window there: gone
// says whether it was.
func (s Service) AssistRefused(o AssistOpening, why string, config bool) (gone bool, err error) {
	err = s.changeAssist(o.Assist.ID, func(_ *Tx, h *Assist) {
		h.Waiting = Summary(why)
		if !o.Asked.IsZero() {
			h.Asked = o.Asked
			return
		}
		gone = true
		s.giveUpHost(h, why, config)
	})
	return gone, err
}

// AssistUnopened gives up the host that h was asked of, was asked long enough
// and can open it no more. A host that began to open it holds a record of it,
// so it takes it never again; left is what the worktree there still holds, and
// the operator is told of that.
func (s Service) AssistUnopened(asked Assist, began bool, left string) error {
	return s.changeAssist(asked.ID, func(tx *Tx, h *Assist) {
		if !h.Pending || h.Request != asked.Request {
			return
		}
		if left != "" {
			s.tellAssist(tx, *h, fmt.Sprintf("The troubleshooting session %s did not open on host %s, and left work there.", h.Session(), h.Host), left)
		}
		s.giveUpHost(h, h.Waiting, began)
	})
}

// giveUpHost has h open elsewhere, or later, unless it is to end: never again
// on its host if so says forGood, else there last.
func (s Service) giveUpHost(h *Assist, why string, forGood bool) {
	if h.Avoid = h.Host; forGood {
		h.skip(h.Host, why)
	}
	h.Host, h.Harness, h.Conversation, h.Kickoff, h.Pending, h.Asked, h.Placed = "", "", "", "", false, time.Time{}, time.Time{}
	if !h.Closing.IsZero() {
		h.Closed = s.now()
	} else if !h.Resolved.IsZero() {
		h.Closing, h.Closed, h.Why = s.now(), s.now(), assistOver
	}
}

func (h *Assist) skip(host, why string) {
	if !slices.ContainsFunc(h.Skipped, func(s AssistSkip) bool { return s.Host == host }) {
		h.Skipped = append(h.Skipped, AssistSkip{Host: host, Why: Summary(why)})
	}
}

// SkipAssistHost records that host can not take the helper, before it was asked.
func (s Service) SkipAssistHost(id, host, why string) error {
	return s.changeAssist(id, func(_ *Tx, h *Assist) { h.skip(host, why) })
}

// AssistWaits records why the helper is not further.
func (s Service) AssistWaits(id, why string) error {
	return s.changeAssist(id, func(_ *Tx, h *Assist) { h.Waiting = Summary(why) })
}

// FailAssist ends a helper that no host can take.
func (s Service) FailAssist(id, why string) error {
	return s.changeAssist(id, func(_ *Tx, h *Assist) {
		if h.Host == "" && h.Closing.IsZero() {
			h.Failed, h.Why, h.Waiting, h.Closed = true, Summary(why), "", s.now()
		}
	})
}

// SawAssist records what the host showed of the helper's live window, which
// also answers a request whose reply was lost.
func (s Service) SawAssist(id string, sight AssistSight) error {
	return s.changeAssist(id, func(_ *Tx, h *Assist) {
		now := s.now()
		if h.Opened.IsZero() {
			h.Opened = now
		}
		h.Pending, h.Waiting = false, ""
		h.Window, h.Dir = sight.Window, sight.Dir
		if sight.Address != "" {
			h.Address = sight.Address
		}
		switch {
		case sight.Unknown && !sight.Active.After(h.Idle):
		case !sight.Resting:
			h.Idle = time.Time{}
		case sight.Active.After(h.Idle):
			// It worked since it was last seen, or was not seen idle before.
			h.Idle = sight.Active
			if h.Idle.Before(h.Opened) || h.Idle.After(now) {
				h.Idle = now
			}
		case h.Idle.IsZero():
			h.Idle = now
		}
	})
}

// EndAssist decides the helper's end, for why, unless that was decided.
func (s Service) EndAssist(id, why string) error {
	return s.changeAssist(id, func(_ *Tx, h *Assist) {
		if h.Closing.IsZero() {
			h.Closing, h.Why, h.Waiting = s.now(), why, ""
		}
		if h.Idle.IsZero() {
			h.Idle = s.now() // a close that fails and fails holds its slot no longer than an idle window
		}
	})
}

// AssistClosed records that the helper's window is gone, and tells the
// operator what its worktree still holds, if anything.
func (s Service) AssistClosed(id, left string) error {
	return s.changeAssist(id, func(tx *Tx, h *Assist) {
		h.Closed, h.Pending, h.Waiting, h.Left = s.now(), false, "", left
		if left != "" {
			s.tellAssist(tx, *h, fmt.Sprintf("The troubleshooting session %s closed and left work on host %s.", h.Session(), h.Host), left)
		}
	})
}

// LoseAssist ends the helper whose end was decided and whose host can not be
// asked, as it is not configured any more.
func (s Service) LoseAssist(id string) error {
	return s.changeAssist(id, func(_ *Tx, h *Assist) {
		if !h.Closing.IsZero() {
			h.Why += "; host " + h.Host + " left hosts.toml, so its window and worktree there were not checked"
			h.Closed, h.Pending, h.Waiting = s.now(), false, ""
		}
	})
}

// KeepAssist tells the operator, once for each thing it holds, that the idle
// helper stays open for the work in its worktree.
func (s Service) KeepAssist(id, holds string) error {
	return s.changeAssist(id, func(tx *Tx, h *Assist) {
		if h.Told != holds {
			h.Told = holds
			s.tellAssist(tx, *h, fmt.Sprintf("The troubleshooting session %s on host %s is idle, and stays open for the work it holds.", h.Session(), h.Host), holds)
		}
	})
}

func (s Service) tellAssist(tx *Tx, h Assist, lead, holds string) {
	about := h.Repo
	if item := tx.item(h.Item); item.ID != "" {
		about = NoticeItem(tx, item)
	}
	where := "Its worktree"
	if h.Dir != "" {
		where += " " + h.Dir
	}
	tx.AppendMessage(coordinatorActor, Request{ID: about, Recipient: "operator"}, "say",
		NoticeOf(NoticeCleanup, lead, where+" holds "+strings.TrimSpace(holds)+". engine never removes it.", ""), s.now())
}
