package reconcile

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

// Decide works out one pass for v's root, in order: cleanup of a done root,
// a lint failure, the planner, and the tasks. The merge queue is decided
// before it, by DecideQueue.
func Decide(v View) []Action {
	var acts []Action
	switch {
	case v.Root.State == "done":
		return append(acts, cleanup(v)...)
	case v.Root.Dropped != nil:
		// Its drop waits for a merge or launch in flight: nothing starts.
		return append(acts, releaseMoved(v)...)
	case v.unlinted():
		return append(acts, lintFailed(v.Root, "Plan lint failed.", fmt.Sprint(v.Lint)))
	}
	if plan, done := planStep(v); done {
		return append(acts, plan...)
	}
	dead := deadSessions(v)
	acts = append(acts, dead...)
	v.Fleet = v.Fleet.dyingAtLimit(v, dead)
	acts = append(acts, releaseMoved(v)...)
	acts = append(acts, moveWaits(v)...)
	acts = append(acts, stalls(v)...)
	acts = append(acts, quiets(v)...)
	acts = append(acts, reaps(v)...)
	acts = append(acts, limitNotes(v)...)
	placed := place(v)
	acts = append(acts, placed...)
	// A plan in plan delivery is done only once its delivery is verified,
	// never because its tasks are, unless they left nothing to deliver.
	if v.finished() && (control.EffectiveDelivery(v.Root.Item) != control.DeliveryPlan || control.EndsUnchanged(v.Root.Item, v.tasks())) {
		done := summary(v)
		acts = append(acts, Action{Kind: SetState, Item: v.Root.ID, State: "done", Key: "finished", Text: control.JoinParts(done), Parts: done})
	}
	return acts
}

// unlinted reports whether v's lint stops the pass before it looks at the tasks.
func (v View) unlinted() bool { return len(v.Lint) > 0 && v.Root.State != "approved" }

// finished reports whether every task is done or dropped, and at least one
// done.
func (v View) finished() bool {
	return !slices.ContainsFunc(v.Tasks, Item.open) && slices.ContainsFunc(v.Tasks, func(t Item) bool { return t.State == "done" })
}

// tasks are the plan's tasks as the server records them.
func (v View) tasks() []control.Item {
	out := make([]control.Item, len(v.Tasks))
	for i, t := range v.Tasks {
		out[i] = t.Item
	}
	return out
}

// notice is a Notice of t, told once per key: p says what it tells, and its
// Text is p's join.
func notice(t Item, key string, p control.Parts) Action {
	return Action{Kind: Notice, Item: t.ID, Key: key, Text: control.JoinParts(p), Parts: p}
}

// stuck is a notice of t for a wait that leaves it stuck while it lasts:
// the notice is the thread's record of it, and Causes what the operator is
// shown.
func stuck(t Item, key, lead, detail, next string) Action {
	a := notice(t, key, control.NoticeOf(control.NoticeStuck, lead, detail, next))
	a.Stuck = control.StuckBlocked
	return a
}

// lintFailed is the notice of plan p, which is stuck until its lint passes.
func lintFailed(p Item, lead, detail string) Action {
	a := stuck(p, fmt.Sprintf("lint/%d", p.Version), lead, detail, "engine lint "+p.ID)
	a.Stuck = control.StuckFailed
	return a
}

// planStep starts the planner, then lints its plan. Until the plan is
// planned, it is the whole pass. A planner that died without writing a task
// is ended, and the next pass starts a new one.
func planStep(v View) ([]Action, bool) {
	p := v.Root
	planner := p.Session
	if p.Current.State == "ended" {
		planner = nil
	}
	switch {
	case p.State == "planned" || p.State == "done":
		return nil, false
	case p.State != "approved":
		return []Action{{Kind: Stop, Item: p.ID, Text: p.ID + " is not approved"}}, true
	case p.Current.Recovery != "" && p.Current.Reason == control.EndMoved, p.Current.Reason == control.EndStopped:
		return plannerRestart(v), true
	case planner != nil && planner.Unknown:
		return nil, true
	case planner != nil && planner.Live:
		if acts := limit(v, p); len(acts) > 0 {
			return acts, true
		}
		if !p.AtHardStop() && planner.Waited(v.Now, StallWait) && !planner.Flagged(planner.WaitingSince) {
			return stall(p, planner.WaitingSince, waited(*planner, "the planner "+planner.Name, v.Now)), true
		}
		return quiet(v, p), true
	case len(v.Tasks) == 0 && planner != nil:
		return []Action{plannerEnd(p)}, true
	case len(v.Tasks) == 0:
		return plannerStart(v), true
	case len(v.Lint) > 0:
		return []Action{lintFailed(p, "Plan lint failed, so no tasks were dispatched: fix the cards and restart coordination.", "")}, true
	}
	return []Action{{Kind: SetState, Item: p.ID, State: "planned"}}, true
}

// plannerRestart is the step of a plan whose planner recovery restarted, or
// a drop, since reopened, stopped: the old window is released, keeping its worktree and pushing nothing,
// then, once nothing of it can run (MoveWait), a new planner starts as a
// resume, whether or not the old one wrote cards: it reuses them.
func plannerRestart(v View) []Action {
	p := v.Root
	var acts []Action
	for _, s := range p.Strays {
		acts = append(acts, Action{Kind: Release, Item: p.ID, Attempt: s.Attempt.ID, Session: s.Session, Moved: true, Stopped: true,
			Text: movedText(p, s.Attempt)})
	}
	if len(acts) > 0 || v.MoveWait(p) != "" || v.Fleet.LiveAnywhere(p.Name) {
		return acts
	}
	return plannerStart(v)
}

// plannerEnd ends the attempt of plan p's planner, whose window is gone.
func plannerEnd(p Item) Action {
	s := *p.Session
	a := deathEnd(p, s, DeathText("the planner "+s.Name, s))
	if s.DiedAtLimit {
		a.Text = "the planner " + s.Name + " died at a usage limit"
		a.AtLimit, a.ResetsAt = true, s.ResetsAt
	}
	return a
}

// plannerStart starts a planner on a plan with no task, unless the plan has
// an open question of its own, its last planner died at a usage limit that
// has not reset, or this host is paused or has no free slot. What keeps this
// host from running it is told with or without a slot.
func plannerStart(v View) []Action {
	if v.Root.LimitHeld || v.Root.Question > 0 || plannerLimited(v.Root.Current, v.Now) {
		return nil
	}
	if local, ok := v.Fleet.Host(v.Fleet.Local); !ok || local.launchPaused("") {
		return nil
	}
	p, at := v.Root, v.Root.Current
	if v.Fleet.PlannerRatio && p.Harness == "" && p.LimitResume.ID == "" && (at.Reason != control.EndMoved || at.MoveHarness == "") {
		return balancedPlanner(v)
	}
	if a := plannerDispatch(v); a.Kind != Dispatch || v.Fleet.LocalFree() > 0 {
		return []Action{a}
	}
	return nil
}

// balancedPlanner applies the normal placement checks while keeping the
// planner on the coordinator's host.
func balancedPlanner(v View) []Action {
	p := v.Root
	seat := v.Fleet.Place([]Want{{ID: p.ID, Repo: p.Repo, Host: v.Fleet.Local, Refused: p.Refused}})[0]
	if seat.Harness != "" {
		return []Action{{Kind: Dispatch, Item: p.ID, Host: seat.Host, Harness: seat.Harness, Rule: seat.Rule, Resume: p.Resume, Text: "no tasks yet"}}
	}
	if seat.Notify {
		a := stuck(p, plannerKey(p, "balance"),
			"The planner waits: "+seat.Wait+".", "", setupCommand(v.Fleet.Local))
		a.Ways = seat.Ways
		return []Action{a}
	}
	return nil
}

// plannerLimited reports whether at, a planner's ended attempt, died at a
// usage limit that still holds: until ResumeDelay after a known reset, or
// for ProbeEvery after the death when the reset is unknown.
func plannerLimited(at control.Attempt, now time.Time) bool {
	return at.Limited && now.Before(LimitDeathRetryAt(at))
}

// plannerDispatch starts the planner on this host, with the plan's harness
// or the default. A harness this host does not run, or one signed out here,
// is a notice instead.
func plannerDispatch(v View) Action {
	p := v.Root
	host := v.Fleet.Local
	harness := cmp.Or(p.Harness, v.Fleet.DefaultHarness)
	if p.LimitResume.ID != "" {
		harness = p.LimitResume.Harness
	}
	if at := p.Current; at.Reason == control.EndMoved && at.MoveHarness != "" {
		harness = at.MoveHarness // a restart keeps the planner's harness
	}
	local, _ := v.Fleet.Host(host)
	if _, ok := v.Fleet.Caps[harness]; ok && slices.Contains(local.Harnesses, harness) {
		if local.SignedOut(harness) {
			a := stuck(p, plannerKey(p, "signin")+"/"+harness,
				"The planner waits: "+signedOutIs(host, harness)+".", "It starts once the harness is signed in.", setupCommand(host))
			a.Ways = []string{signedOutWay(host, harness)}
			return a
		}
		rule := control.RuleDefault
		if p.Harness != "" {
			rule = control.RuleCard
		}
		return Action{Kind: Dispatch, Item: p.ID, Host: host, Harness: harness, Rule: rule, Resume: p.Resume, Text: "no tasks yet"}
	}
	return stuck(p, plannerKey(p, "harness"),
		fmt.Sprintf("The planner was not started: planner harness %s is not one host %s runs.", harness, host),
		"Edit the plan's harness or the host config.", "engine plan show "+p.ID)
}

// stall flags a session once per start or wait. A task waiting on its merge
// waits on the coordinator, not outside the protocol, and is not flagged.
// a holds what to say of it: its parts, and the reason it is stuck, if it is.
func stall(t Item, at time.Time, a Action) []Action {
	if t.Merge != nil {
		return nil
	}
	reason, why, ways := a.Stuck, a.Why, a.Ways
	a = notice(t, fmt.Sprintf("stall/%s/%d", t.Current.ID, at.Unix()), a.Parts)
	a.Attempt, a.Stalled, a.Stuck, a.Why, a.Ways = t.Current.ID, at, reason, why, ways
	return []Action{a}
}

// waited is what a stall says of session s, which waits for input: its
// notice says for how long, and its cause only that it does.
func waited(s Session, who string, now time.Time) Action {
	a := Action{Parts: WaitText(s, who, now), Stuck: control.StuckWaiting, Why: waitParts(s, who+" waits for input").Lead}
	if s.SignedOut && !s.AtDialog() && !s.Denied() { // the sign-in is all it waits for
		a.Ways = []string{signedOutWay(s.Host, s.Harness)}
	}
	return a
}

// limit is a limited session's resume or alert, unless it is at a hard
// stop.
func limit(v View, t Item) []Action {
	if t.Current.APIKeyName != "" || t.state() == "needs-human" || t.Session == nil {
		return nil
	}
	s := *t.Session
	step, p := Limit(s, v.Now)
	switch step {
	case LimitResume:
		return []Action{{Kind: Resume, Item: t.ID, Attempt: t.Current.ID, ResetsAt: s.ResetsAt, Session: s, Text: p.Lead}}
	case LimitFar, LimitStuck:
		kind := map[LimitStep]string{LimitFar: "far", LimitStuck: "stuck"}[step]
		a := notice(t, fmt.Sprintf("limit/%s/%s/%d", kind, t.Current.ID, s.ResetsAt), p)
		a.Attempt, a.Limit, a.Far = t.Current.ID, s.ResetsAt, step == LimitFar
		if step == LimitStuck {
			a.Stuck = control.StuckBlocked
		}
		return []Action{a}
	}
	return nil
}

// deadSessions ends the attempt of a held open task whose session is dead:
// at a usage limit when its run's limit marker is set.
func deadSessions(v View) []Action {
	var acts []Action
	for _, t := range v.Tasks {
		s := t.Session
		if s == nil || !t.open() || !t.claimed() || s.Live || s.Unknown {
			continue
		}
		a := deathEnd(t, *s, DeathText("its session "+s.Name, *s))
		if s.DiedAtLimit {
			a.Text = "its session " + s.Name + " died at a usage limit"
			a.AtLimit, a.ResetsAt, a.Probe = true, s.ResetsAt, v.Fleet.probe(t)
		}
		acts = append(acts, a)
	}
	return acts
}

// moveWaits tells the operator, once per move, whoever made it, that a moved task waits for its old host, which could not be
// read, to release its old session, as a task that was stopped, or waited
// on another, does once nothing else holds it; or, after recovery's move, for a host
// gone from hosts.toml, or a release that reported no head (noticedWait).
func moveWaits(v View) []Action {
	var acts []Action
	for _, t := range v.Tasks {
		why := v.MoveWait(t)
		if !t.open() || len(t.Strays) > 0 || !noticedWait(t, why) ||
			t.Current.Shelved() && (t.Held || len(t.Blocked) > 0) {
			continue
		}
		where, command := "elsewhere", moveCommand(t)
		if at := t.Current; at.Recovery != "" && at.MoveHost == at.Host {
			// A restart in place: only a move elsewhere goes on without it.
			where, command = "there", "engine task move "+t.ID+" --yes"
		}
		lead := fmt.Sprintf("%s waits for host %s, which could not be read, to release its old session before it resumes %s.", t.ID, t.Current.Host, where)
		detail := "Moving it sends it on without waiting; the old session may then still push."
		switch {
		case why == headlessWait(t.Current):
			lead, detail = fmt.Sprintf("%s waits before it resumes %s: %s.", t.ID, where, why), "Moving it again resumes it now, from what origin has."
		case why != unreadWait(t.Current):
			lead = fmt.Sprintf("%s waits before it resumes %s: %s.", t.ID, where, why)
		}
		a := stuck(t, "move-wait/"+t.Current.ID, lead, detail, command)
		a.Unread = why == unreadWait(t.Current)
		acts = append(acts, a)
	}
	return acts
}

// moveCommand is the command that moves t again to where its move sends it,
// confirmed.
func moveCommand(t Item) string {
	text := "engine task move " + t.ID
	if h := t.Current.MoveHost; h != "" {
		text += " --host " + h
	}
	if h := t.Current.MoveHarness; h != "" {
		text += " --harness " + h
	}
	return text + " --yes"
}

// Releases are the releases alone of a pass over v: what a plan whose
// coordination is stopped still needs.
func Releases(v View) []Action { return releaseMoved(v) }

// releaseMoved releases each window a moved, stopped or waiting attempt left on a host that
// answered, pushing its branch first and keeping the worktree and branch. It
// repeats each pass until the release succeeds, so the task's next dispatch
// waits for it (moveHeld). A done task's is only closed, as Stopped: its
// merged branch is not pushed again; nor is a planner's, which has none.
func releaseMoved(v View) []Action {
	var acts []Action
	for _, t := range v.Tasks {
		for _, s := range t.Strays {
			acts = append(acts, Action{Kind: Release, Item: t.ID, Attempt: s.Attempt.ID, Session: s.Session, Moved: true,
				Stopped: t.State == "done" || t.Kind == "plan", Text: movedText(t, s.Attempt)})
		}
	}
	return acts
}

// movedText says who moved, stopped or dropped t, whose attempt at is
// released.
func movedText(t Item, at control.Attempt) string {
	switch {
	case t.State == control.StateCancelled:
		return t.Dropped.DirectedBy() + " dropped it"
	case t.Kind == "plan" && at.Reason == control.EndStopped:
		return at.DirectedBy() + " dropped its plan, since reopened"
	case t.Kind == "plan":
		return "recovery restarts its planner"
	case at.Reason == control.EndWaiting:
		return "its task waits on another"
	case at.Reason == control.EndStopped:
		return "its task was stopped"
	case at.SelfMoved():
		return "its own session moved its task"
	case at.Recovery == "":
		return at.DirectedBy() + " moved its task"
	case at.MoveHost == at.Host:
		return "recovery restarts its session"
	}
	return "recovery moved its task"
}

// stalls flags a session that has not claimed in time, that died before
// claiming, or that waits with no hard stop raised: once per wait, and once per
// session that died. A limited session gets its limit step instead.
func stalls(v View) []Action {
	var acts []Action
	for _, t := range v.Tasks {
		if a, ok := probeHit(v, t); ok {
			acts = append(acts, a)
			continue
		}
		if t.open() && !t.Stopped {
			acts = append(acts, limit(v, t)...)
		}
		s := t.Session
		if s == nil || !t.open() || t.Stopped || s.Unknown || s.Limited || s.APIKeyRejected || s.Waiting && s.ResetsAt > 0 {
			continue
		}
		if !s.Live {
			if !t.taken() && !s.Flagged(s.Spawned) {
				acts = append(acts, stall(t, s.Spawned, Action{Parts: control.NoticeOf(control.NoticeSession,
					s.Name+" ended before it claimed the task; it will be started again.", "", "")})...)
			}
			continue
		}
		switch {
		case !t.claimed() && v.Now.Sub(s.Spawned) >= ClaimWait && !s.Flagged(s.Spawned):
			p := control.NoticeOf(control.NoticeStuck, fmt.Sprintf("%s has not claimed the task %s after it started.", s.Name, ClaimWait), "", "")
			if s.AtDialog() {
				p = DialogText(p)
			}
			acts = append(acts, stall(t, s.Spawned, Action{Parts: p, Stuck: control.StuckWaiting})...)
		case t.claimed() && !t.AtHardStop() && s.Waited(v.Now, StallWait) && !s.Flagged(s.WaitingSince):
			acts = append(acts, stall(t, s.WaitingSince, waited(*s, s.Name, v.Now))...)
		}
	}
	return acts
}

// summary is the done plan's notice: each task done and its PR, one a line.
func summary(v View) control.Parts {
	var lines []string
	for _, t := range v.Tasks {
		if t.State != "done" {
			continue
		}
		landed := t.PR
		if t.NoChange != nil {
			landed = "(no change: " + t.Result + ")"
		}
		lines = append(lines, fmt.Sprintf("%s: %s %s", t.ID, t.Title, landed))
	}
	return control.NoticeOf(control.NoticePlanComplete, control.PlanCompleteLead, strings.Join(lines, "\n"), "")
}
