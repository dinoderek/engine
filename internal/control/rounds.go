package control

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// The operations on an initiative's rounds. OpRound is the operator's ask
// for a re-evaluation. The other two are the initiative's own session's:
// OpRoundSaved says it kept what matters before engine compacts the
// conversation, and OpRoundReady that the round is prepared.
const (
	OpRound      = "initiative-round"
	OpRoundSaved = "initiative-saved"
	OpRoundReady = "initiative-ready"
)

// The kinds of a round: what comes next, and whether the direction is still
// right.
const (
	RoundNext   = "next"
	RoundReview = "review"
)

// How far engine is in starting a round, each step done once its record is
// there. A round that is due has none.
const (
	// RoundSaving: the session was asked to save.
	RoundSaving = "saving"
	// RoundCompacting: its conversation is being compacted, and
	// RoundRestarting: its window was closed, to open on the current engine.
	RoundCompacting = "compacting"
	RoundRestarting = "restarting"
	// RoundMoving: what it held is compacted or too fresh to be, and its
	// worktree is next.
	RoundMoving = "moving"
	// RoundPointing: only the pointer to the round is left to type, and
	// RoundBegun: the session was pointed to it.
	RoundPointing = "pointing"
	RoundBegun    = "begun"
)

const (
	// RoundSummaryMax is the most characters a round's summary has.
	RoundSummaryMax = 400
	// RoundLate is how long after it was due a round that is not ready is
	// late, and RoundPrompt how long a prompt waits before the operator is
	// told: they may be answering it.
	RoundLate   = 3 * time.Hour
	RoundPrompt = 2 * time.Minute
	// maxAddress bounds a document's address.
	maxAddress = 1000
	// savedEarly is how long before the record that it was asked to save the
	// session may say that it has: the host's reply came late.
	savedEarly = 5 * time.Minute
	// kindRound is the kind of the updates on an initiative that say what
	// became of a round.
	kindRound = "round"
)

// Round is one round of an initiative: its session prepares what the
// operator decides next, and invites them. It is no question: nothing waits
// on it, and no list of questions, of stuck work or of decisions holds it.
type Round struct {
	Initiative string `json:"initiative"`
	Number     int    `json:"number"`
	Kind       string `json:"kind"`
	// Plans are the plans whose end made it due, and Asked is set when the
	// operator asked for it.
	Plans []string  `json:"plans,omitempty"`
	Asked bool      `json:"asked,omitempty"`
	Due   time.Time `json:"due"`
	// CalledOff is when the plans that made it due were open again before it
	// started.
	CalledOff time.Time `json:"called_off,omitzero"`
	// Step is how far engine is in starting it, since StepAt, in the session
	// of Attempt.
	Step    string    `json:"step,omitempty"`
	StepAt  time.Time `json:"step_at,omitzero"`
	Attempt string    `json:"attempt,omitempty"`
	// Brief is the version the brief had when the session was asked to save,
	// and Saved when it said that it had.
	Brief int       `json:"brief,omitempty"`
	Saved time.Time `json:"saved,omitzero"`
	// Compaction is when the last compaction before engine's own began, by
	// the host's clock.
	Compaction time.Time `json:"compaction,omitzero"`
	// Note is what engine could not do for it, which the pointer tells.
	Note string `json:"note,omitempty"`
	// Points counts the pointers typed, and Again has another one typed:
	// more plans ended, or the kind changed.
	Points int  `json:"points,omitempty"`
	Again  bool `json:"again,omitempty"`
	// Prompt is what the session's window has waited for since PromptAt,
	// while it prepares.
	Prompt   string    `json:"prompt,omitempty"`
	PromptAt time.Time `json:"prompt_at,omitzero"`
	// Ready is when the session had prepared it, with Summary and a
	// Document's address or the name of a File on the initiative. Quiet is a
	// round that invites no one.
	Ready    time.Time `json:"ready,omitzero"`
	Summary  string    `json:"summary,omitempty"`
	Document string    `json:"document,omitempty"`
	File     string    `json:"file,omitempty"`
	Quiet    bool      `json:"quiet,omitempty"`
	// Address is where the operator opens the session, as last seen.
	Address string `json:"address,omitempty"`
	// Cleared is when the invitation was over, for the reason Why.
	Cleared time.Time `json:"cleared,omitzero"`
	Why     string    `json:"why,omitempty"`
}

// RoundRequest is what the operations on a round take. Kind is an OpRound's
// or an OpRoundReady's, Unchanged an OpRoundSaved's, for a brief that needed
// no change, and the rest an OpRoundReady's.
type RoundRequest struct {
	Kind      string `json:"kind,omitempty"`
	Unchanged bool   `json:"unchanged,omitempty"`
	Summary   string `json:"summary,omitempty"`
	Document  string `json:"document,omitempty"`
	File      string `json:"file,omitempty"`
	Quiet     bool   `json:"quiet,omitempty"`
}

const roundSchema = "CREATE TABLE IF NOT EXISTS initiative_rounds (initiative TEXT NOT NULL, number INTEGER NOT NULL, data TEXT NOT NULL," +
	" PRIMARY KEY(initiative, number)) WITHOUT ROWID;\n"

// Open reports whether r is still to be prepared.
func (r Round) Open() bool { return r.CalledOff.IsZero() && r.Ready.IsZero() }

// Started reports whether engine did anything for r yet.
func (r Round) Started() bool { return r.Step != "" }

// Rounds are the rounds of initiative, oldest first.
func (t *Tx) Rounds(initiative string) []Round {
	return fetchAll[Round](t, "SELECT data FROM initiative_rounds WHERE initiative=? ORDER BY number", initiative)
}

// round is initiative's last round, zero when it had none.
func (t *Tx) round(initiative string) Round {
	r, _ := fetch[Round](t, "SELECT data FROM initiative_rounds WHERE initiative=? ORDER BY number DESC LIMIT 1", initiative)
	return r
}

// OpenRound is initiative's round that is due or being prepared, nil when
// there is none.
func (t *Tx) OpenRound(initiative string) *Round {
	if r := t.round(initiative); r.Number > 0 && r.Open() {
		return &r
	}
	return nil
}

func (t *Tx) putRound(r Round) {
	t.mustWrite()
	t.exec("INSERT OR REPLACE INTO initiative_rounds(initiative,number,data) VALUES(?,?,?)", r.Initiative, r.Number, t.encode(r))
}

// planEnded records that plan was finished or dropped, wherever that was
// done; a task makes no round. An approved plan of an open initiative makes a round due there, one
// for all that end before it is ready.
func (s Service) planEnded(tx *Tx, plan Item) {
	if plan.Kind != "plan" {
		return
	}
	link := linkOf(tx, plan)
	if link == nil || plan.ApprovedVersion == 0 || tx.item(link.ID).State != InitiativeOpen {
		return
	}
	if r := tx.OpenRound(link.ID); r != nil {
		if !slices.Contains(r.Plans, plan.ID) {
			r.Plans, r.Again = append(r.Plans, plan.ID), true
			tx.putRound(*r)
		}
		return
	}
	s.dueRound(tx, coordinatorActor, Round{Initiative: link.ID, Kind: firstKind(tx, link.ID, plan.ID), Plans: []string{plan.ID}},
		plan.ID+" is "+StateWord(plan.State))
}

// dueRound stores r as the next round of its initiative.
func (s Service) dueRound(tx *Tx, a Actor, r Round, why string) Round {
	r.Number, r.Due, r.Brief = tx.round(r.Initiative).Number+1, s.now(), briefVersion(tx, tx.item(r.Initiative))
	tx.putRound(r)
	tx.AppendUpdate(a, Request{ID: r.Initiative}, kindRound, fmt.Sprintf("round %d is due: %s, as %s", r.Number, roundName(r.Kind), why), r.Due)
	return r
}

// firstKind is the kind of the round that plan's end makes due: a
// re-evaluation when others of the initiative had ended before it, and none
// was ever looked at in a round.
func firstKind(tx *Tx, initiative, plan string) string {
	if slices.ContainsFunc(tx.Rounds(initiative), func(r Round) bool { return r.CalledOff.IsZero() }) {
		return RoundNext
	}
	if slices.ContainsFunc(tx.PlansOfInitiative(initiative), func(p Item) bool { return p.ID != plan && ended(p) }) {
		return RoundReview
	}
	return RoundNext
}

func roundName(kind string) string {
	if kind == RoundReview {
		return "a re-evaluation"
	}
	return "the next step"
}

// planBack takes plan, which is open again or no longer in initiative, out of
// the round its end made due. One that has not started is called off when
// nothing else made it due.
func (s Service) planBack(tx *Tx, initiative, plan string) {
	r := tx.OpenRound(initiative)
	if r == nil || r.Started() || !slices.Contains(r.Plans, plan) {
		return
	}
	r.Plans = slices.DeleteFunc(r.Plans, func(id string) bool { return id == plan })
	if len(r.Plans) == 0 && !r.Asked {
		r.CalledOff = s.now()
		tx.AppendUpdate(coordinatorActor, Request{ID: initiative}, kindRound, fmt.Sprintf("round %d is called off: %s is open again, or gone", r.Number, plan), r.CalledOff)
	}
	tx.putRound(*r)
}

// roundField refuses what a round's operations take on any other, and them
// without it.
func roundField(r Request) error {
	if (r.Round != nil) != slices.Contains([]string{OpRound, OpRoundSaved, OpRoundReady}, r.Op) {
		return problem(400, "only an initiative's round, saved and ready take a round, and each takes one")
	}
	return nil
}

// roundOp runs an operation on the rounds of the initiative item.
func (s Service) roundOp(tx *Tx, a Actor, item Item, r Request) (Response, error) {
	var err error
	switch {
	case r.Op == OpRound:
		err = s.askRound(tx, a, item, *r.Round)
	case initiativeSession(tx, a).ID == "":
		return Response{}, problem(403, "only the session of %s prepares its rounds", item.ID)
	case r.Op == OpRoundSaved:
		err = s.savedRound(tx, a, item, r.Round.Unchanged)
	default:
		err = s.readyRound(tx, a, item, *r.Round)
	}
	if err != nil {
		return Response{}, err
	}
	round := tx.round(item.ID)
	return Response{Initiative: &InitiativeView{Item: *slim(item), Round: &round}}, nil
}

// askRound makes the open round of item a re-evaluation, or a new one due, as
// the operator asks.
func (s Service) askRound(tx *Tx, a Actor, item Item, r RoundRequest) error {
	if err := operator(a); err != nil {
		return err
	}
	if r != (RoundRequest{Kind: RoundReview}) {
		return problem(400, "the operator asks for a re-evaluation (--review): a plan's end makes any other round due")
	}
	if item.State != InitiativeOpen {
		return problem(409, "%s is %s", item.ID, item.State)
	}
	open := tx.OpenRound(item.ID)
	if open == nil {
		s.dueRound(tx, a, Round{Initiative: item.ID, Kind: RoundReview, Asked: true}, "the operator asked")
		return nil
	}
	if open.Kind == RoundReview {
		return problem(409, "round %d of %s is a re-evaluation already, and not ready yet", open.Number, item.ID)
	}
	open.Kind, open.Asked, open.Again = RoundReview, true, true
	tx.putRound(*open)
	tx.AppendUpdate(a, Request{ID: item.ID}, kindRound, fmt.Sprintf("round %d is a re-evaluation: the operator asked", open.Number), s.now())
	return nil
}

// savedRound records that the session of item kept in its brief what the
// conversation holds. It has to have changed the brief since it was asked, or
// say that nothing needed it.
func (s Service) savedRound(tx *Tx, a Actor, item Item, unchanged bool) error {
	r := tx.OpenRound(item.ID)
	switch {
	case r == nil || r.Started() && r.Step != RoundSaving:
		return problem(409, "engine did not ask %s to save", item.ID)
	case unchanged || !r.Saved.IsZero():
	case briefVersion(tx, item) <= r.Brief:
		return problem(409, "the brief of %s has not changed since engine asked: save what is worth keeping to it, or say with --unchanged that nothing is", item.ID)
	}
	r.Saved = s.now()
	tx.putRound(*r)
	text := "saved to the brief"
	if unchanged {
		text = "nothing to save"
	}
	tx.AppendUpdate(a, Request{ID: item.ID}, kindRound, fmt.Sprintf("round %d: %s", r.Number, text), r.Saved)
	return nil
}

// briefVersion is the version item had when its brief last changed.
func briefVersion(tx *Tx, item Item) int {
	b, _ := tx.BriefAt(item.ID, item.Version)
	return b.Version
}

// readyRound records that the open round of item is prepared, which invites
// the operator unless it is quiet. A round whose invitation stands may be
// given again, with another summary or document.
func (s Service) readyRound(tx *Tx, a Actor, item Item, want RoundRequest) error {
	r := tx.round(item.ID)
	switch {
	case r.Number == 0 || !r.CalledOff.IsZero():
		return problem(409, "no round of %s is due: a plan's end makes one due, or the operator with engine initiative round %s --review", item.ID, item.ID)
	case !r.Cleared.IsZero():
		return problem(409, "round %d of %s is over: %s", r.Number, item.ID, r.Why)
	case r.Step != RoundBegun:
		return problem(409, "round %d of %s has not started: engine types a line here once it does", r.Number, item.ID)
	case want.Kind != r.Kind:
		return problem(409, "round %d of %s is of the kind %s: only the operator asks for another", r.Number, item.ID, r.Kind)
	}
	if err := allRecorded(tx, item); err != nil {
		return err
	}
	if err := s.presents(tx, a, item, &want); err != nil {
		return err
	}
	r.Ready, r.Prompt, r.PromptAt, r.Again = s.now(), "", time.Time{}, false
	r.Summary, r.Document, r.File, r.Quiet = want.Summary, want.Document, want.File, want.Quiet
	text := fmt.Sprintf("round %d is ready: %s\n%s\nDocument: %s", r.Number, roundName(r.Kind), r.Summary, cmp.Or(r.Document, r.File))
	if r.Quiet {
		r.Cleared, r.Why = r.Ready, "it invited no one"
		text = fmt.Sprintf("round %d is done, with no invitation: an approved plan goes on\n%s", r.Number, r.Summary)
	}
	if s.Sight != nil {
		r.Address = cmp.Or(s.Sight(a.Attempt).Address, r.Address)
	}
	tx.putRound(r)
	tx.AppendUpdate(a, Request{ID: item.ID}, kindRound, text, r.Ready)
	return nil
}

// allRecorded refuses while an ended plan of the initiative item has no result
// or no lesson, and names each.
func allRecorded(tx *Tx, item Item) error {
	var lacking []string
	for _, p := range tx.PlansOfInitiative(item.ID) {
		if !unrecorded(p) {
			continue
		}
		what := "a result and a lesson"
		switch {
		case p.Initiative.Result != "":
			what = "a lesson"
		case p.Initiative.Lesson != "":
			what = "a result"
		}
		lacking = append(lacking, p.ID+" lacks "+what)
	}
	if len(lacking) == 0 {
		return nil
	}
	return problem(409, "%s: record them with engine plan edit <plan> --version <n> --result <text> --lesson <text>, then run this again", strings.Join(lacking, "; "))
}

// presents checks what a ready round gives the operator.
func (s Service) presents(tx *Tx, a Actor, item Item, want *RoundRequest) error {
	want.Summary = strings.Join(strings.Fields(want.Summary), " ")
	if n := utf8.RuneCountInString(want.Summary); n == 0 || n > RoundSummaryMax {
		return problem(400, "a round's summary has 1 to %d characters, not %d", RoundSummaryMax, n)
	}
	switch {
	case want.Unchanged:
		return problem(400, "only saved takes --unchanged")
	case want.Quiet && (want.Kind != RoundNext || want.Document != "" || want.File != ""):
		return problem(400, "only a next step is quiet, and it has no document")
	case want.Quiet && !slices.ContainsFunc(tx.PlansOfInitiative(item.ID), goesOn):
		return problem(409, "no approved plan of %s runs or waits to start: invite the operator, with a document", item.ID)
	case want.Quiet:
		return nil
	case (want.Document == "") == (want.File == ""):
		return problem(400, "a round has one document: its address, or a file on the initiative")
	case want.Document != "":
		return s.checkDocument(tx.attempt(a.Attempt).Harness, want.Document)
	}
	if f, hidden := tx.initiativeFile(item.ID, want.File, 0); f.Name == "" || hidden {
		return problem(404, "%s has no file %q: put it there first", item.ID, want.File)
	}
	return nil
}

// goesOn reports whether p is an approved plan that runs, or starts by itself.
func goesOn(p Item) bool {
	return p.ApprovedVersion > 0 && !Closed(p.State) && p.Dropped == nil && (p.Coordinating || len(p.After) > 0)
}

// checkDocument refuses an address the harness of the session would not give
// a document of its own: the operator taps it in a message from engine.
func (s Service) checkDocument(harness, address string) error {
	if s.CheckDocument == nil {
		return problem(400, "this server takes no document's address: put the document on the initiative and give --file")
	}
	if len(address) > maxAddress {
		return problem(400, "a document's address has at most %d bytes", maxAddress)
	}
	if err := s.CheckDocument(harness, address); err != nil {
		return problem(400, "%v. Without such a document, put a file on the initiative and give --file", err)
	}
	return nil
}

// clearInvitations ends the invitations of initiative that still stand.
func (s Service) clearInvitations(tx *Tx, initiative, why string) {
	s.clearBefore(tx, initiative, why, s.now())
}

// clearBefore ends those of initiative that were ready by at.
func (s Service) clearBefore(tx *Tx, initiative, why string, at time.Time) {
	for _, r := range tx.Rounds(initiative) {
		if !r.Ready.IsZero() && !r.Ready.After(at) && r.Cleared.IsZero() {
			r.Cleared, r.Why = s.now(), why
			tx.putRound(r)
		}
	}
}

// endRounds ends what stands of the rounds of initiative.
func (s Service) endRounds(tx *Tx, initiative, why string) {
	s.clearInvitations(tx, initiative, why)
	if r := tx.OpenRound(initiative); r != nil {
		r.CalledOff, r.Why = s.now(), why
		tx.putRound(*r)
	}
}

// invited ends the invitations of initiative, if it is one, that stand when
// the operator types in its session at at: they are there.
func (s Service) invited(tx *Tx, initiative string, at time.Time) {
	s.clearBefore(tx, initiative, "the operator is in the session", at)
}

// RoundStep records that engine did step of the open round of attempt's
// session, which was as in was when it did, and with change what else it now
// knows of it. The round's first step ends the invitation of the one before.
func (s Service) RoundStep(attempt string, was Round, step string, change func(*Round)) error {
	return s.changeKept(attempt, func(tx *Tx, item Item, at Attempt, _ *KeptSession) error {
		r := tx.OpenRound(item.ID)
		if r == nil || r.Number != was.Number {
			return problem(409, "round %d of %s is not open", was.Number, item.ID)
		}
		if !r.Started() {
			s.clearInvitations(tx, item.ID, "the next round started")
		}
		now := s.now()
		r.Step, r.StepAt, r.Attempt = step, now, at.ID
		switch step {
		case RoundSaving:
			if now.Sub(r.Saved) > savedEarly {
				r.Saved, r.Brief = time.Time{}, briefVersion(tx, item)
			}
		case RoundBegun:
			// What changed while the line was typed is told by another.
			r.Points, r.Again = r.Points+1, r.Kind != was.Kind || len(r.Plans) != len(was.Plans)
		}
		if change != nil {
			change(r)
		}
		tx.putRound(*r)
		return nil
	})
}

// RoundSeen records what attempt's window shows while its initiative has a
// round: the address of the session, and what it waits for, if the round is
// being prepared.
func (s Service) RoundSeen(attempt, address, waitingFor string) error {
	return s.changeKept(attempt, func(tx *Tx, item Item, _ Attempt, _ *KeptSession) error {
		r := tx.round(item.ID)
		if r.Number == 0 || !r.CalledOff.IsZero() || !r.Cleared.IsZero() {
			return nil
		}
		was, wasAt := r.Prompt, r.Address
		r.Address = cmp.Or(address, r.Address)
		switch {
		case !r.Ready.IsZero() || !r.Started() || waitingFor == "":
			r.Prompt, r.PromptAt = "", time.Time{}
		case r.Prompt == "":
			r.Prompt, r.PromptAt = waitingFor, s.now()
		}
		if r.Prompt != was || r.Address != wasAt {
			tx.putRound(r)
		}
		return nil
	})
}
