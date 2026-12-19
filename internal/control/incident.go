package control

import (
	"cmp"
	"database/sql"
	"time"
)

// Incident is one recovery incident: a cause the coordinator observed on a
// target, at one execution generation (incident_ops.go). Class, cause,
// action and mode are the recovery policy's strings; this package reads
// none of them but ModeAdvise. Only the coordinator writes an incident.
type Incident struct {
	ID      string `json:"id"`
	Version int    `json:"version"`
	IncidentKey
	// Attempt and Run are the execution the incident was opened on.
	Attempt string `json:"attempt,omitempty"`
	Run     string `json:"run,omitempty"`
	// Parent is the fleet incident this one is correlated under.
	Parent string `json:"parent,omitempty"`
	// State is derived from the record on every write (deriveState).
	State        string           `json:"state"`
	Opened       time.Time        `json:"opened"`
	Seen         time.Time        `json:"seen"`
	Observations int              `json:"observations"`
	Evidence     RecoveryEvidence `json:"evidence"`
	Rounds       []RecoveryRound  `json:"rounds,omitempty"`
	Actions      []RecoveryAction `json:"actions,omitempty"`
	// Escalated is when the escalation was sent; Escalation is what it said.
	Escalated  time.Time `json:"escalated,omitzero"`
	Escalation string    `json:"escalation,omitempty"`
	Closed     time.Time `json:"closed,omitzero"`
	Reason     string    `json:"close_reason,omitempty"`
}

// IncidentKey identifies an open incident: at most one is open per key.
// Target is the affected item, or Host the affected host for a host
// incident, never both: a target's host is its attempt's. Generation is the
// affected execution generation, such as an attempt, a run, or a host's
// tmux start.
type IncidentKey struct {
	Class      string `json:"class"`
	Cause      string `json:"cause"`
	Target     string `json:"target,omitempty"`
	Host       string `json:"host,omitempty"`
	Generation string `json:"generation,omitempty"`
}

// RecoveryEvidence is a bounded, redacted summary and references to where
// the evidence lives: never raw logs, transcripts or secrets.
type RecoveryEvidence struct {
	Summary string   `json:"summary,omitempty"`
	Refs    []string `json:"refs,omitempty"`
}

// RecoveryRound is one diagnosis round. It is recorded when it starts,
// before its diagnostician is dispatched.
type RecoveryRound struct {
	Key     string `json:"key"`
	Harness string `json:"harness,omitempty"`
	Policy  string `json:"policy,omitempty"`
	// Prompt is the version of the prompt and answer schema it ran.
	Prompt  string    `json:"prompt,omitempty"`
	Started time.Time `json:"started"`
	Ended   time.Time `json:"ended,omitzero"`
	// Millis is the round's duration, set when it ends.
	Millis  int64    `json:"duration_ms,omitempty"`
	Cost    *float64 `json:"cost_usd,omitempty"`
	Outcome string   `json:"outcome,omitempty"`
	// NextCheck is when the coordinator looks at the incident again after
	// the round, as its end records it; zero for no scheduled check.
	NextCheck time.Time `json:"next_check,omitzero"`
}

// RecoveryAction is one proposed or applied action. An action in mode
// ModeAdvise is a proposal, never applied; any other records the intent to
// apply it, before it is applied, and is in flight on its target until it is
// verified, fails or is superseded.
type RecoveryAction struct {
	Key       string    `json:"key"`
	Round     string    `json:"round,omitempty"`
	Action    string    `json:"action"`
	Target    string    `json:"target"`
	Reason    string    `json:"reason,omitempty"`
	Evidence  []string  `json:"evidence,omitempty"`
	Success   string    `json:"success_signal,omitempty"`
	NextCheck time.Time `json:"next_check,omitzero"`
	Mode      string    `json:"mode"`
	Status    string    `json:"status"`
	Recorded  time.Time `json:"recorded"`
	Applied   time.Time `json:"applied,omitzero"`
	Settled   time.Time `json:"settled,omitzero"`
	Result    string    `json:"result,omitempty"`
	// Seen is what the intent saw of its target, which the apply check
	// compares (seen).
	Seen ActionSeen `json:"seen"`
}

// ActionSeen is the target as an action's intent found it.
type ActionSeen struct {
	Version int    `json:"version,omitempty"`
	Attempt string `json:"attempt,omitempty"`
	Run     string `json:"run,omitempty"`
	Update  int    `json:"update,omitempty"`
	Host    string `json:"host,omitempty"`
	// HostChanges is the host's count of pause changes and moves, and
	// Questions its open fleet questions.
	HostChanges int   `json:"host_changes,omitempty"`
	Questions   []int `json:"questions,omitempty"`
	// PlanStopped is when the target's plan, or the target plan, last stopped.
	PlanStopped time.Time `json:"plan_stopped,omitzero"`
}

// RecoveryBudget counts what recovery spent on one class and subject (the
// target item, else the host) across its incidents and attempts, until the
// coordinator records verified progress (incident-progress).
type RecoveryBudget struct {
	Class         string         `json:"class"`
	Subject       string         `json:"subject"`
	Rounds        int            `json:"rounds"`
	Interventions int            `json:"interventions"`
	Actions       map[string]int `json:"actions,omitempty"`
	Reset         time.Time      `json:"reset,omitzero"`
	ResetReason   string         `json:"reset_reason,omitempty"`
}

// The incident states.
const (
	IncidentOpen       = "open"
	IncidentDiagnosing = "diagnosing"
	IncidentActing     = "acting"
	IncidentVerifying  = "verifying"
	IncidentEscalated  = "escalated"
	IncidentClosed     = "closed"
)

// The action statuses: a proposal, an intent, then applied, and settled as
// verified, failed or superseded.
const (
	ActionProposed   = "proposed"
	ActionIntent     = "intent"
	ActionApplied    = "applied"
	ActionVerified   = "verified"
	ActionFailed     = "failed"
	ActionSuperseded = "superseded"
)

// ModeAdvise is the mode whose actions are only recommended.
const ModeAdvise = "advise"

// inFlight reports whether the action holds its target.
func (a RecoveryAction) inFlight() bool {
	return a.Status == ActionIntent || a.Status == ActionApplied
}

// Subject is what the incident's budget counts against.
func (i Incident) Subject() string { return cmp.Or(i.Target, i.Host) }

// acting is the target of the incident's action in flight, and the host it
// acts on, or empty.
func (i Incident) acting() (string, string) {
	for _, a := range i.Actions {
		if a.inFlight() {
			return a.Target, a.Seen.Host
		}
	}
	return "", ""
}

// deriveState is the incident's state from what it records.
func (i Incident) deriveState() string {
	switch {
	case !i.Closed.IsZero():
		return IncidentClosed
	case i.has(ActionIntent):
		return IncidentActing
	case i.has(ActionApplied):
		return IncidentVerifying
	case i.diagnosing():
		return IncidentDiagnosing
	case !i.Escalated.IsZero():
		return IncidentEscalated
	}
	return IncidentOpen
}

// diagnosing reports whether a round runs: its last, as one starts only
// once the one before it ended.
func (i Incident) diagnosing() bool {
	return len(i.Rounds) > 0 && i.Rounds[len(i.Rounds)-1].Ended.IsZero()
}

func (i Incident) has(status string) bool {
	for _, a := range i.Actions {
		if a.Status == status {
			return true
		}
	}
	return false
}

// incidentSchema creates the incident tables when absent. An incident's
// open key and its action in flight are each unique among the rows that
// have one, so a second open incident or intervention cannot commit.
const incidentSchema = `CREATE TABLE IF NOT EXISTS incidents (
 id TEXT PRIMARY KEY, class TEXT NOT NULL, cause TEXT NOT NULL, target TEXT NOT NULL DEFAULT '',
 host TEXT NOT NULL DEFAULT '', generation TEXT NOT NULL DEFAULT '', parent TEXT NOT NULL DEFAULT '',
 state TEXT NOT NULL, acting TEXT NOT NULL DEFAULT '', acting_host TEXT NOT NULL DEFAULT '', data TEXT NOT NULL);
CREATE UNIQUE INDEX IF NOT EXISTS incidents_open ON incidents(class, cause, target, host, generation) WHERE state<>'closed';
CREATE INDEX IF NOT EXISTS incidents_state ON incidents(state);
CREATE INDEX IF NOT EXISTS incidents_closed ON incidents(state, julianday(json_extract(data,'$.closed'))) WHERE state='closed';
CREATE INDEX IF NOT EXISTS incidents_parent ON incidents(parent);
CREATE INDEX IF NOT EXISTS incidents_generation ON incidents(generation, class);
CREATE UNIQUE INDEX IF NOT EXISTS incidents_acting ON incidents(acting) WHERE acting<>'';
CREATE INDEX IF NOT EXISTS incidents_acting_host ON incidents(acting_host) WHERE acting_host<>'';
CREATE TABLE IF NOT EXISTS recovery_budgets (
 class TEXT NOT NULL, subject TEXT NOT NULL, data TEXT NOT NULL, PRIMARY KEY(class, subject)) WITHOUT ROWID;
`

// Incident is the incident with this ID.
func (t *Tx) Incident(id string) (Incident, bool) {
	return fetch[Incident](t, "SELECT data FROM incidents WHERE id=?", id)
}

// OpenIncident is the incident open under key, if any.
func (t *Tx) OpenIncident(k IncidentKey) (Incident, bool) {
	return fetch[Incident](t, "SELECT data FROM incidents WHERE class=? AND cause=? AND target=? AND host=? AND generation=? AND state<>'closed'",
		k.Class, k.Cause, k.Target, k.Host, k.Generation)
}

// Incidents are the incidents keyed k, open or closed, by ID.
func (t *Tx) Incidents(k IncidentKey) []Incident {
	return fetchAll[Incident](t, "SELECT data FROM incidents WHERE class=? AND cause=? AND target=? AND host=? AND generation=?"+byNumber,
		k.Class, k.Cause, k.Target, k.Host, k.Generation)
}

// OpenIncidents are the incidents not closed, by ID: what the next pass
// resumes.
func (t *Tx) OpenIncidents() []Incident {
	// Two ranges, not <>, so the state index answers it.
	return fetchAll[Incident](t, "SELECT data FROM incidents WHERE state<'closed' OR state>'closed'"+byNumber)
}

// IncidentsUnder are the incidents correlated under fleet incident parent, by ID.
func (t *Tx) IncidentsUnder(parent string) []Incident {
	return fetchAll[Incident](t, "SELECT data FROM incidents WHERE parent=?"+byNumber, parent)
}

// IncidentActingOn is the incident with an action in flight on target, if any.
func (t *Tx) IncidentActingOn(target string) (Incident, bool) {
	return fetch[Incident](t, "SELECT data FROM incidents WHERE acting=? AND acting<>''", target)
}

// IncidentActingOnHost is an incident with an action in flight on host, or
// on an item there, if any.
func (t *Tx) IncidentActingOnHost(host string) (Incident, bool) {
	return fetch[Incident](t, "SELECT data FROM incidents WHERE acting_host=? AND acting_host<>''"+byNumber+" LIMIT 1", host)
}

// OperatorAnsweredAfter reports whether the operator replied to or resolved
// any of questions after the update numbered after.
func (t *Tx) OperatorAnsweredAfter(questions []int, after int) bool {
	n := 0
	t.rows(func(rows *sql.Rows) error { n++; return nil }, "SELECT 1 FROM json_each(?) q CROSS JOIN updates r ON r.reply_to=q.value"+
		" WHERE r.id>? AND +r.author='operator' LIMIT 1", idList(questions), after)
	return n > 0
}

// PutIncident stores inc under its ID, with its derived state.
func (t *Tx) PutIncident(inc Incident) {
	t.mustWrite()
	inc.State = inc.deriveState()
	// Only the ID upserts: a row breaking either other unique index fails
	// the write instead of replacing the incident it conflicts with.
	target, host := inc.acting()
	t.exec("INSERT INTO incidents(id,class,cause,target,host,generation,parent,state,acting,acting_host,data) VALUES(?,?,?,?,?,?,?,?,?,?,?)"+
		" ON CONFLICT(id) DO UPDATE SET class=excluded.class, cause=excluded.cause, target=excluded.target, host=excluded.host,"+
		" generation=excluded.generation, parent=excluded.parent, state=excluded.state, acting=excluded.acting,"+
		" acting_host=excluded.acting_host, data=excluded.data",
		inc.ID, inc.Class, inc.Cause, inc.Target, inc.Host, inc.Generation, inc.Parent, inc.State, target, host, t.encode(inc))
}

// RecoveryBudget is the budget of class and subject; a fresh one when none.
func (t *Tx) RecoveryBudget(class, subject string) RecoveryBudget {
	b, ok := fetch[RecoveryBudget](t, "SELECT data FROM recovery_budgets WHERE class=? AND subject=?", class, subject)
	if !ok {
		b = RecoveryBudget{Class: class, Subject: subject}
	}
	return b
}

// PutRecoveryBudget stores b under its class and subject.
func (t *Tx) PutRecoveryBudget(b RecoveryBudget) {
	t.mustWrite()
	t.exec("INSERT OR REPLACE INTO recovery_budgets(class,subject,data) VALUES(?,?,?)", b.Class, b.Subject, t.encode(b))
}

// NewestUpdate is the sequence of the newest update, or 0.
func (t *Tx) NewestUpdate() int {
	var id int
	t.rows(func(rows *sql.Rows) error { return rows.Scan(&id) }, "SELECT COALESCE(MAX(id), 0) FROM updates")
	return id
}

// OperatorWroteAfter reports whether the operator wrote an update about item
// after the update numbered after, the newest of all when the intent was
// recorded: in a command, in its session's pane, or as an answer, typed or
// in a command, to a plan question the item's session asked. The unary pluses
// keep the planner on the item, task and reply indexes: the operator writes
// most updates.
func (t *Tx) OperatorWroteAfter(item string, after int) bool {
	n := 0
	t.rows(func(rows *sql.Rows) error { return rows.Scan(&n) }, "SELECT EXISTS (SELECT 1 FROM updates WHERE item=?1 AND id>?2"+
		" AND (+author='operator' OR +kind IN ('"+KindPaneMessage+"','"+KindPaneAnswer+"'))) OR EXISTS (SELECT 1 FROM updates q"+
		" JOIN updates r ON r.reply_to=q.id WHERE q.task=?1 AND r.id>?2 AND (+r.author='operator' OR +r.kind='"+KindPaneAnswer+"'))", item, after)
	return n > 0
}
