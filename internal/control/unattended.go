package control

import (
	"cmp"
	"iter"
	"slices"
	"time"
)

const decisionSchema = `
CREATE TABLE IF NOT EXISTS unattended (item TEXT PRIMARY KEY, data TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS decision_seen (id INTEGER PRIMARY KEY);
CREATE INDEX IF NOT EXISTS updates_decisions ON updates(id) WHERE ` + listed + `;
CREATE INDEX IF NOT EXISTS updates_asks ON updates(id) WHERE kind='ask' AND requires_reply=1;`

// The deciders a setting may name, which also author what they decide.
const (
	DeciderRecommendation = "recommendation"
	DeciderAgent          = "agent"
)

type Setting struct {
	Mode    string `json:"mode,omitempty"`
	Wait    string `json:"wait,omitempty"`
	Decider string `json:"decider,omitempty"`
}

type EffectiveSetting struct {
	Setting
	Source  Setting `json:"source"`
	Version int     `json:"version"`
}

func (tx *Tx) effective(id string) EffectiveSetting {
	item := tx.item(id)
	e := EffectiveSetting{Setting: Setting{"off", "15m", DeciderRecommendation}, Source: Setting{"default", "default", "default"}, Version: item.Version}
	for _, key := range []string{item.Repo, item.Plan, id} {
		if key == "" {
			continue
		}
		v, _ := fetch[Setting](tx, "SELECT data FROM unattended WHERE item=?", key)
		if v.Mode != "" {
			e.Mode, e.Source.Mode = v.Mode, key
		}
		if v.Wait != "" {
			e.Wait, e.Source.Wait = v.Wait, key
		}
		if v.Decider != "" {
			e.Decider, e.Source.Decider = v.Decider, key
		}
	}
	return e
}

func (v Setting) change(old Setting) (Setting, error) {
	switch v.Mode {
	case "inherit":
		old = Setting{}
	case "on", "off":
		old.Mode = v.Mode
	default:
		return old, problem(400, "choose on, off or inherit")
	}
	if v.Wait != "" {
		d, err := time.ParseDuration(v.Wait)
		if err != nil || d < 0 {
			return old, problem(400, "wait must be a non-negative duration")
		}
		old.Wait = v.Wait
	}
	if v.Decider != "" {
		if v.Decider != DeciderAgent && v.Decider != DeciderRecommendation {
			return old, problem(400, "unknown decider")
		}
		old.Decider = v.Decider
	}
	return old, nil
}

func (s Service) unattended(tx *Tx, a Actor, r Request) (Response, error) {
	if r.Op == "unattended" {
		if err := operator(a); err != nil {
			return Response{}, err
		}
	}
	it, ok := tx.Item(r.ID)
	if !ok || !readable(tx, a, r.ID) {
		return Response{}, problem(404, "unknown item")
	}
	if r.Op == "unattended" {
		if r.Setting == nil {
			return Response{}, problem(400, "missing setting")
		}
		if it.Version != r.Version {
			return Response{}, problem(409, "version is %d", it.Version)
		}
		old, _ := fetch[Setting](tx, "SELECT data FROM unattended WHERE item=?", it.ID)
		v, err := r.Setting.change(old)
		if err != nil {
			return Response{}, err
		}
		tx.exec("INSERT OR REPLACE INTO unattended VALUES(?,?)", it.ID, tx.encode(v))
		it.Version++
		tx.PutItem(it)
		tx.AppendUpdate(a, Request{ID: it.ID}, "unattended", tx.encode(v), s.now())
		s.settleDue(tx)
	}
	e := tx.effective(it.ID)
	return Response{Effective: &e}, nil
}

func questionTarget(q Update) string { return cmp.Or(q.Task, q.Item) }

func eligible(class, mark string) bool {
	return mark == "" && slices.Contains(HardStopClasses, class) && !slices.Contains([]string{"data", "security", "permission", "objectives", "outward or costly"}, class)
}

// decided is how an open question is settled without the operator: from
// when, and by which decider, DeciderAgent also when a question has no
// recommendation to stand. It is false for a question that waits for them.
func (tx *Tx) decided(q Update) (due time.Time, by string, ok bool) {
	target := questionTarget(q)
	if target == "" || !eligible(q.Class, q.Reserved) || tx.reply(q.ID, "'"+KindDeciderHandBack+"'") != 0 {
		return time.Time{}, "", false
	}
	e := tx.effective(target)
	wait, err := time.ParseDuration(e.Wait)
	if err != nil || e.Mode != "on" {
		return time.Time{}, "", false
	}
	if !recommends(q) {
		e.Decider = DeciderAgent
	}
	start, chatted := tx.spoken(q, target)
	if chatted {
		wait = max(wait, 15*time.Minute)
	}
	return start.Add(wait), e.Decider, true
}

func recommends(q Update) bool {
	return q.Recommended != nil && *q.Recommended >= 0 && *q.Recommended < len(q.Choices)
}

// spoken is when the wait on q starts: at the question, or, once anyone
// chatted about it, at the last message from either side.
func (tx *Tx) spoken(q Update, target string) (time.Time, bool) {
	chat, ok := fetch[Update](tx, "SELECT data FROM updates WHERE id>? AND ((reply_to=? AND kind IN ('reply','pane-message')) OR (item=? AND kind='pane-message') OR (item=? AND author='operator' AND kind='say')) ORDER BY id DESC LIMIT 1", q.ID, q.ID, target, target)
	if !ok {
		return q.At, false
	}
	start := chat.At
	at := tx.attempt(q.Author)
	if at.ID == "" {
		at = tx.attempt(tx.item(target).Attempt)
	}
	if at.SessionSpoke.After(start) {
		start = at.SessionSpoke
	}
	if at.OperatorSpoke.After(start) {
		start = at.OperatorSpoke
	}
	return start, true
}

func immediate(tx *Tx, id string, r Request) bool {
	if r.Recommended == nil || !eligible(r.Class, r.Reserved) {
		return false
	}
	e := tx.effective(id)
	d, err := time.ParseDuration(e.Wait)
	return id != "" && err == nil && d == 0 && e.Mode == "on" && e.Decider == DeciderRecommendation
}

func deadlineSensitive(op string) bool {
	return slices.Contains([]string{"resolve", "answered", "pane-input", "decide", "say", "reply", "merge-approve", "unattended"}, op)
}

// SweepDecisions commits expired answers independently of a late reply's 409.
func (s Service) SweepDecisions() error {
	return s.write(func(tx *Tx) error { s.settleDue(tx); return nil })
}

func (s Service) settleDue(tx *Tx) bool {
	tx.expired = nil
	now := s.now()
	for q := range tx.openAsks() {
		due, by, ok := tx.decided(q)
		if !ok || by != DeciderRecommendation || now.Before(due) {
			continue
		}
		s.recommend(tx, q, "")
		if tx.expired == nil {
			tx.expired = map[int]bool{}
		}
		tx.expired[q.ID] = true
	}
	return len(tx.expired) > 0
}

// openAsks are the unresolved questions, oldest first.
func (tx *Tx) openAsks() iter.Seq[Update] {
	return tx.scan("SELECT data FROM updates u WHERE id>? AND kind='ask' AND requires_reply=1 AND NOT "+answered(resolvedKinds)+" ORDER BY id LIMIT ?", 0)
}

// recommend lets q's recommendation stand, after instead, when set, says why
// another decider did not answer.
func (s Service) recommend(tx *Tx, q Update, instead string) []Update {
	why := cmp.Or(q.Detail, "Asker’s recommended choice")
	if instead != "" {
		why = instead + " The asker’s recommendation stands. " + why
	}
	return s.recordDecision(tx, q, DeciderRecommendation, Request{Body: q.Choices[*q.Recommended], DecisionWhy: why, Undo: q.Undo})
}

func (s Service) recordDecision(tx *Tx, q Update, who string, r Request) []Update {
	a := Actor{Name: who}
	u := tx.AppendUpdate(a, Request{ID: q.Item, ReplyTo: q.ID}, "decision", r.Body, s.now())
	u.Reason, u.Undo, u.Task = r.DecisionWhy, r.Undo, q.Task
	tx.PutUpdate(u)
	out := []Update{u}
	out = append(out, s.release(tx, a, q)...)
	return append(out, s.answerOffer(tx, a, q, r.Body)...)
}
