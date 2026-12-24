package control

import (
	"context"
	"fmt"
	"time"
)

// The updates on a question that record the agent decider's runs on it, each
// a reply to it by the coordinator. A run starts, and then its answer
// resolves the question, or it ends: dropped, when the question moved on
// under it, after which another may start; failed; or handed back, after
// which only the operator may answer. The question itself stays open.
const (
	KindDeciderStarted  = "decider-started"
	KindDeciderDropped  = "decider-dropped"
	KindDeciderFailed   = "decider-failed"
	KindDeciderHandBack = "decider-handed-back"
)

const deciderKinds = "'" + KindDeciderStarted + "','" + KindDeciderDropped + "','" + KindDeciderFailed + "','" + KindDeciderHandBack + "'"

// DeciderTurn is an open question the agent decider is due on, or one a run
// has started on and not ended.
type DeciderTurn struct {
	Question Update
	// Due is since when the agent may answer.
	Due time.Time
	// Run is the started update of the run on it, or 0.
	Run int
}

// DeciderOutcome is how a decider's run ended: Failed or Dropped says why it
// gave no answer, HandBack that the operator must answer; else Decision is
// its answer. Reason and Undo are its own words.
type DeciderOutcome struct {
	Failed, Dropped        string
	HandBack               bool
	Decision, Reason, Undo string
}

// deciderRun is the newest update of a decider's run on question id.
func (tx *Tx) deciderRun(id int) Update {
	u, _ := fetch[Update](tx, "SELECT data FROM updates WHERE reply_to=? AND kind IN ("+deciderKinds+") ORDER BY id DESC LIMIT 1", id)
	return u
}

// deciderDue reports whether a run may start on q now, and since when.
func (s Service) deciderDue(tx *Tx, q Update) (time.Time, bool) {
	due, by, ok := tx.decided(q)
	return due, ok && by == DeciderAgent && !s.now().Before(due)
}

// DeciderTurns are the questions the coordinator starts, or follows, a
// decider on, oldest first.
func (s Service) DeciderTurns() ([]DeciderTurn, error) {
	var out []DeciderTurn
	err := s.Store.Read(context.Background(), func(tx *Tx) error {
		for q := range tx.openAsks() {
			switch run := tx.deciderRun(q.ID); run.Kind {
			case KindDeciderStarted:
				out = append(out, DeciderTurn{Question: q, Run: run.ID})
			case "", KindDeciderDropped:
				if due, ok := s.deciderDue(tx, q); ok {
					out = append(out, DeciderTurn{Question: q, Due: due})
				}
			}
		}
		return nil
	})
	return out, err
}

// StartDecider records that a decider runs on a question, as where says, and
// returns the run. It is 0 when the question no longer awaits one.
func (s Service) StartDecider(question int, where string) (int, error) {
	run := 0
	err := s.write(func(tx *Tx) error {
		q, last := tx.update(question), tx.deciderRun(question)
		if _, ok := s.deciderDue(tx, q); !ok || tx.Resolution(q.ID) != 0 || last.Kind != "" && last.Kind != KindDeciderDropped {
			return nil
		}
		run = s.deciderUpdate(tx, q, KindDeciderStarted, where)
		return nil
	})
	return run, err
}

func (s Service) deciderUpdate(tx *Tx, q Update, kind, body string) int {
	u := tx.AppendUpdate(coordinatorActor, Request{ID: q.Item, ReplyTo: q.ID}, kind, body, s.now())
	if q.Task != "" {
		u.Task = q.Task
		tx.PutUpdate(u)
	}
	return u.ID
}

// EndDecider records how a run ended, in one transaction with what follows:
// its decision, the recommendation when it failed, or a notice to the
// operator. A run that already ended, and one whose question was answered
// meanwhile, change nothing. One whose question the agent may no longer
// decide, because the conversation went on or a setting changed, is dropped.
func (s Service) EndDecider(run int, o DeciderOutcome) error {
	return s.write(func(tx *Tx) error {
		q := tx.update(tx.update(run).ReplyTo)
		if q.ID == 0 || tx.Resolution(q.ID) != 0 || tx.deciderRun(q.ID).ID != run {
			return nil
		}
		if _, ok := s.deciderDue(tx, q); !ok && o.Dropped == "" {
			o = DeciderOutcome{Dropped: "The conversation went on or the unattended setting changed while the decider ran."}
		}
		switch {
		case o.Dropped != "":
			s.deciderUpdate(tx, q, KindDeciderDropped, o.Dropped)
		case o.Failed != "":
			s.deciderUpdate(tx, q, KindDeciderFailed, o.Failed)
			if recommends(q) {
				s.recommend(tx, q, "The agent decider gave no answer: "+o.Failed+".")
				return nil
			}
			s.deciderNotice(tx, q, fmt.Sprintf("Question %d waits for you: the agent decider gave no answer and it has no recommendation.", q.ID), o.Failed)
		case o.HandBack:
			s.deciderUpdate(tx, q, KindDeciderHandBack, o.Reason)
			s.deciderNotice(tx, q, fmt.Sprintf("Question %d waits for you: the agent decider handed it back.", q.ID), o.Reason)
		default:
			s.recordDecision(tx, q, DeciderAgent, Request{Body: o.Decision, DecisionWhy: o.Reason, Undo: o.Undo})
		}
		return nil
	})
}

// deciderNotice tells the operator that a question the decider left waits.
func (s Service) deciderNotice(tx *Tx, q Update, lead, why string) {
	next := fmt.Sprintf("engine resolve %d \"<answer>\"", q.ID)
	tx.AppendMessage(coordinatorActor, Request{ID: q.Item, Recipient: "operator"}, "say", NoticeOf(NoticeWarning, lead, why, next), s.now())
}
