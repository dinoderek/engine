package control

import (
	"cmp"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// The operations on an initiative's session, all the operator's: open keeps
// one open, close ends it, attach keeps a copy of a conversation the operator
// already has, and restart has it save and go on in a new conversation. The settings say where the sessions are kept.
const (
	OpSessionOpen              = "initiative-session-open"
	OpSessionClose             = "initiative-session-close"
	OpSessionAttach            = "initiative-session-attach"
	OpSessionRestart           = "initiative-session-restart"
	OpInitiativeSettings       = "initiative-settings"
	OpInitiativeSettingsChange = "initiative-settings-change"
)

// wakesSessions reports whether the session loop has work after r, so that it
// looks at once (Service.SessionChanged): a session to open or close, a round
// to start, go on with or open a session for, or a comment to point one to.
func wakesSessions(r Request) bool {
	switch r.Op {
	case OpPlanningOpen, OpPlanningClose, OpSessionOpen, OpSessionClose, OpSessionAttach, OpSessionRestart, OpRound, OpRoundSaved, OpClose, OpAssistStart, OpAssistClose, "drop", "delete":
		return true
	case "say":
		return strings.HasPrefix(WorkID(r.ID), "n")
	}
	return false
}

// Why the attempt of an initiative's session ended.
const (
	// EndClosed is a session the operator closed, replaced or deleted.
	EndClosed = "closed"
	// EndLost is a conversation that could not be resumed.
	EndLost = "lost"
)

// KeptSession is what the server keeps of an initiative's session beside its
// attempt, which holds the credential, the host and the window. A session is
// resumed in the same attempt; a new conversation has a new one.
type KeptSession struct {
	Plan       string `json:"plan,omitempty"`
	Current    string `json:"current,omitempty"`
	Announced  string `json:"announced,omitempty"`
	Initiative string `json:"initiative"`
	// Open is set while the operator wants the session open.
	Open bool `json:"open,omitempty"`
	// Name is the session's on every host, for good.
	Name string `json:"name"`
	// Source is the conversation the current one copies, and where; nil for
	// one that started from the brief.
	Source *SessionSource `json:"source,omitempty"`
	// Conversation is the one the attempt was opened on.
	Conversation string `json:"conversation,omitempty"`
	// Request is the key of the attempt's last opening, Openings how many it
	// had. Pending is set from before the host is asked until it answers,
	// and Resume when the opening resumes the conversation.
	Request  string    `json:"request,omitempty"`
	Openings int       `json:"openings,omitempty"`
	Pending  bool      `json:"pending,omitempty"`
	Resume   bool      `json:"resume,omitempty"`
	OpenedAt time.Time `json:"opened_at,omitzero"`
	// Resumed is set while the last window that opened, and has not been
	// judged since, was a resume.
	Resumed bool `json:"resumed,omitempty"`
	// Short counts the resumes in a row that ended early, and Replaced is set
	// while the conversation is one that took the place of a lost one and has
	// not lasted yet.
	Short    int  `json:"short,omitempty"`
	Replaced bool `json:"replaced,omitempty"`
	// Halted is set once a conversation that replaced a lost one was lost
	// too: nothing opens until the operator says so, also when they close it.
	Halted bool `json:"halted,omitempty"`
	// ForRound is the round engine opened it for, 0 when the operator did.
	ForRound int `json:"for_round,omitempty"`
	// Restart is how far the operator's ask for a new conversation is, taken
	// through a round's steps, nil when there is none (RoundOfRestart). Fresh is
	// when the last one began.
	Restart *Round    `json:"restart,omitempty"`
	Fresh   time.Time `json:"fresh,omitzero"`
	// Shown is the harness's ID of the conversation its window last showed, and
	// Cleared the update that says it is another one than its attempt began
	// with, 0 when it is not: the operator's words before it approve nothing.
	Shown   string `json:"shown,omitempty"`
	Cleared int    `json:"cleared,omitempty"`
	// Lost has the next conversation's kickoff say the one before was lost.
	Lost bool `json:"lost,omitempty"`
	// Rehost applies a changed host to the open session.
	Rehost bool `json:"rehost,omitempty"`
	// Waiting is why the session is not open, or cannot be read, and Told
	// the reason the operator was last told.
	Waiting string `json:"waiting,omitempty"`
	Told    string `json:"told,omitempty"`
	// Pointed is the newest comment the session was pointed to.
	Pointed int `json:"pointed,omitempty"`
	// Left are the hosts with a window still to close.
	Left []LeftSession `json:"left,omitempty"`
	// Worktree says what the last close left of the session's own worktree,
	// and where.
	Worktree string `json:"worktree,omitempty"`
}

// LeftSession is a session that ended while its window may be open on Host.
type LeftSession struct {
	Host    string `json:"host"`
	Attempt string `json:"attempt"`
}

// SessionSource is a conversation of the operator's: its ID, and the
// directory, host and harness it is in.
type SessionSource struct {
	Conversation string `json:"conversation"`
	Dir          string `json:"dir"`
	Host         string `json:"host"`
	Harness      string `json:"harness"`
}

// InitiativeSettings hold for every initiative. Host is where a session is
// kept when its initiative names no host: empty is the server's own.
type InitiativeSettings struct {
	Host string `json:"host"`
}

// SessionView is an initiative's session as a read shows it: the record, and
// what its host last showed.
type SessionView struct {
	KeptSession
	Attempt string `json:"attempt,omitempty"`
	Host    string `json:"host,omitempty"`
	Harness string `json:"harness,omitempty"`
	Window  string `json:"window,omitempty"`
	Sight   Sight  `json:"sight"`
}

// Opened reports whether k's window is open, as far as is known.
func (k SessionView) Opened() bool {
	return k.Open && k.Attempt != "" && k.Window != "" && !k.Pending && !k.Rehost && k.Waiting == ""
}

// Sight is what the host last showed of a session.
type Sight struct {
	// State is Observation's.
	State string    `json:"state"`
	At    time.Time `json:"at,omitzero"`
	// WaitingFor is the dialog the session is at, or empty.
	WaitingFor string `json:"waiting_for,omitempty"`
	// Address opens the conversation in the harness's apps, or is empty.
	Address string `json:"address,omitempty"`
	Dir     string `json:"dir,omitempty"`
}

// KeptSession is what is kept of initiative's session, and false when it has
// had none.
func (t *Tx) KeptSession(initiative string) (KeptSession, bool) {
	return fetch[KeptSession](t, "SELECT data FROM initiative_sessions WHERE initiative=?", initiative)
}

// KeptSessions are what is kept of every initiative's, by initiative.
func (t *Tx) KeptSessions() []KeptSession {
	return fetchAll[KeptSession](t, "SELECT data FROM initiative_sessions ORDER BY CAST(substr(initiative, 2) AS INTEGER)")
}

// PutKeptSession stores k.
func (t *Tx) PutKeptSession(k KeptSession) {
	t.mustWrite()
	t.exec("INSERT OR REPLACE INTO initiative_sessions(initiative,data) VALUES(?,?)", k.Key(), t.encode(k))
}

// InitiativeSettings are the settings in force.
func (t *Tx) InitiativeSettings() InitiativeSettings {
	s, _ := fetch[InitiativeSettings](t, "SELECT data FROM marks WHERE name='initiative-settings'")
	return s
}

// initiativeSettings reads the settings, or sets the host that r's body names.
func (s Service) initiativeSettings(tx *Tx, a Actor, r Request) (Response, error) {
	if err := operator(a); err != nil {
		return Response{}, err
	}
	if r.Op == OpInitiativeSettingsChange {
		if err := s.sessionHost(r.Body); err != nil {
			return Response{}, err
		}
		tx.exec("INSERT OR REPLACE INTO marks(name,data) VALUES('initiative-settings',?)", tx.encode(InitiativeSettings{Host: r.Body}))
	}
	out := tx.InitiativeSettings()
	return Response{InitiativeSettings: &out}, nil
}

// sessionHost refuses a host no session can be kept on. Empty names none.
func (s Service) sessionHost(host string) error {
	if host == "" {
		return nil
	}
	return knownHost(s.fleet(), host)
}

// sessionField refuses a conversation on any operation but an attach.
func sessionField(r Request) error {
	if (r.Session != nil) != (r.Op == OpSessionAttach) {
		return problem(400, "%s, and only it, takes a conversation", OpSessionAttach)
	}
	return nil
}

// session runs an operation of the operator's on the session of the
// initiative r names. The session loop does what it asks for.
func (s Service) session(tx *Tx, a Actor, r Request) (Response, error) {
	if err := operator(a); err != nil {
		return Response{}, err
	}
	item, err := theInitiative(tx, a, r)
	if err != nil {
		return Response{}, err
	}
	k, had := tx.KeptSession(item.ID)
	k.Initiative = item.ID
	if r.Op == OpSessionClose {
		if !had {
			return Response{}, problem(409, "%s has no session", item.ID)
		}
		s.closeKept(tx, a, k, "closed by the operator")
		if r := tx.OpenRound(item.ID); r != nil {
			r.Closed = true
			tx.putRound(*r)
		}
		return s.showInitiative(tx, item, nil, everything), nil
	}
	if item.Deleted != nil || item.State != InitiativeOpen {
		return Response{}, problem(409, "%s is %s: only an open initiative keeps a session", item.ID, stands(item))
	}
	if r.Op == OpSessionRestart {
		if err := s.restartSession(tx, a, item, k); err != nil {
			return Response{}, err
		}
		return s.showInitiative(tx, item, nil, everything), nil
	}
	if r.Op == OpSessionAttach {
		if err := s.sourceFits(*r.Session); err != nil {
			return Response{}, err
		}
		if had {
			k = s.endKept(tx, a, k, EndClosed, "replaced by a conversation of the operator's")
		}
		source := *r.Session
		source.Dir = filepath.Clean(source.Dir)
		k.Source = &source
	}
	k.Rehost = k.Open && r.Op == OpSessionOpen
	keepOpen(tx, item, k, 0)
	return s.showInitiative(tx, item, nil, everything), nil
}

// keepOpen has the loop open the session k of item, and keep it open: for the
// round of that number, or for the operator when it is 0.
func keepOpen(tx *Tx, item Item, k KeptSession, round int) {
	k.Name = cmp.Or(k.Name, WorkName(tx.item(item.Repo), item))
	k.Open, k.Halted, k.Short, k.Replaced, k.Waiting, k.Told, k.ForRound = true, false, 0, false, "", "", round
	tx.PutKeptSession(k)
}

func (s Service) sourceFits(c SessionSource) error {
	for what, v := range map[string]string{"conversation": c.Conversation, "directory": c.Dir, "host": c.Host, "harness": c.Harness} {
		if strings.TrimSpace(v) == "" || len(v) > 4096 || strings.ContainsFunc(v, func(r rune) bool { return r < ' ' || r == 0x7f }) {
			return problem(400, "an attach names the conversation's %s", what)
		}
	}
	if !filepath.IsAbs(c.Dir) {
		return problem(400, "the directory %q is not absolute", c.Dir)
	}
	return s.sessionHost(c.Host)
}

// endKept ends what is open of the session k: the attempt, whose
// credential ends with it, and, once the loop reaches its host, the window.
// The session stays closed until the caller, or the operator, opens it.
func (s Service) endKept(tx *Tx, a Actor, k KeptSession, reason, text string) KeptSession {
	item := tx.item(k.Initiative)
	if at, _ := tx.Attempt(k.current(item)); at.ID != "" && at.State != "ended" {
		at.State, at.Ended, at.Reason = "ended", s.now(), reason
		tx.PutAttempt(at)
		k.Left = append(slices.Clone(k.Left), LeftSession{Host: at.Host, Attempt: at.ID})
		tx.AppendUpdate(a, Request{ID: item.ID}, "session", at.ID+": "+text, s.now())
	}
	k = KeptSession{Plan: k.Plan, Initiative: k.Initiative, Name: k.Name, Pointed: k.Pointed, Left: k.Left, Halted: k.Halted}
	tx.PutKeptSession(k)
	return k
}

// closeKept ends the session k for good, and with it its quiet holds: no new
// conversation takes its place.
func (s Service) closeKept(tx *Tx, a Actor, k KeptSession, text string) {
	s.endKept(tx, a, k, EndClosed, text)
	endQuietOf(tx, k.Key())
}

// sessionShown is item's session as a read shows it, nil when it has had none.
func (s Service) sessionShown(tx *Tx, item Item) *SessionView {
	k, ok := tx.KeptSession(item.ID)
	if !ok {
		return nil
	}
	return s.keptView(tx, item, k)
}

func (s Service) keptView(tx *Tx, item Item, k KeptSession) *SessionView {
	out := SessionView{KeptSession: k, Sight: Sight{State: "unknown"}}
	at, _ := tx.Attempt(k.current(item))
	if at.ID == "" || at.State == "ended" {
		return &out
	}
	out.Attempt, out.Host, out.Harness, out.Window = at.ID, at.Host, at.Harness, at.Window
	if s.Sight != nil {
		out.Sight = s.Sight(at.ID)
	}
	return &out
}
