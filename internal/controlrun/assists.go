package controlrun

import (
	"errors"
	"slices"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/reconcile"
	"github.com/dinoderek/engine/internal/remote"
	"github.com/dinoderek/engine/internal/session"
)

// The helpers' part of the session loop. A helper is opened, read and closed
// by the host operations that keep an initiative's session, under a name of its
// own: so it has its own window, worktree and conversation, and nothing that
// follows an attempt knows it. It is unlike a kept session in that engine opens
// it once, never resumes or types to it, and closes it when it is abandoned.

// passAssists records what stands, and starts the work of each open helper.
func (l *Sessions) passAssists() error {
	if err := l.Service.SawInterventions(); err != nil {
		return err
	}
	var open []control.Assist
	if err := read(l.Service.Store, func(tx *control.Tx) error { open = tx.OpenAssists(); return tx.Err() }); err != nil || len(open) == 0 {
		return err
	}
	cfg, _, err := l.Config()
	if err != nil {
		return err
	}
	for _, h := range open {
		l.start("assist/"+h.ID, func() bool { return l.assist(cfg, h.ID) })
	}
	return nil
}

// assist moves the helper called id on, and reports whether there is more to
// do at once. Its record is read here, once nothing else works on it.
func (l *Sessions) assist(cfg *hosts.Config, id string) bool {
	var h control.Assist
	if err := read(l.Service.Store, func(tx *control.Tx) error { h, _ = tx.Assist(id); return tx.Err() }); err != nil {
		l.logged(err)
		return false
	}
	switch {
	case h.ID == "" || !h.Closed.IsZero():
		return false
	case h.Host != "":
		return l.follow(cfg, h)
	}
	keeper, o, again := l.place(cfg, h)
	if keeper == nil {
		return again
	}
	return l.ask(keeper, o)
}

// place picks h's host, and records that it is to be asked: helpers take turns,
// so that no two take one slot. It has no keeper when h waits or failed.
func (l *Sessions) place(cfg *hosts.Config, h control.Assist) (keeper remote.SessionKeeper, o control.AssistOpening, again bool) {
	l.placing.Lock()
	defer l.placing.Unlock()
	fleet, err := l.assistFleet(cfg)
	if err != nil {
		l.logged(err)
		return nil, o, false
	}
	p := fleet.PlaceAssist(h, func(host string) string { return l.Harness(cfg, cfg.Hosts[host]) })
	switch {
	case p.Failed:
		l.logged(l.Service.FailAssist(h.ID, "no host can open it: "+p.Why))
		return nil, o, false
	case p.Host == "":
		l.logged(l.Service.AssistWaits(h.ID, p.Why))
		return nil, o, false
	}
	keeper, why, err := l.freshKeeper(cfg.Hosts[p.Host], h)
	if err != nil {
		l.logged(l.Service.AssistWaits(h.ID, "cannot read "+p.Host+": "+err.Error()))
		return nil, o, false
	}
	if why != "" {
		l.logged(l.Service.SkipAssistHost(h.ID, p.Host, why))
		return nil, o, true
	}
	kickoff, err := l.assistKickoff(h)
	if err == nil {
		o, err = l.Service.BeginAssist(h.ID, control.AssistPlace{Host: p.Host, Harness: p.Harness, Conversation: conversationID(), Kickoff: kickoff, Seen: fleet.Now})
	}
	if err != nil {
		l.logged(l.Service.AssistWaits(h.ID, err.Error()))
		return nil, o, false
	}
	return keeper, o, false
}

// freshKeeper is host's operations on kept sessions, or why it can not take h:
// it has none, or a session of h's name, whose worktree is not h's to use.
func (l *Sessions) freshKeeper(host hosts.Host, h control.Assist) (keeper remote.SessionKeeper, why string, err error) {
	if keeper, err = remote.KeptSessions(l.Client(host)); err != nil {
		return nil, err.Error(), nil
	}
	report, err := keeper.ReadSession(hostops.ReadSessionRequest{Name: h.Session()})
	var old *remote.OutdatedError
	switch {
	case errors.As(err, &old):
		return nil, old.Error(), nil
	case err != nil:
		return nil, "", err
	case report.Known:
		return nil, "it already keeps a session named " + h.Session(), nil
	}
	return keeper, "", nil
}

// assistFleet reads every host, and charges its slots as a pass of the
// coordinator does. A session that is being dispatched counts before its
// window shows.
func (l *Sessions) assistFleet(cfg *hosts.Config) (reconcile.Fleet, error) {
	f := reconcile.Fleet{Now: l.now(), Caps: harnessCaps(cfg), Heavy: cfg.HeavyCapabilities}
	f.Hosts = loadHosts(cfg, cfg.HostNames(), l.Client)
	err := read(l.Service.Store, func(tx *control.Tx) error {
		f.Limits, f.Hosts = control.HarnessLimits(tx), pausedHosts(tx, f.Hosts, f.Now)
		mergeCapacity(tx, &f)
		for _, at := range tx.DispatchingAttempts() {
			i := slices.IndexFunc(f.Hosts, func(h reconcile.HostLoad) bool { return h.Name == at.Host })
			if i >= 0 && at.Loan.From == "" && !control.RefusedDispatch(at) && !hasLiveRun(&f.Hosts[i], at) {
				f.Hosts[i].FreeSlots--
				f.Hosts[i].Sessions[at.Harness]++
			}
		}
		return tx.Err()
	})
	return f, err
}

// ask asks o's host for its window, and records the answer. An answer that
// never came is asked for again, in the same words, by a later pass.
func (l *Sessions) ask(keeper remote.SessionKeeper, o control.AssistOpening) bool {
	h := o.Assist
	opened, err := keeper.OpenSession(assistRequest(l.URL, o))
	if err == nil {
		l.logged(l.Service.SawAssist(h.ID, control.AssistSight{Window: opened.Window, Dir: opened.Dir, Unknown: true}))
		time.AfterFunc(sessionSettles, l.Kick)
		return false
	}
	if refused := (*hostops.RefusedError)(nil); errors.As(err, &refused) {
		gone, err := l.Service.AssistRefused(o, refused.Reason, refused.Config())
		l.logged(err)
		return gone && refused.Config() // another host may take it at once
	}
	l.logged(l.Service.AssistWaits(h.ID, "cannot open it on "+h.Host+": "+err.Error()))
	return false
}

// assistRequest is what o asks its host for. The credential is random and the
// server knows it for no one: with it, engine's commands in the window are
// refused, and never fall back to the operator's own on that host.
func assistRequest(url string, o control.AssistOpening) hostops.OpenSessionRequest {
	h := o.Assist
	return hostops.OpenSessionRequest{Request: h.Request, Name: h.Session(), Repo: o.Repo.Slug, Remote: o.Repo.Remote, Harness: h.Harness, Title: h.Session(),
		Conversation: h.Conversation, Kickoff: h.Kickoff, URL: url, Credential: control.Secret(), Attempt: h.Session()}
}

// follow reads the window h was asked for, and does what DecideAssist says.
func (l *Sessions) follow(cfg *hosts.Config, h control.Assist) bool {
	host, ok := cfg.Hosts[h.Host]
	if !ok && !h.Closing.IsZero() {
		l.logged(l.Service.LoseAssist(h.ID))
		return false
	}
	if !ok {
		l.logged(l.Service.AssistWaits(h.ID, "host "+h.Host+" is not in hosts.toml"))
		return false
	}
	keeper, err := remote.KeptSessions(l.Client(host))
	var report hostops.SessionReport
	if err == nil {
		report, err = keeper.ReadSession(hostops.ReadSessionRequest{Name: h.Session()})
	}
	unread := ""
	if err != nil {
		unread = "cannot read " + h.Host + ": " + err.Error()
	}
	switch step := reconcile.DecideAssist(h, report, unread, assistResting(report, l.now()), l.now()); step.Do {
	case reconcile.AssistAsk:
		o, err := l.Service.BeginAssist(h.ID, control.AssistPlace{})
		if err != nil {
			l.logged(l.Service.AssistWaits(h.ID, err.Error()))
			return false
		}
		return l.ask(keeper, o)
	case reconcile.AssistSee, reconcile.AssistKeep:
		l.logged(l.Service.SawAssist(h.ID, assistSight(report, l.now())))
		if step.Do == reconcile.AssistKeep {
			l.logged(l.Service.KeepAssist(h.ID, step.Why))
		}
	case reconcile.AssistGiveUp:
		return l.giveUp(keeper, h, report.Known)
	case reconcile.AssistAbandon:
		l.abandonAssist(keeper, h, step.Why)
	case reconcile.AssistEnd:
		l.endAssist(keeper, h, step.Why)
	default:
		l.logged(l.Service.AssistWaits(h.ID, step.Why))
	}
	return false
}

// assistResting reports whether a live window does nothing: it waits for the
// operator, at its prompt or a dialog, or for its usage limit to pass. One whose
// state can not be read, as after the operator resumed another conversation in
// it, does nothing once it has shown nothing new for AssistPark.
func assistResting(r hostops.SessionReport, now time.Time) bool {
	if r.State == "" {
		return r.LastActivity > 0 && now.Sub(time.Unix(r.LastActivity, 0)) >= control.AssistPark
	}
	return (r.State == session.StateWaiting || r.State == session.StateLimited) && !r.Background && (r.Compaction == nil || !r.Compaction.Running)
}

func assistSight(r hostops.SessionReport, now time.Time) control.AssistSight {
	s := control.AssistSight{Window: r.Window, Dir: r.Dir, Address: r.Address, Resting: assistResting(r, now)}
	s.Unknown = r.State == "" && !s.Resting
	if r.LastActivity > 0 {
		s.Active = time.Unix(r.LastActivity, 0).UTC()
	}
	return s
}

// giveUp leaves h's host, which did not open it, for another at once. The host
// is asked to close it first, even if it knows nothing of it: it may still be
// at work on an opening, and no window may show there any more.
func (l *Sessions) giveUp(keeper remote.SessionKeeper, h control.Assist, began bool) bool {
	closed, ok := l.closeAssist(keeper, h)
	if !ok {
		return false
	}
	err := l.Service.AssistUnopened(h, began || closed.WindowClosed || closed.WorktreeKept != "", closed.WorktreeKept)
	l.logged(err)
	return err == nil
}

// endAssist closes h's window, and its worktree unless that holds work. The
// end is recorded first, so that a restart goes on with it.
func (l *Sessions) endAssist(keeper remote.SessionKeeper, h control.Assist, why string) {
	if err := l.Service.EndAssist(h.ID, why); err != nil {
		l.logged(err)
		return
	}
	if closed, ok := l.closeAssist(keeper, h); ok {
		l.logged(l.Service.AssistClosed(h.ID, closed.WorktreeKept))
	}
}

// abandonAssist is endAssist of an idle helper. Its end is recorded only once
// the window is closed: until then the operator may come back to it.
func (l *Sessions) abandonAssist(keeper remote.SessionKeeper, h control.Assist, why string) {
	closed, ok := l.closeAssist(keeper, h)
	if !ok {
		return
	}
	err := l.Service.EndAssist(h.ID, why)
	if err == nil {
		err = l.Service.AssistClosed(h.ID, closed.WorktreeKept)
	}
	l.logged(err)
}

// closeAssist asks h's host to close it, naming a request that it never answered:
// one that it has yet to come to is then refused there.
func (l *Sessions) closeAssist(keeper remote.SessionKeeper, h control.Assist) (closed hostops.ClosedSession, ok bool) {
	r := hostops.CloseSessionRequest{Name: h.Session(), RemoveWorktree: true}
	if h.Pending {
		r.Request = h.Request
	}
	closed, err := keeper.CloseSession(r)
	if err != nil {
		l.logged(l.Service.AssistWaits(h.ID, "cannot close it on "+h.Host+": "+err.Error()))
	}
	return closed, err == nil
}
