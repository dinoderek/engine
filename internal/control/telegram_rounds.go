package control

import (
	"cmp"
	"fmt"
	"time"
)

// The kinds of alerts on a round.
const (
	PlanningInvites = "planning"
	// RoundInvites: it is ready, and waits for the operator.
	RoundInvites = "invite"
	// RoundAsks: a prompt in the session's window holds up its preparation.
	RoundAsks = "prompt"
	// RoundIsLate: it is not ready long after it was due.
	RoundIsLate = "late"
)

// RoundCall is something of a round that the operator is told, each once.
type RoundCall struct {
	// ID names the call among all rounds'.
	ID    string
	Kind  string
	Round Round
	// Name and Title are the initiative's. Session is the session's name, or
	// "" when it is not kept open.
	Name, Title, Session string
}

// Actionable reports whether c waits on the operator: a round to decide on, a
// prompt to answer, or a late round whose session only they open. A planning
// session is there because it was asked for, and a late round with a session is
// still being prepared.
func (c RoundCall) Actionable() bool {
	switch c.Kind {
	case RoundInvites, RoundAsks:
		return true
	case RoundIsLate:
		return c.Session == "" && !c.Round.Closed
	}
	return false
}

// Late reports whether r is not ready long after it was due.
func (r Round) Late(now time.Time) bool { return r.Open() && now.Sub(r.Due) >= RoundLate }

// RoundCalls is what the operator is to know of the rounds now. It is apart
// from every list of questions, of stuck work and of decisions: nothing waits
// for an answer to it.
func (t *Tx) RoundCalls(now time.Time) []RoundCall {
	var out []RoundCall
	for _, k := range fetchAll[KeptSession](t, "SELECT data FROM initiative_sessions WHERE initiative GLOB 'p*' AND json_extract(data,'$.open')=1 ORDER BY initiative") {
		if k.Plan != "" && k.Open && k.Announced != "" && k.valid(t, t.item(k.Initiative)) {
			out = append(out, RoundCall{ID: "planning/" + k.Current, Kind: PlanningInvites, Name: k.Name, Title: Summary(t.item(k.Plan).Title), Session: k.Name, Round: Round{Initiative: k.Initiative, Address: k.Announced}})
		}
	}
	for _, r := range fetchAll[Round](t, "SELECT data FROM initiative_rounds WHERE json_extract(data,'$.cleared') IS NULL AND json_extract(data,'$.called_off') IS NULL ORDER BY initiative,number") {
		c := RoundCall{ID: fmt.Sprintf("%s/%d", r.Initiative, r.Number), Round: r}
		in := t.item(r.Initiative)
		if in.Deleted != nil || in.State != InitiativeOpen {
			continue
		}
		c.Name, c.Title = cmp.Or(WorkName(t.item(in.Repo), in), in.ID), Summary(in.Title)
		if k, ok := t.KeptSession(in.ID); ok && k.Open {
			c.Session = k.Name
		}
		add := func(kind, id string) {
			c := c
			c.Kind, c.ID = kind, c.ID+"/"+id
			out = append(out, c)
		}
		if !r.Ready.IsZero() {
			add(RoundInvites, RoundInvites)
			continue
		}
		if r.Prompt != "" && now.Sub(r.PromptAt) >= RoundPrompt {
			add(RoundAsks, fmt.Sprintf("%s/%d", RoundAsks, r.PromptAt.Unix()))
		}
		if r.Late(now) {
			add(RoundIsLate, RoundIsLate)
		}
	}
	return out
}

// RoundOf is a round of initiative, zero when it has none of that number.
func (t *Tx) RoundOf(initiative string, number int) Round {
	r, _ := fetch[Round](t, "SELECT data FROM initiative_rounds WHERE initiative=? AND number=?", initiative, number)
	return r
}

// RoundAlert is the message sent for a RoundCall, by its ID, kept until it
// says that the call is over.
type RoundAlert struct {
	ID         string `json:"id"`
	Initiative string `json:"initiative"`
	Number     int    `json:"number"`
	Kind       string `json:"kind"`
	Message    int64  `json:"message"`
	Text       string `json:"text"`
	// Links are the addresses its buttons open.
	Links string `json:"links,omitempty"`
	// Plain is set when Telegram refused its buttons: the addresses are in
	// the text.
	Plain bool `json:"plain,omitempty"`
}

const roundAlertSchema = "CREATE TABLE IF NOT EXISTS telegram_rounds (id TEXT PRIMARY KEY, data TEXT NOT NULL) WITHOUT ROWID;\n"

// RoundAlerts are the messages on rounds that still stand.
func (t *Tx) RoundAlerts() []RoundAlert {
	return fetchAll[RoundAlert](t, "SELECT data FROM telegram_rounds ORDER BY id")
}

// SaveRoundAlert records an alert in place of the one with its ID.
func (t *Tx) SaveRoundAlert(a RoundAlert) {
	t.mustWrite()
	t.exec("INSERT OR REPLACE INTO telegram_rounds(id,data) VALUES(?,?)", a.ID, t.encode(a))
}

// DropRoundAlert forgets the alert with this ID.
func (t *Tx) DropRoundAlert(id string) {
	t.mustWrite()
	t.exec("DELETE FROM telegram_rounds WHERE id=?", id)
}
