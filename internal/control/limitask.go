package control

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
)

// The choices of a limit question: the wait, then the move of one session
// or of several. An answer is matched to the move the question itself
// stored, so one asked with an older text still moves. Then what the
// coordinator resolves one as when no session it covers is limited any
// more, or when a question covering more sessions replaces it.
const (
	ChoiceWaitReset      = "Wait for the reset"
	ChoiceMoveOne        = "Move it now"
	ChoiceMoveThem       = "Move them to other hosts"
	ResolutionNoLimit    = "no longer limited or movable"
	ResolutionSuperseded = "superseded"
)

// LimitRead is what one coordinator pass read of the live task sessions at
// a usage limit on one host × harness (reconcile.LimitChoices).
type LimitRead struct {
	Host, Harness string
	// Tasks are the limited tasks there, by number.
	Tasks []string
	// ResetsAt is the latest of their resets in epoch seconds, zero when
	// any is unknown.
	ResetsAt int64
	// Room is set when a move has somewhere to go: for one task, the
	// MoveHost × MoveHarness it would resume on.
	Room                  bool
	MoveHost, MoveHarness string
	// Wait is set when waiting for the reset is the recommended answer.
	Wait bool
	// Advice is the diagnosed recommendation's reason, when one is available.
	Advice string
}

// LimitAsk is the fleet question about the task sessions at a usage limit
// on one host × harness, kept on the host's record by harness.
type LimitAsk struct {
	Question int `json:"question"`
	// Tasks are the limited tasks it covers, as the last read saw them.
	Tasks []string `json:"tasks,omitempty"`
	// Group is set for a question covering several, whose move is the
	// host's move of that harness's tasks; else the move is MoveHost ×
	// MoveHarness for its one task.
	Group       bool   `json:"group,omitempty"`
	MoveHost    string `json:"move_host,omitempty"`
	MoveHarness string `json:"move_harness,omitempty"`
	// Acted is set once the coordinator has run the answer.
	Acted bool `json:"acted,omitempty"`
}

// SawLimits records one successful read of host's task sessions at a usage
// limit, reads holding one per harness with any, in one transaction:
//
//   - A limited session no question covers, with room elsewhere, gets one,
//     holding no task: wait for the reset, or move. Two or more on one
//     harness get one question, whose move is `engine host move <host>
//     --harness <h>`. No answer is a wait: the session resumes on its reset.
//   - A session limited while a question covering several is open joins it.
//     One limited while a question about one session is open replaces it
//     with a question covering both, resolving the first as superseded.
//   - A question none of whose sessions the read still offers, limited and
//     movable, resolves as ResolutionNoLimit.
//   - An answer is run once: a move as `engine task move` or `engine host
//     move` does. A resolution that is not the move, like a wait, runs
//     nothing.
func (s Service) SawLimits(host string, reads []LimitRead) error {
	return s.write(func(tx *Tx) error {
		rec := tx.Host(host)
		harnesses := slices.Sorted(maps.Keys(rec.Limits))
		for _, harness := range harnesses {
			if err := s.actOnLimit(tx, host, harness); err != nil {
				return err
			}
		}
		for _, r := range reads {
			if !slices.Contains(harnesses, r.Harness) {
				harnesses = append(harnesses, r.Harness)
			}
		}
		for _, harness := range harnesses {
			i := slices.IndexFunc(reads, func(r LimitRead) bool { return r.Harness == harness })
			read := LimitRead{Host: host, Harness: harness}
			if i >= 0 {
				read = current(tx, reads[i])
			}
			s.limitStretch(tx, host, read)
		}
		return nil
	})
}

// current is read without the tasks whose attempt has ended, or moved off
// its host × harness, since the pass read them, as an answer just run may
// have done. A read that lost a task asks nothing new: the next pass reads
// afresh.
func current(tx *Tx, read LimitRead) LimitRead {
	kept := slices.DeleteFunc(slices.Clone(read.Tasks), func(id string) bool {
		at := tx.attempt(tx.item(id).Attempt)
		return at.State == "ended" || at.Host != read.Host || at.Harness != read.Harness
	})
	if len(kept) < len(read.Tasks) {
		read.Tasks, read.Room = kept, false
	}
	return read
}

// limitStretch keeps host × harness's limit question to what read shows.
func (s Service) limitStretch(tx *Tx, host string, read LimitRead) {
	rec := tx.Host(host)
	ask := rec.Limits[read.Harness]
	open := ask.Question > 0 && tx.Resolution(ask.Question) == 0
	ask.Tasks = slices.DeleteFunc(ask.Tasks, func(id string) bool { return !slices.Contains(read.Tasks, id) })
	if open && len(ask.Tasks) == 0 {
		tx.AppendUpdate(coordinatorActor, Request{ReplyTo: ask.Question}, "resolved", ResolutionNoLimit, s.now())
		open = false
	}
	covered := !slices.ContainsFunc(read.Tasks, func(id string) bool { return !slices.Contains(ask.Tasks, id) })
	switch {
	case len(read.Tasks) == 0:
		delete(rec.Limits, read.Harness)
	case covered || !read.Room:
		if ask.Question > 0 {
			rec.Limits = setLimit(rec.Limits, read.Harness, ask)
		}
	case open && ask.Group:
		ask.Tasks = slices.Clone(read.Tasks)
		rec.Limits = setLimit(rec.Limits, read.Harness, ask)
	default:
		next := s.askLimit(tx, read)
		if open {
			tx.AppendUpdate(coordinatorActor, Request{ReplyTo: ask.Question}, "resolved",
				fmt.Sprintf("%s\nby question %d, which covers %s", ResolutionSuperseded, next.Question, strings.Join(read.Tasks, ", ")), s.now())
		}
		rec.Limits = setLimit(rec.Limits, read.Harness, next)
	}
	if len(rec.Limits) == 0 {
		rec.Limits = nil
	}
	tx.PutHost(host, rec)
}

// setLimit is limits with harness's question set to ask.
func setLimit(limits map[string]LimitAsk, harness string, ask LimitAsk) map[string]LimitAsk {
	if limits == nil {
		limits = map[string]LimitAsk{}
	}
	limits[harness] = ask
	return limits
}

// askLimit asks the operator about read's limited sessions, which have room
// elsewhere.
func (s Service) askLimit(tx *Tx, read LimitRead) LimitAsk {
	ask := LimitAsk{Tasks: slices.Clone(read.Tasks), Group: len(read.Tasks) > 1}
	until := "an unknown reset"
	if read.ResetsAt > 0 {
		until = time.Unix(read.ResetsAt, 0).UTC().Format("2006-01-02 15:04 MST")
	}
	var lead, detail, move string
	if ask.Group {
		move = ChoiceMoveThem
		lead = fmt.Sprintf("%d tasks are at %s's limit on %s until %s.", len(read.Tasks), read.Harness, read.Host, until)
		detail = fmt.Sprintf("Tasks: %s.\n\nWait: each resumes on its own after the reset, as with no answer. "+
			"Move: `engine host move %s --harness %s` pauses %s, every harness, until `engine host resume %s`, "+
			"and resumes every %s task running there, limited or not, on another host now, from what its branch has on origin.",
			strings.Join(read.Tasks, ", "), read.Host, read.Harness, read.Host, read.Host, read.Harness)
	} else {
		ask.MoveHost, ask.MoveHarness = read.MoveHost, read.MoveHarness
		move = ChoiceMoveOne
		from := "keeping its worktree"
		if read.MoveHost != read.Host {
			from = "from what its branch has on origin, once its window here pushes it"
		}
		lead = fmt.Sprintf("%s is at %s's limit on %s until %s.", read.Tasks[0], read.Harness, read.Host, until)
		detail = fmt.Sprintf("Wait: it resumes on its own after the reset, as with no answer. "+
			"Move: `engine task move %s --harness %s --host %s` resumes it there now, %s.",
			read.Tasks[0], read.MoveHarness, read.MoveHost, from)
	}
	recommended := 1
	if read.Wait {
		recommended = 0
	}
	choices := []string{ChoiceWaitReset, move}
	parts := NoticeOf(NoticeFleetQuestion, lead, detail, "")
	if read.Advice != "" {
		parts.Recommend = "Recovery recommends " + choices[recommended] + "."
		parts.Detail = Paragraphs(parts.Detail, read.Advice)
	}
	u := tx.AppendMessage(coordinatorActor, Request{Recipient: "operator", RequiresReply: true,
		Choices: choices, Recommended: &recommended, Class: "environment"}, "ask",
		parts, s.now())
	u.Host = read.Host
	tx.PutUpdate(u)
	ask.Question = u.ID
	return ask
}

// actOnLimit runs the operator's answer to host × harness's limit question
// once: the question's move is its second choice, and the answer the first
// line of its resolution.
func (s Service) actOnLimit(tx *Tx, host, harness string) error {
	rec := tx.Host(host)
	ask := rec.Limits[harness]
	by := tx.Resolution(ask.Question)
	if ask.Acted || by == 0 || len(ask.Tasks) == 0 {
		return nil
	}
	ask.Acted = true
	rec.Limits[harness] = ask
	tx.PutHost(host, rec)
	q := tx.update(ask.Question)
	answer, _, _ := strings.Cut(tx.update(by).Body, "\n")
	if len(q.Choices) < 2 || answer != q.Choices[1] {
		return nil
	}
	// The operator's answer is their go-ahead, confirming a move off a host
	// the coordinator could not read since.
	as := Actor{Name: coordinatorActor.Name, Role: "operator"}
	var note string
	if ask.Group {
		out, err := s.moveHostTasks(tx, as, Request{Op: "host-move", ID: host, Move: &MoveRequest{Harness: harness, Confirm: true}}, true)
		if note, err = refusedNote(err, by, "move the "+harness+" tasks of "+host); err != nil {
			return err
		}
		if note == "" {
			move := ChoiceMove
			if tx.Host(host).PauseSubscriptionsOnly {
				move = moveSubscriptions
			}
			note = answerNote(host, move, by, out.Host.Moved, out.Host.Left)
		}
	} else {
		id := ask.Tasks[0]
		if at := tx.attempt(tx.item(id).Attempt); at.State == "ended" || at.Host != host || at.Harness != harness || at.APIKeyName != "" {
			s.hostNote(tx, host, fmt.Sprintf("As answered in update %d, the coordinator would move %s, but it no longer runs %s on %s: nothing was moved.", by, id, harness, host))
			return nil
		}
		_, err := s.moveTask(tx, as, Request{Op: "task-move", ID: id, Move: &MoveRequest{Host: ask.MoveHost, Harness: ask.MoveHarness, Confirm: true}})
		if note, err = refusedNote(err, by, "move "+id); err != nil {
			return err
		}
		if note == "" {
			note = fmt.Sprintf("As answered in update %d, the coordinator moved %s to %s on %s.", by, id, ask.MoveHarness, ask.MoveHost)
		}
	}
	s.hostNote(tx, host, note)
	return nil
}

// refusedNote tells the operator that the answer in update by could not
// do what, when the server refused it; another error is returned.
func refusedNote(err error, by int, what string) (string, error) {
	var p *Problem
	switch {
	case err == nil:
		return "", nil
	case errors.As(err, &p):
		return fmt.Sprintf("As answered in update %d, the coordinator tried to %s, but the server refused: %s.", by, what, p.Message), nil
	}
	return "", err
}
