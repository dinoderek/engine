package control

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"
)

// questions are the items an open question holds: the task whose session
// asked, or the item asked about. A fleet question holds none.
func (r *stuckRead) questions(open []Update) {
	var held []string
	for _, u := range open {
		held = append(held, cmp.Or(u.Task, u.Item))
	}
	maps.Copy(r.items, r.tx.ItemsByID(held))
	for i, u := range open {
		id := held[i]
		if id == "" {
			continue
		}
		n := strconv.Itoa(u.ID)
		it := r.item(id)
		key := id + "/" + StuckQuestion + "/" + n
		r.found[key] = &Stuck{ID: key, Item: id, Plan: it.Plan, Title: Summary(it.Title), Reason: StuckQuestion, Since: u.At,
			Text: PartsOf(u).Lead, Next: "engine resolve " + n + " \"<answer>\"", Question: u.ID}
		r.order = append(r.order, key)
	}
}

// The words of other packages that a cause is told apart by: a refusal's cause
// for the host's own setup (hostops.CauseConfig), and the class and causes of an
// incident on a start that hosts refuse or placement holds back
// (recovery.Dispatch, reconcile.CauseRefused and CauseHeld), or on a session's
// wait (recovery.Session, reconcile.CauseStalled).
const (
	refusedForSetup = "config"
	classDispatch   = "dispatch"
	causeRefused    = "dispatch-refused"
	causeHeld       = "start-held"
	classSession    = "session"
	causeStalled    = "session-stalled"
)

// RefusedWay is the way to start an item, on API key key if any, that host's
// refusal of harness closes (Cause.Ways).
func RefusedWay(host, harness, key string) string {
	way := "refused/" + host + "/" + harness
	if key != "" {
		way += "/" + key
	}
	return way
}

// refusedStart reports whether inc is about a start that hosts refuse, not one
// whose outcome is unknown.
func (inc Incident) refusedStart() bool {
	return inc.Class == classDispatch && (inc.Cause == causeRefused || inc.Cause == causeHeld)
}

// incidents are the items automatic recovery gave up on, and those it only
// recommends an action for, unless its session is at a usage limit that
// resets. An incident it still works on marks its item handled. A host's
// incident is the host's, not an item's, and one that only kept a done task's
// worktree holds nothing up: its notice says what was left.
func (r *stuckRead) incidents() {
	for _, inc := range r.tx.OpenIncidents() {
		id := inc.Target
		if id == "" || !r.runs(id) {
			continue
		}
		r.handled[id] = r.handled[id] || inc.Escalated.IsZero()
		r.tried[id] = joinWords(r.tried[id], inc.tried())
		if r.resets(id) || inc.preserved() {
			continue
		}
		if !inc.Escalated.IsZero() {
			c := stuckCause{since: inc.Escalated, incident: inc.ID, next: "engine recovery status",
				text: sentence(fmt.Sprintf("Recovery gave up on its %s incident %s (%s): %s", inc.Class, inc.ID, inc.Cause, Summary(inc.Escalation)))}
			if inc.refusedStart() {
				r.gaveUp[id+"/"+StuckBlocked], c.start = inc.Escalated, startGivenUp
				c.over = inc.Attempt != r.item(id).Attempt || r.started(id) // it was dispatched since
				if host, harness, w, ok := r.refusals.find(id); ok {
					refusal := r.refusedBy(id, host, harness, w.Since)
					c.ways, c.shared = refusal.ways, refusal.shared
				}
			}
			if inc.stalled() {
				at, _ := r.tx.Attempt(inc.Attempt)
				r.gaveUp[id+"/"+StuckWaiting], c.wait = inc.Escalated, inc.ID
				c.over = at.State == "ended" // its next execution waits anew
			}
			r.addCause(id, StuckRecovery, c)
			continue
		}
		if i := len(inc.Actions) - 1; i >= 0 && inc.Actions[i].Mode == ModeAdvise && inc.Actions[i].Status == ActionProposed {
			a := inc.Actions[i]
			r.addCause(id, StuckRecovery, stuckCause{since: r.proposedSince(inc), incident: inc.ID, next: "engine recovery status",
				text: sentence(fmt.Sprintf("Recovery recommends %s on %s and does nothing itself (%s, %s): %s", a.Action, a.Target, inc.ID, inc.Cause, Summary(a.Reason)))})
		}
	}
}

// tried is what recovery did about inc, each action with how it ended: not
// what it only proposed or never ran, as a diagnosis that was unavailable.
func (inc Incident) tried() string {
	out := ""
	rounds := slices.DeleteFunc(slices.Clone(inc.Rounds), func(r RecoveryRound) bool { return strings.HasPrefix(r.Outcome, "unavailable") })
	if n := len(rounds); n == 1 {
		out = "1 diagnosis"
	} else if n > 1 {
		out = fmt.Sprintf("%d diagnoses", n)
	}
	for _, a := range inc.Actions {
		if a.Status != ActionProposed && a.Status != ActionSuperseded {
			out = joinWords(out, a.Action+" ("+a.Status+")")
		}
	}
	return out
}

// joinWords is a and b with a comma between, or the one that says something.
func joinWords(a, b string) string {
	if a == "" || b == "" {
		return a + b
	}
	return a + ", " + b
}

// preserved reports whether inc's last action kept a worktree and branch for
// the operator (recovery.Preserve), which its next check closes it for.
func (inc Incident) preserved() bool {
	i := len(inc.Actions) - 1
	return i >= 0 && inc.Actions[i].Action == "preserve" && (inc.Actions[i].Status == ActionIntent || inc.Actions[i].Status == ActionApplied || inc.Actions[i].Status == ActionVerified)
}

// proposedSince is when inc's first proposal was made: a later round's does
// not start the wait again.
func (r *stuckRead) proposedSince(inc Incident) time.Time {
	i := slices.IndexFunc(inc.Actions, func(a RecoveryAction) bool { return a.Status == ActionProposed })
	return inc.Actions[i].Recorded
}

// resets reports whether item id's execution is at a usage limit that ends by
// itself: its reset is known and ahead, and no continue or key failed at it.
func (r *stuckRead) resets(id string) bool {
	at, _ := r.tx.Attempt(r.item(id).Attempt)
	return at.ResetsAt > r.now.Unix() && at.ResumeAt.IsZero() && !at.APIKeyRejected && (at.Limited || !at.LimitedSince.IsZero())
}

// held are the tasks recovery held, and those their own session stopped
// without being asked to (HeldBySession), which no pass resumes.
func (r *stuckRead) held() {
	for _, it := range r.tx.heldByEngine() {
		r.items[it.ID] = it
		plan := r.root(it.ID)
		stop, stopped := r.tx.LatestUpdate(plan.ID, "stop")
		next := "engine task resume " + it.ID
		if !plan.Coordinating {
			next = "engine run " + plan.ID + " && " + next
		}
		if it.HeldBy == HeldByRecovery {
			if u, ok := r.tx.LatestUpdate(it.ID, "held"); ok && plan.Coordinating {
				r.add(it.ID, StuckRecovery, u.At, sentence(capitalized(Summary(u.Body))), next)
			}
			continue
		}
		u, ok := r.tx.LatestUpdate(it.ID, "execution-ended")
		if !ok || Closed(plan.State) || stopped && stop.Author == "operator" && !plan.Coordinating {
			continue
		}
		r.add(it.ID, StuckBlocked, u.At, sentence("Its own session stopped it, and no pass resumes it: "+Summary(strings.TrimPrefix(u.Body, EndStopped+": "))), next)
	}
}

// planners are the plans whose planner failed, which stopped their
// coordination. The operator's stop since then settles it.
func (r *stuckRead) planners() {
	for _, row := range r.tx.failedPlanners() {
		plan, ended := row.Plan, row.Ended
		if stop, ok := r.tx.LatestUpdate(plan.ID, "stop"); len(plan.After) > 0 || ok && !stop.At.Before(ended) {
			continue
		}
		r.add(plan.ID, StuckFailed, ended, "Its planner failed, so the plan's coordination stopped.", "engine run "+plan.ID)
	}
}

// branches are the plans whose integration branch is missing or was moved.
func (r *stuckRead) branches() {
	for _, plan := range r.tx.CoordinatedItems() {
		in := plan.Integration
		if plan.State != "planned" || in == nil || !in.Missing && in.Moved == "" {
			continue
		}
		r.items[plan.ID] = plan
		u, _ := r.tx.LatestUpdate(plan.ID, KindIntegrationMissing)
		push, text := "engine updates "+plan.ID, "Its integration branch "+in.Branch
		if in.Missing {
			push = fmt.Sprintf("git push origin %s:refs/heads/%s", in.Tip, in.Branch)
			text += " is missing on origin, so nothing integrates until it is back at " + in.Tip + "."
		} else {
			text += fmt.Sprintf(" is at %s, which engine did not put there, so nothing integrates until it is back at %s.", in.Moved, in.Tip)
		}
		r.add(plan.ID, StuckBranch, u.At, text, push)
	}
}

// waits are the plans that wait to start, and the suspended tasks, whose
// wait cannot end without the operator (waitingOn). A pass dates each
// (noted), so one not yet dated is not told.
func (r *stuckRead) waits() {
	check := func(it Item, consumer string, on []string, next string) {
		if it.AfterSince.IsZero() {
			return
		}
		var deps []Item
		for _, id := range on {
			deps = append(deps, r.item(id))
		}
		if _, stuck, by := waitingOn(r.tx, consumer, deps); len(stuck) > 0 {
			r.items[it.ID] = it
			r.addCause(it.ID, StuckBlocked, stuckCause{since: it.AfterSince, next: next, on: by,
				text: "What it waits on cannot finish without you: " + strings.Join(stuck, "; ") + "."})
		}
	}
	for _, plan := range r.tx.WaitingPlans() {
		if !Closed(plan.State) {
			check(plan, plan.ID, plan.After, "engine plan show "+plan.ID)
		}
	}
	for _, task := range r.tx.SuspendedTasks() {
		if r.open(task.ID) {
			check(task, task.Plan, task.Depends, "engine task show "+task.ID)
		}
	}
}

// launches are the items hosts have refused to start for RefusedWaitLimit,
// and the reserved dispatches that cannot be told started or not.
func (r *stuckRead) launches() {
	due := func(since time.Time) bool { return !since.IsZero() && r.now.Sub(since) >= RefusedWaitLimit }
	for _, at := range r.tx.DispatchingAttempts() {
		if !r.open(at.Item) || r.handled[at.Item] {
			continue
		}
		reconcile := fmt.Sprintf("engine attempt reconcile %s \"<evidence>\"", at.ID)
		switch {
		case at.ReplayWait != "" && (at.ReplayUnread.IsZero() || due(at.ReplayUnread)):
			r.add(at.Item, StuckBlocked, at.Started, sentence("Its dispatch to "+at.Host+" stays reserved: "+Summary(at.ReplayWait)), reconcile)
		case due(at.RefusedSince):
			r.addCause(at.Item, StuckRefused, r.refusedBy(at.Item, at.Host, at.Harness, at.RefusedSince))
		case at.Refusals == 0 && (at.Launching || at.Unresolved) && due(at.Started):
			r.add(at.Item, StuckBlocked, at.Started, "Its launch on "+at.Host+" has no known outcome, so its dispatch stays reserved.", reconcile)
		}
	}
	r.refusals.each(func(host, harness string) {
		for _, id := range slices.Sorted(maps.Keys(r.refusals[host][harness].Items)) {
			w := r.refusals[host][harness].Items[id]
			if !waitsToStart(r.tx, id) || r.handled[id] {
				continue
			}
			refusal := r.refusedBy(id, host, harness, w.Since)
			if due(w.Since) {
				r.addCause(id, StuckRefused, refusal)
			}
			r.askedWay[id] = refusal.ways[0]
			r.asked(id, w.Question)
		}
	})
}

// asked notes the fleet question about the refusals of id, if there is one:
// open, it covers id's entry; answered, the operator knows of it.
func (r *stuckRead) asked(id string, question int) {
	switch s := r.found[id+"/"+StuckRefused]; {
	case question == 0:
	case r.tx.Resolution(question) == 0:
		r.covered[id] = question
	case s != nil:
		s.Answered, s.waited = true, true
	}
}

// refusedBy is the cause that host has refused to start item id with harness.
// It is one cause on every item when it is the host's own setup: the item's
// execution was refused for that, or none is dispatched, or its launch has no
// answer yet, and placement held the item back, which it does for nothing else
// (reconcile.Refusing).
func (r *stuckRead) refusedBy(id, host, harness string, since time.Time) stuckCause {
	at, _ := r.tx.Attempt(r.item(id).Attempt)
	text := fmt.Sprintf("Host %s has refused to start it with %s for over %d minutes", host, harness, int(RefusedWaitLimit.Minutes()))
	if at.Refusal != "" {
		text += ": " + Summary(at.Refusal)
	}
	key, _ := DispatchAuthentication(r.item(id), at)
	if at.State == "dispatching" {
		key = at.APIKeyName
	}
	c := stuckCause{since: since, text: sentence(text), next: "engine setup --host " + host, start: startRefused, ways: []string{RefusedWay(host, harness, key)}}
	if at.State != "dispatching" || at.Refusals == 0 || at.RefusalCause == refusedForSetup {
		c.shared = c.ways[0]
	}
	return c
}

// failures are the failed tasks, which only the operator starts again.
func (r *stuckRead) failures() {
	for _, it := range r.tx.tasksIn("failed") {
		r.items[it.ID] = it
		if !r.open(it.ID) {
			continue
		}
		at, _ := r.tx.Attempt(it.Attempt)
		since, text := at.Ended, "The task failed after its session died too often."
		if at.Reason != EndFailed {
			u, _ := r.tx.LatestUpdate(it.ID, "state")
			since, text = u.At, "Its session gave the task up as failed."
		}
		r.add(it.ID, StuckFailed, since, text, fmt.Sprintf("engine task state %s --version %d --state todo", it.ID, it.Version))
	}
}

// started reports whether item id has an execution that runs, so that nothing
// keeps it from starting, though its records may say so until the pass ends. A
// failed task set back to do waits to start, though its execution, which no
// pass ends, still says that it runs.
func (r *stuckRead) started(id string) bool {
	at, _ := r.tx.Attempt(r.item(id).Attempt)
	return at.State == "running" && r.item(id).State != "todo"
}

// causes are the standing causes the coordinator found. A session's ends with
// its execution, before the next pass, and a task's with the task, but for a
// Landed one. A delivered plan's are of its cleanup.
func (r *stuckRead) causes() {
	for _, c := range r.tx.allCauses() {
		if c.Ended {
			r.ended[c.Item+"/"+c.Reason] = true
			continue
		}
		if !r.runs(c.Item) || !c.Landed && Closed(r.item(c.Item).State) && r.item(c.Item).Kind == "task" ||
			c.Reason == StuckBlocked && len(c.Ways) > 0 && r.started(c.Item) || c.After > 0 && cmp.Or(c.Seen, r.now).Sub(c.Since) < c.After {
			continue
		}
		if c.Attempt != "" {
			if at, ok := r.tx.Attempt(c.Attempt); !ok || r.item(c.Item).Attempt != c.Attempt || at.State == "ended" {
				continue
			}
		}
		found := stuckCause{since: c.Since, text: c.Text, next: c.Next, shared: c.Shared, fleet: c.Shared != "", ways: c.Ways, repaired: c.Repaired}
		if gaveUp, ok := r.gaveUp[c.Item+"/"+c.Reason]; c.Handled && !ok {
			continue
		} else if c.Handled && gaveUp.After(c.Since) {
			found.since = gaveUp
		}
		if len(c.Ways) > 0 {
			found.start, found.shared = startHeld, strings.Join(c.Ways, "+")
		}
		r.addCause(c.Item, c.Reason, found)
	}
}

// handsRaised are the tasks left at needs-human with no question open: the
// session waits on the operator and nothing asks them.
func (r *stuckRead) handsRaised() {
	for _, it := range r.tx.tasksIn("needs-human") {
		r.items[it.ID] = it
		if !r.open(it.ID) || r.handled[it.ID] || OwnQuestion(r.tx, it.ID) > 0 {
			continue
		}
		since := time.Time{}
		for _, kind := range []string{"state", "resolved", "decision", KindPaneAnswer} {
			if u, ok := r.tx.LatestUpdate(it.ID, kind); ok && u.At.After(since) {
				since = u.At
			}
		}
		if !since.IsZero() && r.now.Sub(since) >= StallWait {
			r.add(it.ID, StuckWaiting, since, "It is at needs-human with no question open, so nothing says what it needs.", "engine attach "+it.ID)
		}
	}
}

// heldByEngine are the held tasks the operator did not hold themselves.
func (t *Tx) heldByEngine() []Item {
	return fetchAll[Item](t, "SELECT data FROM items WHERE state='todo' AND json_extract(data, '$.held_by') IN ('"+HeldByRecovery+"','"+HeldBySession+"')"+byNumber)
}

func (t *Tx) tasksIn(state string) []Item {
	return fetchAll[Item](t, "SELECT data FROM items WHERE state=? AND kind='task'"+byNumber, state)
}

// failedPlanner is an approved plan whose planner failed, and when.
type failedPlanner struct {
	Plan  Item      `json:"plan"`
	Ended time.Time `json:"ended"`
}

// failedPlanners are the approved plans not coordinated whose current
// attempt, their planner's, ended failed. The + keeps SQLite off the index of
// coordination, whose other side is nearly every item.
func (t *Tx) failedPlanners() []failedPlanner {
	return fetchAll[failedPlanner](t, "SELECT json_object('plan', json(i.data), 'ended', json_extract(a.data, '$.ended')) FROM items i CROSS JOIN attempts a ON a.id=i.attempt"+
		" WHERE i.state='approved' AND i.kind='plan' AND +i.coordinating=0 AND json_extract(a.data, '$.reason')='"+EndFailed+"'"+byNumberOf("i.id"))
}

func (t *Tx) hostNames() []string {
	return slices.Sorted(maps.Keys(t.HostRecords()))
}

// sentence is text with a full stop at its end.
func sentence(text string) string {
	text = strings.TrimSpace(text)
	if text == "" || strings.ContainsAny(text[len(text)-1:], ".!?") || strings.HasSuffix(text, "…") {
		return text
	}
	return strings.TrimSuffix(text, ":") + "."
}

func capitalized(text string) string {
	if text == "" {
		return ""
	}
	return strings.ToUpper(text[:1]) + text[1:]
}
