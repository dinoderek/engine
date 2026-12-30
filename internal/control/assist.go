package control

import (
	"slices"
	"time"
)

// The operator's operations on a helper: an attended troubleshooting session
// that engine opens beside one intervention. A start opens the only helper of
// an intervention's generation, or returns the one there is. A close ends that
// helper and nothing else. The list shows what stands and the helpers.
const (
	OpAssistStart = "assist-start"
	OpAssistClose = "assist-close"
	OpAssists     = "assists"
)

const (
	// AssistPark is how long a helper's session is idle before it gives its
	// slot up, as a parked executor does.
	AssistPark = 10 * time.Minute
	// AssistIdleLimit is how long it may stay idle before it is closed, unless
	// its worktree holds changes.
	AssistIdleLimit = 24 * time.Hour
	// assistRetention is how long a closed helper's record is kept.
	assistRetention = 30 * 24 * time.Hour
)

// The states of a helper (Assist.State).
const (
	// AssistWaiting has no host yet: Waiting says why.
	AssistWaiting = "waiting"
	// AssistStarting was asked of its host, which has not said that it opened.
	AssistStarting = "starting"
	AssistRunning  = "running"
	AssistClosing  = "closing"
	AssistClosed   = "closed"
	// AssistFailed never opened, as no host could take it.
	AssistFailed = "failed"
)

// AssistRequest names what an operation on a helper is about: a start an
// intervention, at the generation its caller was shown, and a close a helper.
type AssistRequest struct {
	Intervention string `json:"intervention,omitempty"`
	Generation   string `json:"generation,omitempty"`
	ID           string `json:"id,omitempty"`
}

// Assist is a helper's record. It is no attempt and has no credential: the
// server refuses its session everything, and no pass, recovery class or
// cleanup of the coordinator sees it.
type Assist struct {
	ID           string `json:"id"`
	Intervention string `json:"intervention"`
	Generation   string `json:"generation"`
	Item         string `json:"item,omitempty"`
	Name         string `json:"name,omitempty"`
	Repo         string `json:"repo"`
	// Affected is the host the intervention is about, which is tried first.
	Affected  string    `json:"affected,omitempty"`
	Requested time.Time `json:"requested"`
	// Host and Harness are where its window is, or may be: they are set before
	// the host is asked, with all that the request says, so that it is asked
	// for the same again. Placed is when they were set, Asked when it was last
	// asked, and Pending is set until it answered.
	Host         string    `json:"host,omitempty"`
	Harness      string    `json:"harness,omitempty"`
	Conversation string    `json:"conversation,omitempty"`
	Kickoff      string    `json:"kickoff,omitempty"`
	Request      string    `json:"request,omitempty"`
	Openings     int       `json:"openings,omitempty"`
	Placed       time.Time `json:"placed,omitzero"`
	Asked        time.Time `json:"asked,omitzero"`
	Pending      bool      `json:"pending,omitempty"`
	// Skipped are the hosts that can not take it, for good.
	Skipped []AssistSkip `json:"skipped,omitempty"`
	// Avoid is the host that last refused it for now: any other goes first.
	Avoid  string    `json:"avoid,omitempty"`
	Opened time.Time `json:"opened,omitzero"`
	// Window, Dir and Address are what the host last showed: its tmux window,
	// its own worktree, and where the harness's apps open it, or empty.
	Window  string `json:"window,omitempty"`
	Dir     string `json:"dir,omitempty"`
	Address string `json:"address,omitempty"`
	// Idle is since when it has done nothing, zero while it works.
	Idle time.Time `json:"idle,omitzero"`
	// Waiting is why it is not open yet, or could not be read.
	Waiting string `json:"waiting,omitempty"`
	// Resolved is when its intervention ended. Closing is when its end was
	// decided, Why the reason, and Closed when its window was gone. Left is
	// what the worktree held that kept it.
	Resolved time.Time `json:"resolved,omitzero"`
	Closing  time.Time `json:"closing,omitzero"`
	Why      string    `json:"why,omitempty"`
	Closed   time.Time `json:"closed,omitzero"`
	Failed   bool      `json:"failed,omitempty"`
	Left     string    `json:"left,omitempty"`
	// Told is what the operator was last told that its worktree holds.
	Told string `json:"told,omitempty"`
}

// AssistSkip is a host that can not take a helper, and why.
type AssistSkip struct {
	Host string `json:"host"`
	Why  string `json:"why"`
}

// AssistView is a helper as a read shows it.
type AssistView struct {
	Assist
	State string `json:"state"`
}

// AssistList is what stands and every helper that is kept, oldest first.
type AssistList struct {
	Interventions []Intervention `json:"interventions"`
	Assists       []AssistView   `json:"assists"`
}

// Session is the name of a's session on every host: its window's and its
// worktree's too, so no two helpers share either.
func (a Assist) Session() string { return "assist-" + a.ID }

// State is where a is in its life.
func (a Assist) State() string {
	switch {
	case a.Failed:
		return AssistFailed
	case !a.Closed.IsZero():
		return AssistClosed
	case !a.Closing.IsZero():
		return AssistClosing
	case !a.Opened.IsZero():
		return AssistRunning
	case a.Host != "":
		return AssistStarting
	}
	return AssistWaiting
}

// Charged reports whether a holds a slot of its host at now: from before the
// host is asked until its session is closed, or idle for AssistPark.
func (a Assist) Charged(now time.Time) bool {
	return a.Host != "" && a.Closed.IsZero() && (a.Idle.IsZero() || now.Sub(a.Idle) < AssistPark)
}

func (a Assist) view() AssistView {
	v := AssistView{Assist: a, State: a.State()}
	v.Kickoff = "" // the session's, not a reader's
	return v
}

// assistSchema creates, when absent, the generations of what stands and the
// helpers' table: live is one until it is closed, and open until its end is
// decided, with at most one open for each generation.
const assistSchema = `CREATE TABLE IF NOT EXISTS interventions (id TEXT PRIMARY KEY, data TEXT NOT NULL) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS assists (id TEXT PRIMARY KEY, generation TEXT NOT NULL, open INTEGER NOT NULL, live INTEGER NOT NULL, data TEXT NOT NULL);
CREATE UNIQUE INDEX IF NOT EXISTS assists_open ON assists(generation) WHERE open=1;
CREATE INDEX IF NOT EXISTS assists_live ON assists(live);
`

// Assist is the helper with this ID.
func (t *Tx) Assist(id string) (Assist, bool) {
	return fetch[Assist](t, "SELECT data FROM assists WHERE id=?", id)
}

// Assists are the helpers on record, by ID.
func (t *Tx) Assists() []Assist {
	return fetchAll[Assist](t, "SELECT data FROM assists"+byNumber)
}

// OpenAssists are those not closed.
func (t *Tx) OpenAssists() []Assist {
	return fetchAll[Assist](t, "SELECT data FROM assists WHERE live=1"+byNumber)
}

// ChargedAssists are the helpers that hold a slot at now (Assist.Charged).
func (t *Tx) ChargedAssists(now time.Time) []Assist {
	return slices.DeleteFunc(t.OpenAssists(), func(a Assist) bool { return !a.Charged(now) })
}

func (t *Tx) putAssist(a Assist) {
	t.mustWrite()
	// Only the ID upserts: a second open helper of a generation fails the write.
	t.exec("INSERT INTO assists(id,generation,open,live,data) VALUES(?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET open=excluded.open, live=excluded.live, data=excluded.data",
		a.ID, a.Generation, a.Closing.IsZero() && a.Closed.IsZero(), a.Closed.IsZero(), t.encode(a))
}

// assistField refuses a helper's request on any other operation, and its
// operations without what they name.
func assistField(r Request) error {
	switch {
	case r.Op == OpAssistStart && (r.Assist == nil || r.Assist.Intervention == "" || r.Assist.ID != ""):
		return problem(400, "%s names an intervention", OpAssistStart)
	case r.Op == OpAssistClose && (r.Assist == nil || r.Assist.ID == "" || r.Assist.Intervention != "" || r.Assist.Generation != ""):
		return problem(400, "%s names a helper", OpAssistClose)
	case r.Assist != nil && r.Op != OpAssistStart && r.Op != OpAssistClose:
		return problem(400, "only %s and %s take a helper", OpAssistStart, OpAssistClose)
	}
	return nil
}

// assist runs an operation of the operator's on helpers. The session loop
// does what it asks for.
func (s Service) assist(tx *Tx, a Actor, r Request) (Response, error) {
	if err := operator(a); err != nil {
		return Response{}, err
	}
	switch r.Op {
	case OpAssistStart:
		return s.startAssist(tx, *r.Assist)
	case OpAssistClose:
		return s.closeAssist(tx, r.Assist.ID)
	}
	out := AssistList{Interventions: tx.Interventions(s.now()), Assists: []AssistView{}}
	for _, h := range tx.Assists() {
		v := h.view()
		if tx.item(h.Item).Deleted != nil {
			v.Item, v.Name, v.Intervention = "", "", "" // no list names deleted work
		}
		out.Assists = append(out.Assists, v)
	}
	return Response{Assists: &out}, nil
}

// startAssist records the helper that r asks for, or finds the one its
// intervention's generation has. An intervention that ended, or ended and came
// back since r's caller saw it, gets none.
func (s Service) startAssist(tx *Tx, r AssistRequest) (Response, error) {
	now := s.followInterventions(tx)
	i := slices.IndexFunc(now, func(iv Intervention) bool { return iv.ID == r.Intervention })
	if i < 0 {
		return Response{}, problem(409, "%s does not stand any more: there is nothing to help with", r.Intervention)
	}
	iv := now[i]
	if r.Generation != "" && r.Generation != iv.Generation {
		return Response{}, problem(409, "%s ended and began again since: read it again", iv.ID)
	}
	for _, h := range tx.OpenAssists() {
		if h.Generation == iv.Generation && h.Closing.IsZero() {
			v := h.view()
			return Response{Assist: &v}, nil
		}
	}
	if repo := tx.item(iv.Repo); repo.Slug == "" || repo.Remote == "" {
		return Response{}, problem(409, "%s names no repository that a helper could work in", iv.ID)
	}
	tx.exec("DELETE FROM assists WHERE live=0 AND julianday(json_extract(data,'$.closed'))<julianday(?)", s.now().Add(-assistRetention).Format(time.RFC3339))
	h := Assist{ID: tx.NextID("h"), Intervention: iv.ID, Generation: iv.Generation, Item: iv.Item, Name: iv.Name, Repo: iv.Repo, Affected: iv.Host, Requested: s.now()}
	tx.putAssist(h)
	v := h.view()
	return Response{Assist: &v}, nil
}

// closeAssist ends the helper called id. One that no host was asked for is
// closed at once, and one that is closed stays as it is.
func (s Service) closeAssist(tx *Tx, id string) (Response, error) {
	h, ok := tx.Assist(id)
	if !ok {
		return Response{}, problem(404, "unknown helper %s", id)
	}
	if h.Closing.IsZero() && h.Closed.IsZero() {
		h = s.endAssist(tx, h, "closed by the operator")
	}
	v := h.view()
	return Response{Assist: &v}, nil
}

// endAssist decides h's end, for why: at once when no host was asked.
func (s Service) endAssist(tx *Tx, h Assist, why string) Assist {
	h.Closing, h.Why, h.Waiting = s.now(), why, ""
	if h.Host == "" {
		h.Closed = h.Closing
	}
	tx.putAssist(h)
	return h
}

// resolveAssist records that h's intervention ended. A helper that no host was
// asked for opens no more, and one that runs stays the operator's.
func (s Service) resolveAssist(tx *Tx, h Assist) {
	h.Resolved = s.now()
	if h.Host == "" {
		s.endAssist(tx, h, assistOver)
		return
	}
	tx.putAssist(h)
}

const assistOver = "the problem ended or changed before it opened"
