package controlrun

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/reconcile"
	"github.com/dinoderek/engine/internal/remote"
	"github.com/dinoderek/engine/internal/session"
)

// SessionsEvery is how often the session loop looks at every session.
const SessionsEvery = 30 * time.Second

// sessionSettles is how long after its window opened a session is looked at
// again, for what its harness shows by then.
const sessionSettles = 8 * time.Second

// Sessions is the loop that keeps the initiatives' sessions: it runs beside
// the coordinator, whether or not a plan runs, and shares nothing with it.
// Hosts are read side by side, so one that does not answer holds up no other.
type Sessions struct {
	Service control.Service
	// URL is where the sessions reach the server.
	URL    string
	Client func(hosts.Host) remote.Client
	Config func() (*hosts.Config, hosts.Host, error)
	// Harness is the one a new conversation on a host uses, or "" when none
	// there can hold it.
	Harness func(*hosts.Config, hosts.Host) string
	// Compact is the line that has a harness compact its conversation, or "" when unavailable.
	Compact func(harness string) string
	// Clear is the line that has it start a new one in its place, or "".
	Clear func(harness string) string
	Now   func() time.Time
	Logf  func(string, ...any)

	kicked chan struct{}
	mu     sync.Mutex
	// busy holds the hosts being worked on, true once another pass is due.
	busy   map[string]bool
	sights map[string]control.Sight
	hosts  sync.WaitGroup
}

// NewSessions is a loop that has yet to be given what it runs on.
func NewSessions() *Sessions {
	return &Sessions{kicked: make(chan struct{}, 1), busy: map[string]bool{}, sights: map[string]control.Sight{}}
}

// Kick has the loop look at once.
func (l *Sessions) Kick() {
	select {
	case l.kicked <- struct{}{}:
	default: // it is about to
	}
}

// Sight is what attempt's host last showed, unknown once that is stale.
func (l *Sessions) Sight(attempt string) control.Sight {
	l.mu.Lock()
	defer l.mu.Unlock()
	s, ok := l.sights[attempt]
	if !ok || l.now().Sub(s.At) >= ObservationStale {
		return control.Sight{State: "unknown", At: s.At}
	}
	return s
}

// Run looks at every session at once, and then periodically or when kicked,
// until shutdown. It returns only after its host calls have.
func (l *Sessions) Run(ctx context.Context) {
	defer l.Settle()
	ticker := time.NewTicker(SessionsEvery)
	defer ticker.Stop()
	for ctx.Err() == nil {
		if err := l.Pass(); err != nil {
			l.log("sessions: %v", err)
		}
		select {
		case <-ctx.Done():
		case <-ticker.C:
		case <-l.kicked:
		}
	}
}

// Settle waits for the hosts being worked on.
func (l *Sessions) Settle() { l.hosts.Wait() }

func (l *Sessions) now() time.Time {
	if l.Now != nil {
		return l.Now().UTC()
	}
	return time.Now().UTC()
}

func (l *Sessions) log(format string, args ...any) {
	if l.Logf != nil {
		l.Logf(format, args...)
	}
}

// Pass opens a session for each round that has none, gives every open session
// without an attempt one, and starts the work of each host that has some. It
// waits for no host.
func (l *Sessions) Pass() error {
	if err := l.openForRounds(); err != nil {
		return err
	}
	work, err := l.work()
	if err != nil || len(work) == 0 {
		return err
	}
	cfg, local, err := l.Config()
	if err != nil {
		return err
	}
	for _, w := range work {
		if w.Ends {
			l.logged(l.Service.EndClosed(w.Kept.Key()))
		}
		if w.Open && w.Attempt.ID == "" && !w.Kept.Halted {
			l.reserve(cfg, local, w)
		}
	}
	if work, err = l.work(); err != nil {
		return err
	}
	for name := range hostsOf(work) {
		if h, ok := cfg.Hosts[name]; ok {
			l.start(h, local.Name)
			continue
		}
		for _, w := range work {
			if w.Open && w.Attempt.Host == name {
				l.logged(l.Service.SessionWaits(w.Attempt.ID, "host "+name+" is not in hosts.toml", nil, false))
			}
		}
	}
	return nil
}

// hostsOf are the hosts that hold a session of work, or a window it left.
func hostsOf(work []control.SessionWork) map[string]bool {
	on := map[string]bool{}
	for _, w := range work {
		for _, left := range w.Kept.Left {
			on[left.Host] = true
		}
		if w.Open && w.Attempt.ID != "" {
			on[w.Attempt.Host] = true
		}
	}
	return on
}

// openForRounds keeps a session open for each round that is due where none is.
func (l *Sessions) openForRounds() error {
	var due []string
	if err := read(l.Service.Store, func(tx *control.Tx) error {
		due = tx.RoundsWithoutSession()
		return tx.Err()
	}); err != nil {
		return err
	}
	for _, initiative := range due {
		l.logged(l.Service.OpenForRound(initiative))
	}
	return nil
}

func (l *Sessions) work() ([]control.SessionWork, error) {
	var work []control.SessionWork
	err := read(l.Service.Store, func(tx *control.Tx) error {
		work = tx.SessionWork(l.now())
		return tx.Err()
	})
	return work, err
}

// reserve gives w an attempt for a new conversation.
func (l *Sessions) reserve(cfg *hosts.Config, local hosts.Host, w control.SessionWork) {
	name, harness := w.Host, ""
	if name == "" {
		name = local.Name
	}
	if w.Kept.Source != nil {
		harness = w.Kept.Source.Harness
	} else if h, ok := cfg.Hosts[name]; ok {
		harness = l.Harness(cfg, h)
	}
	if harness == "" {
		l.logged(l.Service.SessionBlocked(w.Kept.Key(), fmt.Sprintf("host %s has no harness that can keep a conversation, or is not in hosts.toml", name)))
		return
	}
	l.logged(l.Service.ReserveSession(w.Kept.Key(), local.Name, name, harness, conversationID()))
}

// conversationID is a new conversation's: a random UUID, which every harness
// that takes an ID takes.
func conversationID() string {
	var b [16]byte
	_, _ = rand.Read(b[:]) // it never fails
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// logged logs an error of the store's, or of a session that ended meanwhile.
func (l *Sessions) logged(err error) {
	if err != nil {
		l.log("sessions: %v", err)
	}
}

// start works on h in the background. While its last work still runs, that
// is followed by another pass instead.
func (l *Sessions) start(h hosts.Host, local string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if _, busy := l.busy[h.Name]; busy {
		l.busy[h.Name] = true
		return
	}
	l.busy[h.Name] = false
	l.hosts.Go(func() {
		again := l.onHost(h, local)
		l.mu.Lock()
		again = again || l.busy[h.Name]
		delete(l.busy, h.Name)
		l.mu.Unlock()
		if again {
			l.Kick()
		}
	})
}

// onHost closes what is left on h, then looks at each session kept there. It
// reads what there is to do itself, once nothing else works on h: a window
// that was left is closed by its session's name, which the next one shares.
// It reports whether there is more to do at once.
func (l *Sessions) onHost(h hosts.Host, local string) bool {
	work, err := l.work()
	if err != nil {
		l.logged(err)
		return false
	}
	keeper, err := remote.KeptSessions(l.Client(h))
	if err != nil {
		l.log("sessions: %s: %v", h.Name, err)
		return false
	}
	again := false
	for _, w := range work {
		w.Host = cmp.Or(w.Host, local)
		if slices.ContainsFunc(w.Kept.Left, func(left control.LeftSession) bool { return left.Host == h.Name }) {
			if err := l.closeLeft(keeper, h.Name, w); err != nil {
				l.log("sessions: close the session of %s on %s: %v", w.Item.ID, h.Name, err)
				if w.Open && w.Attempt.Host == h.Name {
					l.logged(l.Service.SessionWaits(w.Attempt.ID, "the window before it is still to be closed", nil, false))
				}
				continue
			}
		}
		if w.Open && w.Attempt.ID != "" && w.Attempt.Host == h.Name {
			again = l.keep(keeper, w) || again
		}
	}
	return again
}

// closeLeft closes w's window on host. Its worktree goes too, unless the
// session goes on there.
func (l *Sessions) closeLeft(keeper remote.SessionKeeper, host string, w control.SessionWork) error {
	stays := w.Open && (w.Attempt.ID == "" && w.Host == host || w.Attempt.Host == host)
	closed, err := keeper.CloseSession(hostops.CloseSessionRequest{Name: w.Kept.Name, RemoveWorktree: !stays})
	if err != nil {
		return err
	}
	left := slices.DeleteFunc(slices.Clone(w.Kept.Left), func(s control.LeftSession) bool { return s.Host != host })
	return l.Service.LeftClosed(w.Kept.Key(), left, closed.WorktreeKept)
}

// keep reads one session and does what DecideKept says. It reports whether
// the session has more to do at once: a reservation or another opening.
func (l *Sessions) keep(keeper remote.SessionKeeper, w control.SessionWork) bool {
	report, err := keeper.ReadSession(hostops.ReadSessionRequest{Name: w.Kept.Name})
	id := w.Attempt.ID
	step := reconcile.DecideKept(l.kept(w, report, err))
	switch step.Do {
	case reconcile.KeptNothing:
		return l.alive(keeper, w, report)
	case reconcile.KeptOpen, reconcile.KeptResume:
		return l.open(keeper, id, step)
	case reconcile.KeptMove:
		l.logged(l.Service.ReplaceSession(id, step.Why, false, nil))
		return true
	case reconcile.KeptReplace:
		l.logged(l.Service.ReplaceSession(id, step.Why, true, keptNotice(w, step, "")))
		return true
	case reconcile.KeptHalt:
		l.logged(l.Service.HaltSession(id, step.Why, keptNotice(w, step, "")))
	default:
		l.logged(l.Service.SessionWaits(id, step.Why, keptNotice(w, step, ""), false))
	}
	return false
}

// kept is what is known of w, whose host answered report, or err.
func (l *Sessions) kept(w control.SessionWork, report hostops.SessionReport, err error) reconcile.Kept {
	k := w.Kept
	out := reconcile.Kept{Now: l.now(), Host: w.Attempt.Host, Want: w.Host, Moves: k.Rehost, Copied: k.Source != nil, Held: w.Held,
		Known: report.Known && report.Attempt == w.Attempt.ID, Alive: report.Alive, DirGone: report.DirGone,
		Opened: k.OpenedAt, Pending: k.Pending, Resuming: k.Resume, Resumed: k.Resumed, Short: k.Short, Replaced: k.Replaced, Halted: k.Halted}
	if report.ResetsAt > 0 {
		out.ResetsAt = time.Unix(report.ResetsAt, 0)
	}
	if err != nil {
		var old *remote.OutdatedError
		out.Outdated, out.Unread = errors.As(err, &old), "cannot read "+w.Attempt.Host+": "+err.Error()
	}
	return out
}

// alive records what the live window shows, and points an idle session to the
// comments it has not seen, or else goes on with its initiative's round. It
// reports what keep does.
func (l *Sessions) alive(keeper remote.SessionKeeper, w control.SessionWork, report hostops.SessionReport) bool {
	id := w.Attempt.ID
	if w.Kept.Pending || w.Attempt.State == "dispatching" {
		// The host opened it, and its answer was lost.
		l.logged(l.Service.SessionOpened(id, report.Window, report.PaneKey))
	} else {
		l.logged(l.Service.SessionAlive(id, report.Window, report.Conversation, w.Kept.Rehost))
	}
	l.see(id, report)
	if w.Kept.Plan != "" {
		if report.Address != "" && report.Address != w.Kept.Announced {
			l.logged(l.Service.PlanningAddress(id, report.Address))
		}
		return false
	}
	l.seeRound(w, report)
	if len(w.Comments) == 0 || !idle(report) || w.Kept.Restart != nil || starting(w.Round) {
		return l.round(keeper, w, report)
	}
	last := w.Comments[len(w.Comments)-1].ID
	if l.typed(keeper, w, fmt.Sprintf("comment/%s/%d", id, last), pointer(w)) {
		l.logged(l.Service.PointSession(id, last))
	}
	return false
}

// typed types text to w's session, once for each request, and reports whether
// that is done. It is not while the input holds unsent text, or a dialog is
// open: a later pass tries again.
func (l *Sessions) typed(keeper remote.SessionKeeper, w control.SessionWork, request, text string) bool {
	typed, err := keeper.TypeSession(hostops.TypeSessionRequest{Name: w.Kept.Name, Request: request, Text: text})
	if err != nil {
		if refused := (*hostops.RefusedError)(nil); !errors.As(err, &refused) {
			l.log("sessions: type %s to %s: %v", request, w.Item.ID, err)
		}
		return false
	}
	if typed.Unconfirmed {
		l.log("sessions: %s, typed to %s, may be unsent: %s", request, w.Item.ID, typed.Warning)
	}
	return true
}

// idle reports whether the session's turn is over and nothing is asked of the
// operator in its window.
func idle(r hostops.SessionReport) bool {
	return (r.State == session.StateWaiting || r.Background) && !r.Dialog && r.WaitingFor == "" && (r.Compaction == nil || !r.Compaction.Running)
}

// pointer is the line that has w's session read the operator's comments. It
// never holds their text.
func pointer(w control.SessionWork) string {
	n, what := len(w.Comments), "a comment"
	if n > 1 {
		what = fmt.Sprintf("%d comments", n)
	}
	return fmt.Sprintf("The operator left %s on %s. Read them with: engine updates %s --after %d", what, w.Item.ID, w.Item.ID, w.Comments[0].ID-1)
}

// see keeps what the host showed of attempt, and forgets what it kept of
// attempts long gone.
func (l *Sessions) see(attempt string, r hostops.SessionReport) {
	state := r.State
	if state == "" {
		state = "live"
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	maps.DeleteFunc(l.sights, func(_ string, s control.Sight) bool { return now.Sub(s.At) >= ObservationStale })
	l.sights[attempt] = control.Sight{State: state, At: now, WaitingFor: r.WaitingFor, Address: r.Address, Dir: r.Dir}
}

// open asks attempt's host for its window, and records its answer. An answer
// that never came is asked for again, under the same request, by a later pass.
// It reports whether the session has an attempt to reserve next.
func (l *Sessions) open(keeper remote.SessionKeeper, attempt string, step reconcile.KeptStep) bool {
	o, err := l.Service.BeginOpening(attempt, step.Do == reconcile.KeptResume, step.Short, step.Lasted)
	if err != nil {
		l.logged(err)
		return false
	}
	opened, err := keeper.OpenSession(openRequest(l.URL, o))
	if err == nil {
		l.logged(l.Service.SessionOpened(attempt, opened.Window, opened.PaneKey))
		time.AfterFunc(sessionSettles, l.Kick)
		if opened.Warning != "" {
			l.log("sessions: %s: %s", o.Item.ID, opened.Warning)
		}
		return false
	}
	var refused *hostops.RefusedError
	if errors.As(err, &refused) && refused.Cause == hostops.CauseDirGone && o.Kept.Source != nil {
		// Its host never held the copy, so no read says so.
		lost := reconcile.KeptStep{Do: reconcile.KeptReplace, Notify: true, Why: refused.Reason}
		l.logged(l.Service.ReplaceSession(attempt, lost.Why, true, keptNotice(control.SessionWork{Item: o.Item, Kept: o.Kept}, lost, "")))
		return true
	}
	if refused != nil {
		step.Notify, step.Why = true, refused.Reason
		l.logged(l.Service.SessionWaits(attempt, refused.Reason, keptNotice(control.SessionWork{Item: o.Item, Kept: o.Kept, Attempt: o.Attempt}, step, "refused"), true))
		return false
	}
	l.logged(l.Service.SessionWaits(attempt, "cannot open it on "+o.Attempt.Host+": "+err.Error(), nil, false))
	return false
}

// openRequest is what o asks the host for. Only the credential may vary across retries.
func openRequest(url string, o control.SessionOpening) hostops.OpenSessionRequest {
	k := o.Kept
	r := hostops.OpenSessionRequest{Request: k.Request, Name: k.Name, Repo: o.Repo.Slug, Remote: o.Repo.Remote, Harness: o.Attempt.Harness, Title: k.Name,
		URL: url, Credential: o.Credential, Attempt: o.Attempt.ID, Resume: k.Resume}
	if k.Resume {
		return r
	}
	r.Conversation, r.Kickoff = k.Conversation, sessionKickoff(k)
	if k.Source != nil {
		r.From, r.Dir = k.Source.Conversation, k.Source.Dir
	}
	return r
}

func sessionKickoff(k control.KeptSession) string {
	text := []string{fmt.Sprintf("Use the engine skill's initiative %s mode.", k.Name)}
	if k.Plan != "" {
		text[0] = fmt.Sprintf("Use the engine skill’s planning %s mode for initiative %s. Read engine plan show %s.", k.Plan, k.Initiative, k.Plan)
	}
	if k.Source != nil {
		text = append(text, "This conversation is a copy that engine keeps as the initiative's session. The original goes on without it, unchanged.")
	}
	if k.Lost {
		text = append(text, "The initiative's earlier conversation was lost: say so to the operator, and that you start from the brief.")
	}
	return strings.Join(append(text, fmt.Sprintf("Read engine initiative load %s, and what the operator said with engine updates %s.", k.Initiative, k.Initiative)), " ")
}

func keptNotice(w control.SessionWork, step reconcile.KeptStep, what string) *control.Parts {
	if !step.Notify {
		return nil
	}
	name, next := w.Kept.Name, "engine initiative session open "+w.Item.ID
	if w.Kept.Plan != "" {
		next = "engine plan session open " + w.Kept.Plan
	}
	lead := fmt.Sprintf("The session of %s waits: its host cannot keep it.", name)
	switch {
	case what == "refused":
		lead = fmt.Sprintf("Host %s refused to open the session of %s.", w.Attempt.Host, name)
	case step.Do == reconcile.KeptReplace:
		lead, next = fmt.Sprintf("The session of %s lost its conversation, and starts a new one from the brief.", name), ""
	case step.Do == reconcile.KeptHalt:
		lead = fmt.Sprintf("The session of %s keeps ending. It stays closed until you open it.", name)
	default:
		next = ""
	}
	p := control.NoticeOf(control.NoticeSession, lead, "Why: "+step.Why+".", next)
	return &p
}
