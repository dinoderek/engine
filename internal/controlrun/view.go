package controlrun

import (
	"slices"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/lint"
	"github.com/dinoderek/engine/internal/reconcile"
	"github.com/dinoderek/engine/internal/recovery"
	"github.com/dinoderek/engine/internal/session"
)

// Tasks are a plan's tasks by number: the read-only projection that lint and
// coordination share. It only reads; it never observes hosts or persists
// state.
func Tasks(tx *control.Tx, id string) []control.Item { return TasksOf(tx.ItemsOfPlan(id), id) }

// TasksOf are the tasks of plan id among items, by number.
func TasksOf(items []control.Item, id string) []control.Item {
	var tasks []control.Item
	for _, t := range items {
		if t.Kind == "task" && t.Plan == id {
			tasks = append(tasks, t)
		}
	}
	slices.SortFunc(tasks, func(a, b control.Item) int { return control.Number(a.ID) - control.Number(b.ID) })
	return tasks
}

// view is what one pass decides on for root id: its records, and the
// fleet's observation of their sessions.
func (c *Coordinator) view(tx *control.Tx, id string, fleet reconcile.Fleet) reconcile.View {
	root, _ := tx.Item(id)
	fleet.Now, fleet.Limits = c.now(), control.HarnessLimits(tx)
	fleet = applyBackendBalance(tx, fleet)
	fleet.Hosts = pausedHosts(tx, fleet.Hosts, fleet.Now)
	v := reconcile.View{Now: fleet.Now, Fleet: fleet, Root: withSession(tx, root, fleet)}
	c.limitPlacement(tx, &v.Root)
	v.Root.ReleaseFailed = c.failureOf(v.Root)
	tasks := Tasks(tx, id)
	for _, t := range tasks {
		item := withSession(tx, t, fleet)
		c.limitPlacement(tx, &item)
		item.ReleaseFailed = c.failureOf(item)
		v.Tasks = append(v.Tasks, item)
	}
	c.revive(tx, &v)
	c.withhold(tx, &v)
	if len(tasks) > 0 {
		for _, p := range lint.Plan(root, tasks, nil) {
			if p.Gap && root.State != "approved" {
				continue // the operator's drops left it: only the delivery waits
			}
			v.Lint = append(v.Lint, p.String())
		}
	}
	return v
}

// applyBackendBalance shares the dispatch policy with placement advice.
func applyBackendBalance(tx *control.Tx, fleet reconcile.Fleet) reconcile.Fleet {
	balance := tx.BackendBalance(control.BalanceDefaults{
		Backends: fleet.Caps, Ratio: fleet.HarnessRatio, Default: fleet.DefaultHarness,
	}, fleet.Now)
	if balance.EffectiveSource != "hosts.toml" {
		fleet.HarnessRatio, fleet.PlannerRatio = balance.Effective, true
	}
	return fleet
}

// pausedHosts is hosts with their pauses marked and their records, less a
// quiet hold that ended by now; the pass's own list is left as it was.
func pausedHosts(tx *control.Tx, hosts []reconcile.HostLoad, now time.Time) []reconcile.HostLoad {
	out := slices.Clone(hosts)
	for i := range out {
		host := tx.Host(out[i].Name)
		host.Quiet = host.QuietAt(now)
		out[i].Paused, out[i].PauseSubscriptionsOnly, out[i].Record = host.Paused, host.PauseSubscriptionsOnly, host
	}
	return out
}

// revive marks each item of v whose next dispatch after a death recovery
// has released (reconcile.Revival), from the open death incidents, and
// each whose death a hold settled (reconcile.Settled) or whose host's
// event the host class handles (hostTakes), while the death
// class is registered and not legacy: legacy places as it always did from
// the pass the class turns legacy.
func (c *Coordinator) revive(tx *control.Tx, v *reconcile.View) {
	mode := c.RecoveryPolicy().Class(recovery.Death).Mode
	if c.recoveryClass(string(recovery.Death)) == nil || mode == recovery.Legacy {
		return
	}
	var deaths []control.Incident
	for _, inc := range tx.OpenIncidents() {
		if inc.Class == string(recovery.Death) {
			deaths = append(deaths, inc)
		}
	}
	hosts := map[string]bool{}
	mark := func(t *reconcile.Item) {
		t.Revival = reconcile.Revival(*t, deaths, mode == recovery.Advise)
		at := t.Current
		if t.Revival.Action == "" && !t.Held && at.State == "ended" && reconcile.Died(at) && (t.Vanished || t.Kind == "plan") {
			takes, ok := hosts[at.Host]
			if !ok {
				takes = c.hostTakes(tx, at.Host)
				hosts[at.Host] = takes
			}
			t.Settled = takes || reconcile.Settled(*t, tx.Incidents(reconcile.DeathKey(t.ID, at)))
		}
	}
	mark(&v.Root)
	for i := range v.Tasks {
		mark(&v.Tasks[i])
	}
}

// record is item as a pass reads it, without its session. One whose drop
// waits to apply reads as held, so nothing of it starts.
func record(tx *control.Tx, item control.Item) reconcile.Item {
	item.Held = item.Held || item.PlanMove != nil || item.Dropped != nil && item.Dropped.Pending
	current, _ := tx.Attempt(item.Attempt)
	repo, _ := tx.Item(item.Repo)
	t := reconcile.Item{Item: item, Current: current, Name: sessionName(repo.Slug, control.Number(item.ID)), RepoRequires: repo.Requires,
		Vanished: control.Vanished(tx, item), Question: control.OwnQuestion(tx, item.ID), PlanHold: control.NewStartHold(tx, item.ID),
		Stopped: current.Shelved(), Claimed: control.Claimed(tx, current), Resume: hadEarlierAttempt(tx, item.ID, ""), MergedAt: control.MergedAt(tx, item.ID), MergedHead: control.MergedHead(tx, item.ID),
		Crashes: control.Crashes(tx, current)}
	if current.ID != "" {
		t.NewestUpdate = tx.NewestBy(current.ID)
	}
	refused, predecessor := refusedSince(tx, item, current)
	t.Refused = refused
	switch {
	case predecessor.Moved(), predecessor.Shelved():
		t.Moved = predecessor
	case predecessor.Limited && predecessor.Reason == control.EndVanished:
		t.PriorLimit = predecessor
	}
	if u, ok := tx.LatestUpdate(item.ID, control.KindIntegrated); ok && item.Integrated != nil && t.MergedAt.IsZero() {
		t.MergedAt = u.At
	}
	if n := item.NoChange; n != nil && item.Kind == "task" {
		t.MergedAt, t.MergedHead = n.At, n.Head
	}
	if u, ok := tx.LatestUpdate(item.ID, control.KindFinished); ok && item.Integrated != nil && u.At.After(t.MergedAt) {
		t.MergedAt = u.At // reopened, and finished with nothing to add
	}
	for _, id := range item.Depends {
		if dep, _ := tx.Item(id); !control.Satisfied(tx, item.Plan, dep) {
			t.Blocked = append(t.Blocked, id)
		}
	}
	if req, ok := control.PendingMerge(tx, item.ID); ok {
		t.Merge = &req
	}
	if e, ok := tx.QueueEntry(item.ID); ok {
		t.Queue = &e
	}
	if h := tx.FinalByHost(repo)[current.Host].Holder; h != nil && h.Task == item.ID {
		t.FinalTurn = h
	}
	if u, ok := control.CleanedUp(tx, item.ID); ok && !u.At.Before(t.MergedAt) { // not one from before it was reopened
		t.Cleaned = &u
	}
	return t
}

// refusedSince is item's attempts that ended refused for their host's own
// setup, and, when current opened no window, the attempt it follows through
// any config refusals. Its move or limit resume still constrains where the
// next dispatch can go. A refused dispatch the operator stopped or moved ends
// that run, and is no refusal of its host's setup: its refusals were
// transient. Through one it stopped, or one ended unlaunched, only the work
// an earlier stop or wait set aside (control.Attempt.Shelved) still
// constrains the next dispatch.
func refusedSince(tx *control.Tx, item control.Item, current control.Attempt) ([]control.Attempt, control.Attempt) {
	attempts := tx.AttemptsFor(item.ID)
	slices.SortFunc(attempts, func(a, b control.Attempt) int { return control.Number(b.ID) - control.Number(a.ID) })
	var refused []control.Attempt
	var predecessor control.Attempt
	following, broken := current.Reason == control.EndRefused || current.State == "dispatching" || unopened(current), false
	for _, at := range attempts {
		earlier := control.Number(at.ID) <= control.Number(current.ID)
		switch {
		case at.ID == current.ID && at.State == "dispatching":
		case at.Reason == control.EndRefused && at.Ending == "":
			refused = append(refused, at)
		case following && earlier && unopened(at):
			broken = true
		case following && earlier:
			predecessor, following = at, false
		}
	}
	if broken && !predecessor.Shelved() {
		predecessor = control.Attempt{}
	}
	return refused, predecessor
}

// unopened reports whether at ended having opened no window, other than by
// the operator's move, which sends its task on.
func unopened(at control.Attempt) bool {
	return at.State == "ended" && at.Window == "" && !at.Moved() && !at.Shelved()
}

// withSession is item's record with its current attempt's session, as the
// fleet shows it and as the attempt's marks say it was flagged. A vanished
// attempt, or one that was stopped or waits on another task, has no session to
// observe: what it left is a stray.
func withSession(tx *control.Tx, item control.Item, fleet reconcile.Fleet) reconcile.Item {
	t := record(tx, item)
	t.Strays, t.StrayUnknown = strays(tx, item, fleet)
	at, ok := tx.Attempt(item.Attempt)
	if !ok || t.Vanished || at.Shelved() {
		return t
	}
	repo, _ := tx.Item(item.Repo)
	sess := observe(at, fleet, repo.Slug, control.Number(item.ID))
	sess.APIKeyRejected = at.APIKeyName != "" && keyRejected(at.APIKeyRejected, sess.KeyAuth)
	sess.StallNoted, sess.EngineWait = at.Notice, fleet.Waits[at.ID]
	sess.WaitingSince, sess.IdleSince, sess.LimitedSince = waitingSince(at, sess.EngineWait), at.IdleSince, at.LimitedSince
	if sess.ResetsAt == 0 && sess.Waiting {
		sess.ResetsAt = at.ResetsAt
	}
	if at.ResumedFor == sess.ResetsAt {
		sess.ResumeAt = at.ResumeAt
	}
	sess.FarNoted = at.FarFor == sess.ResetsAt && sess.ResetsAt > 0
	sess.StuckNoted = at.StuckFor == sess.ResetsAt && sess.ResetsAt > 0
	sess.LimitAsked = slices.Contains(tx.Host(at.Host).Limits[at.Harness].Tasks, item.ID)
	t.Session = &sess
	return t
}

// strays are item's attempts that ended moved, stopped or waiting, not yet released,
// whose run is still their host's newest of its name on a host that
// answered, oldest first: their window, live, dead or already gone, is
// released, pushing the branch. Only such a run's window is the attempt's,
// as a later session there may reuse its tmux id. unknown is set when such
// an attempt's host could not be read; a host gone from hosts.toml has
// nothing left to release. A stopped attempt the task has gone on from
// (followed) is none: pushing it now could race the newer session.
func strays(tx *control.Tx, item control.Item, fleet reconcile.Fleet) (out []reconcile.Stray, unknown bool) {
	repo, _ := tx.Item(item.Repo)
	attempts := tx.AttemptsFor(item.ID)
	for _, at := range attempts {
		if _, configured := fleet.Host(at.Host); at.Reason != control.EndMoved && !at.Shelved() || at.Window == "" || at.MoveReleased || !configured {
			continue
		}
		if at.Reason == control.EndStopped && followed(attempts, at) {
			continue
		}
		s := observe(at, fleet, repo.Slug, control.Number(item.ID))
		switch {
		case s.Unknown:
			unknown = true
		case newestRun(fleet, at, s.Name):
			out = append(out, reconcile.Stray{Attempt: at, Session: s})
		}
	}
	slices.SortFunc(out, func(a, b reconcile.Stray) int { return control.Number(a.Attempt.ID) - control.Number(b.Attempt.ID) })
	return out, unknown
}

// followed reports whether an attempt after at has gone on from its branch,
// may have, or was sent on without it: any but a dispatch that is refused,
// or ended having opened no window, unless the operator moved it.
func followed(attempts []control.Attempt, at control.Attempt) bool {
	return slices.ContainsFunc(attempts, func(o control.Attempt) bool {
		waiting := control.RefusedDispatch(o) && o.Ending != control.EndMoved
		return control.Number(o.ID) > control.Number(at.ID) && !waiting && !unopened(o)
	})
}

// newestRun reports whether at's host shows at's run as its newest of name.
func newestRun(fleet reconcile.Fleet, at control.Attempt, name string) bool {
	h, ok := fleet.Host(at.Host)
	return ok && slices.ContainsFunc(h.Status.Runs, func(r hostops.Run) bool { return r.Name == name && r.Record.RunID == at.RunID })
}

// observe is what the fleet shows of an attempt's session, on the host that
// runs it. A host that cannot be read, or whose run records cannot be, leaves
// it unknown; so does an unfinished dispatch without its window.
func observe(at control.Attempt, fleet reconcile.Fleet, slug string, number int) reconcile.Session {
	s := reconcile.Session{Name: sessionName(slug, number), Host: at.Host, WindowID: at.Window, Spawned: at.Started, Mode: "hands-off"}
	for _, h := range fleet.Hosts {
		if h.Name != at.Host {
			continue
		}
		if h.Unreachable != "" || h.Status.RunsError != "" {
			s.Unknown = true
			return s
		}
		for _, r := range h.Status.Runs {
			if r.Name == s.Name && r.Record.RunID == at.RunID {
				withRunObservation(&s, r, at.APIKeyName != "")
			}
		}
		if w, ok := matchWindow(at, h.Status, s.Name); ok {
			withWindow(&s, w)
			s.Harness = at.Harness
			s.SignedOut = at.APIKeyName == "" && h.SignedOut(at.Harness)
			if at.APIKeyName != "" {
				s.Screen = ""
			}
			return s
		}
		s.Unknown = at.State == "dispatching"
		return s
	}
	s.Unknown = true
	return s
}

// withRunObservation copies an exact run match. A worker predating keyed
// pane redaction may still return a tail that must stay out of attempt reads.
func withRunObservation(s *reconcile.Session, r hostops.Run, keyed bool) {
	s.Worktree, s.Branch, s.KeyAuth = r.Record.Worktree, r.Record.Branch, r.KeyAuth
	if !keyed {
		s.PaneTail = r.PaneTail
	}
	s.OOM = r.OOM
	if r.Limit != nil {
		s.DiedAtLimit, s.ResetsAt = true, r.Limit.ResetsAt
	}
}

// withWindow sets what the session's window says of it.
func withWindow(s *reconcile.Session, w hostops.Window) {
	s.Live = w.Alive
	s.DeadWindow = !w.Alive
	s.Dialog = w.Alive && w.State == session.StateWaiting && w.Dialog
	s.Waiting = w.Alive && w.State == session.StateWaiting && !w.Dialog
	s.Working = w.Alive && w.State == session.StateWorking && !w.Background
	s.Background = w.Alive && w.State == session.StateWorking && w.Background
	if w.Alive && w.LastActivity > 0 {
		s.LastActivity = time.Unix(w.LastActivity, 0)
	}
	s.Limited = w.Alive && w.State == session.StateLimited
	s.DiedAtLimit = s.DiedAtLimit && !w.Alive
	if w.Alive {
		s.ResetsAt = w.ResetsAt
	}
	s.Screen = w.Screen
	s.Denial = w.Denial
}

func (c *Coordinator) keepObservations(v reconcile.View) error {
	return write(c.Service.Store, func(tx *control.Tx) error {
		for _, t := range v.Sessions() {
			at, _ := tx.Attempt(t.Attempt)
			if at.ID == "" || t.Session.Unknown {
				continue
			}
			item, _ := tx.Item(t.ID)
			before := at
			at = kept(at, *t.Session, v.Now, coordinating(tx, item))
			if _, waiting := v.Fleet.Parked[at.ID]; waiting && t.Merge != nil {
				if e, ok := tx.QueueEntry(t.ID); ok && e.Phase == control.QueueRefresh && e.Request == t.Merge.ID {
					at.DeferredRefresh = e.Request
				}
			} else {
				at.DeferredRefresh = 0
			}
			if t.AtHardStop() {
				// The wait is the protocol's: its stall clock starts once
				// the operator answers.
				at.WaitingSince = time.Time{}
			}
			control.RecordEndedSpells(tx, before, at, v.Now)
			tx.PutAttempt(at)
			// Each pass stores what the task's records give its timeline.
			control.DeriveTimeline(tx, t.ID)
		}
		return nil
	})
}

// coordinating reports whether item's plan coordination still runs.
func coordinating(tx *control.Tx, item control.Item) bool {
	return control.Root(tx, item).Coordinating
}

// since is the start of a spell that holds now: the recorded start, or now
// for a spell just begun. A spell that does not hold has none.
func since(start time.Time, holds bool, now time.Time) time.Time {
	switch {
	case !holds:
		return time.Time{}
	case start.IsZero():
		return now
	}
	return start
}

func keyRejected(previous bool, observed string) bool {
	return observed == session.KeyAuthRejected || previous && observed != session.KeyAuthAccepted
}

// spoke is when the idle session last spoke in its pane: its last activity,
// which catches a turn too short for a pass to see, or, on a host that does
// not know it, now for an idle spell just begun. It never goes back.
func spoke(at control.Attempt, sess reconcile.Session, now time.Time) time.Time {
	last := sess.LastActivity.UTC()
	if sess.LastActivity.IsZero() && at.IdleSince.IsZero() {
		last = now
	}
	if last.After(at.SessionSpoke) {
		return last
	}
	return at.SessionSpoke
}

// waitingSince is the start of at's wait for input that w, what of engine's
// it waits on now, leaves standing: none during a wait on engine, nor when a
// slot is first reserved to deliver w's message. A wake that keeps failing
// leaves the clock running.
func waitingSince(at control.Attempt, w control.EngineWait) time.Time {
	if w.Reason != "" || w.Message != 0 && w.Message != at.Wait.Message {
		return time.Time{}
	}
	return at.WaitingSince
}

// kept is at with one pass's observation of its session applied: what of
// engine's it waits on, the starts of any other wait and of an idle spell,
// when it last spoke, a limit reset, and when it was seen live. A window is
// recorded as seen live only while coordination runs, so a pass that
// overlaps a stop never dates the sighting after it.
func kept(at control.Attempt, sess reconcile.Session, now time.Time, coordinating bool) control.Attempt {
	if at.APIKeyName != "" {
		at.APIKeyRejected = keyRejected(at.APIKeyRejected, sess.KeyAuth)
	}
	waiting := waitingSince(at, sess.EngineWait)
	at.Wait = sess.EngineWait
	at.WaitingSince = since(waiting, (sess.Waiting && sess.Idle() || sess.AtDialog()) && sess.ResetsAt == 0 && at.Wait.Reason == "", now)
	if sess.Idle() {
		at.SessionSpoke = spoke(at, sess, now)
	}
	at.IdleSince = since(at.IdleSince, sess.Idle() && sess.ResetsAt == 0, now)
	at.LimitedSince = since(at.LimitedSince, sess.Live && sess.Limited, now)
	if sess.ResetsAt > 0 {
		at.ResetsAt = sess.ResetsAt
	}
	if sess.Live && coordinating {
		at.LiveAt = now
	}
	if sess.Live && !sess.Waiting && !sess.Limited {
		at.ResetsAt = 0
	}
	return at
}
