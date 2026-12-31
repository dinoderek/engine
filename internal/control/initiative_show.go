package control

// InitiativeView is an initiative as a read shows it. OpInitiative fills in
// everything a new session needs to carry on; OpBrief only the brief it was
// asked for, and the versions there are.
type InitiativeView struct {
	FileBytes int64            `json:"file_bytes"`
	Measures  []MeasureSummary `json:"measures,omitempty"`
	// Item is the initiative, its Body the brief it has now.
	Item  Item   `json:"item"`
	Brief *Brief `json:"brief,omitempty"`
	// Briefs are the briefs it had, without their text, oldest first.
	Briefs []Brief `json:"briefs,omitempty"`
	// Plans are its plans and ideas, in order.
	Plans []InitiativePlan `json:"plans,omitempty"`
	// Running are its plans with a session open, and Waiting the other
	// unfinished ones, each with what it waits for. An idea waits for nothing.
	Running []SummaryPlan `json:"running,omitempty"`
	Waiting []SummaryPlan `json:"waiting,omitempty"`
	// Unrecorded are the IDs of the ended plans without a result or a lesson.
	Unrecorded []string `json:"unrecorded,omitempty"`
	// Findings are the open ones, oldest first.
	Findings []InitiativeFinding `json:"findings,omitempty"`
	// Unlisted counts the files that have no line in the index, which an
	// OpLoad's reply holds as the response's files.
	Unlisted int `json:"unlisted,omitempty"`
	// Outcomes are an OpOutcomes' reply.
	Outcomes []PlanOutcome `json:"outcomes,omitempty"`
	// Session is its current session, once it has had one.
	Session *SessionRow `json:"session,omitempty"`
	// Planning lists open planning sessions. Kept is the main session, even when closed.
	Planning []SessionView `json:"planning,omitempty"`
	Kept     *SessionView  `json:"kept,omitempty"`
	// Round is its last round, due, being prepared, ready or over.
	Round *Round `json:"round,omitempty"`
	// Page is its page, without the text but in an OpPage's reply, Rules what
	// its session says of the lasting rules, and Closed its close.
	Page   *InitiativePage `json:"page,omitempty"`
	Rules  *LastingRules   `json:"rules,omitempty"`
	Closed *Closing        `json:"closed,omitempty"`
	// Notes are what a change to its page, a close or a reopening led to, a
	// sentence each.
	Notes []string `json:"notes,omitempty"`
}

// InitiativePlan is one plan or idea of an initiative. Dropped is why it was
// dropped, if a reason was given.
type InitiativePlan struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Title   string `json:"title"`
	State   string `json:"state"`
	Status  string `json:"status"`
	Order   int    `json:"order"`
	Idea    bool   `json:"idea,omitempty"`
	PR      string `json:"pr,omitempty"`
	Result  string `json:"result,omitempty"`
	Lesson  string `json:"lesson,omitempty"`
	Dropped string `json:"dropped,omitempty"`
	// Approval is its approval in the initiative's session, if that is how it
	// was approved.
	Approval *SessionApproval `json:"approval,omitempty"`
}

// showInitiative is item as reads may see it: what its plans wait on in another
// repository is only an ID there.
func (s Service) showInitiative(tx *Tx, item Item, after *RecordCursor, reads reach) Response {
	if after != nil {
		out := &InitiativeView{}
		var next *RecordCursor
		out.Measures, next = tx.measureSummaries(item.ID, *after, maxBody)
		return Response{Initiative: out, RecordNext: next}
	}
	repo := tx.item(item.Repo)
	item.Name = WorkName(repo, item)
	out := InitiativeView{Item: item, Briefs: tx.Briefs(item.ID)}
	var open []Item
	for i, p := range withStatuses(tx, tx.PlansOfInitiative(item.ID)) {
		row := planRow(tx, repo, p, i+1)
		if k, ok := tx.KeptSession(p.ID); ok && k.Open && k.Initiative == item.ID {
			out.Planning = append(out.Planning, *s.keptView(tx, item, k))
		}
		out.Plans = append(out.Plans, row)
		if unrecorded(p) {
			out.Unrecorded = append(out.Unrecorded, p.ID)
		}
		if !Closed(p.State) && !row.Idea {
			open = append(open, p)
		}
	}
	work := s.unfinished(tx, open, reads)
	out.Running, out.Waiting = work.Running, work.Pending
	out.Findings = tx.OpenFindingsOf(item.ID)
	out.FileBytes = tx.initiativeBytes(item.ID)
	if at, ok := tx.Attempt(item.Attempt); ok {
		if rows := s.sessionRows(tx, []Attempt{at}); len(rows) > 0 {
			out.Session = &rows[0]
		}
	}
	out.Kept = s.sessionShown(tx, item)
	if r := tx.round(item.ID); r.Number > 0 {
		out.Round = &r
	}
	u := tx.upkeep(item.ID)
	out.Page, out.Rules, out.Closed = tx.pageOf(item.ID), u.Rules, u.Closed
	// Only the first page carries the brief, plans, findings and session.
	var next *RecordCursor
	out.Measures, next = tx.measureSummaries(item.ID, RecordCursor{}, maxBody-len(tx.encode(out)))
	return Response{Initiative: &out, RecordNext: next}
}

// unrecorded reports whether plan p of an initiative ended without a result
// or a lesson. A plan dropped before it was approved needs none: its drop's
// reason is lesson enough.
func unrecorded(p Item) bool {
	return ended(p) && (p.Initiative.Result == "" || p.Initiative.Lesson == "")
}

// lacking says of each ended plan of the initiative item what it lacks, a
// result, a lesson or both.
func lacking(tx *Tx, item Item) []string {
	var out []string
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
		out = append(out, p.ID+" lacks "+what)
	}
	return out
}

// ended reports whether plan p was carried out, here or outside engine, or
// dropped once it was approved.
func ended(p Item) bool {
	return Closed(p.State) && (p.State != StateCancelled || p.ApprovedVersion != 0)
}

// unfinished is what the summary says of plans, which are not done or
// dropped: what runs and what each other waits for.
func (s Service) unfinished(tx *Tx, plans []Item, reads reach) WorkSummary {
	var out WorkSummary
	if len(plans) == 0 {
		return out
	}
	f := s.newFacts()
	f.reads = reads
	new(WorkSummary).readQuestions(tx, f)
	for _, st := range StuckItems(tx, s.now()) {
		if st.Question == 0 {
			f.stuck[st.Item] = "needs attention: " + Summary(st.Text)
		}
	}
	s.readSessions(tx, f)
	out.readPlans(tx, f, false, plans)
	return out
}
