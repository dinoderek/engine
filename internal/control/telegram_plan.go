package control

import "time"

// PlanMessage is what Telegram has told of a plan it saw running, kept until
// the plan's end is told. A plan without one that is done or cancelled was
// over before Telegram first saw it, or has been told.
type PlanMessage struct {
	Plan string `json:"plan"`
	// Message is the plan's own message and Text what it shows; a zero
	// Message has not been sent.
	Message int64  `json:"message,omitempty"`
	Text    string `json:"text,omitempty"`
	// Resent is whether Message replaces one the operator deleted.
	Resent bool `json:"resent,omitempty"`
	// Started and Finished are the tasks whose start and finish need no
	// message of their own any more, Finished in the order they did.
	Started  []string `json:"started,omitempty"`
	Finished []string `json:"finished,omitempty"`
	// Told is whether the message on the plan's completion was sent.
	Told bool `json:"told,omitempty"`
}

const planMessageSchema = "CREATE TABLE IF NOT EXISTS telegram_plans (plan TEXT PRIMARY KEY, data TEXT NOT NULL) WITHOUT ROWID;\n"

// PlanMessages are the plans' messages kept, by plan.
func (t *Tx) PlanMessages() []PlanMessage {
	return fetchAll[PlanMessage](t, "SELECT data FROM telegram_plans ORDER BY plan")
}

// SavePlanMessage records m in place of its plan's last.
func (t *Tx) SavePlanMessage(m PlanMessage) {
	t.exec("INSERT OR REPLACE INTO telegram_plans(plan,data) VALUES(?,?)", m.Plan, t.encode(m))
}

// DropPlanMessage forgets plan's message.
func (t *Tx) DropPlanMessage(plan string) {
	t.exec("DELETE FROM telegram_plans WHERE plan=?", plan)
}

// FinishedAt is when item became done, zero when no update says.
func (t *Tx) FinishedAt(item string) time.Time {
	u, _ := fetch[Update](t, "SELECT data FROM updates WHERE item=? AND json_extract(data,'$.snapshot.state')='done' ORDER BY id LIMIT 1", item)
	return u.At
}
