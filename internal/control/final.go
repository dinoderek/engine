package control

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// A repository's finalisation turn: the one acceptance task of a plan in
// plan delivery that may validate and deliver its plan's final PR. While a
// task holds it, only that host's other merges wait.

// The updates of a finalisation turn, each on the task it concerns. A
// worker writes the request and extensions; a grant and a release wake the
// task's executor.
const (
	KindFinalAsk      = "final-turn-request"
	KindFinalTurn     = "final-turn"
	KindFinalExtended = "final-extended"
	KindFinalReleased = "final-released"
)

// FinalTurnWait is a granted turn's first window. Each extension adds
// TurnWait, at most MaxTurnExtensions times, as a merge turn's does.
const FinalTurnWait = 2 * time.Hour

// Finalisation stores the first holder, other hosts' holders and waiters
// in request order. A FinalByHost partition has at most one holder and
// carries its key in host even while vacant.
type Finalisation struct {
	host    string
	Others  []FinalTurn `json:"others,omitempty"`
	Holder  *FinalTurn  `json:"holder,omitempty"`
	Waiting []FinalTurn `json:"waiting,omitempty"`
}

// FinalTurn is one acceptance task's request for its repository's turn,
// waiting or granted.
type FinalTurn struct {
	Kept bool   `json:"kept,omitempty"`
	Host string `json:"host,omitempty"`
	Task string `json:"task"`
	Plan string `json:"plan"`
	// Attempt is the execution that asked: the turn is its alone.
	Attempt string `json:"attempt"`
	// Asked is the request's update, which every later update answers.
	Asked int `json:"asked"`
	// Granted and Deadline bound a held turn; Extensions counts its grants.
	Granted    time.Time `json:"granted,omitzero"`
	Deadline   time.Time `json:"deadline,omitzero"`
	Extensions int       `json:"extensions,omitempty"`
	// Request is the final request standing on the turn (finalRequest),
	// or 0.
	Request int `json:"request,omitempty"`
}

// Final is repo's finalisation turn, empty when it has none.
func Final(repo Item) Finalisation {
	if repo.Final == nil {
		return Finalisation{}
	}
	return *repo.Final
}

// acceptanceOf is the task a's own execution runs, when it is the
// acceptance task of a plan in plan delivery, with its plan.
func acceptanceOf(tx *Tx, a Actor, id, what string) (Item, Item, error) {
	item, ok := tx.Item(id)
	if a.Role != "worker" || !ok || item.Kind != "task" || item.Attempt != a.Attempt {
		return Item{}, Item{}, problem(403, "only the task's execution can %s", what)
	}
	plan := Root(tx, item)
	if EffectiveDelivery(plan) != DeliveryPlan {
		return Item{}, Item{}, problem(409, "%s is in task delivery: it has no finalisation turn", plan.ID)
	}
	acceptance, err := planAcceptance(tx, plan)
	if err != nil || acceptance != item.ID {
		return Item{}, Item{}, problem(409, "only %s's acceptance task can %s", plan.ID, what)
	}
	return item, plan, nil
}

// turnReady refuses the turn to item, its plan's acceptance task, unless it
// is active, every other task of its plan is integrated, and nothing holds
// it or its plan.
func turnReady(tx *Tx, item, plan Item) error {
	switch {
	case item.State != "running" && item.State != "in-review":
		return problem(409, "the finalisation turn needs the task running or in-review, not %s", item.State)
	case !active(tx, item):
		return problem(409, "the finalisation turn needs a current execution")
	case OwnQuestion(tx, plan.ID) > 0:
		// A question on the task holds it in needs-human, refused above.
		return problem(409, "operator question on %s is unresolved", plan.ID)
	case plan.State != "planned" || !plan.Coordinating:
		return problem(409, "%s is not planned and running", plan.ID)
	case plan.Integration == nil || plan.Integration.Tip == "" || plan.Integration.Missing:
		return problem(409, "%s's integration branch has no recorded tip, or is missing", plan.ID)
	}
	return unfinished(tx, item, plan)
}

// unfinished refuses while a task of plan but item is open: neither dropped
// nor done, by its integration or by a merge before its plan changed mode.
func unfinished(tx *Tx, item, plan Item) error {
	for _, t := range tx.ItemsOfPlan(plan.ID) {
		if t.Kind == "task" && t.ID != item.ID && !Closed(t.State) {
			return problem(409, "%s is not integrated yet: it is %s", t.ID, StateWord(t.State))
		}
	}
	return nil
}

// finalTurn records an acceptance task's request for its repository's
// finalisation turn. It is granted at once when no task holds it, else when
// the tasks before it are done with it. A repeat by the same execution
// returns the turn or its place.
func (s Service) finalTurn(tx *Tx, a Actor, r Request) (Response, error) {
	item, plan, err := acceptanceOf(tx, a, r.ID, "request the finalisation turn")
	if err != nil {
		return Response{}, err
	}
	if err := turnReady(tx, item, plan); err != nil {
		return Response{}, err
	}
	repo := tx.item(item.Repo)
	repo = discardOldTurn(tx, repo, item, s.now())
	host := tx.attempt(a.Attempt).Host
	f := tx.FinalByHost(repo)[host]
	f.host = host
	mine := func(t FinalTurn) bool { return t.Task == item.ID && t.Attempt == a.Attempt }
	if f.Holder != nil && mine(*f.Holder) || slices.ContainsFunc(f.Waiting, mine) {
		return Response{Item: &repo}, nil
	}
	now := s.now()
	ask := tx.AppendUpdate(a, Request{ID: item.ID}, KindFinalAsk, "Requests "+repo.ID+"'s finalisation turn on "+host+". Other merges on this host wait while held.", now)
	f.Waiting = append(f.Waiting, FinalTurn{Host: host, Task: item.ID, Plan: plan.ID, Attempt: a.Attempt, Asked: ask.ID})
	repo = putFinal(tx, repo, f)
	repo = grantNext(tx, repo, host, now)
	out := Response{Item: &repo, Updates: []Update{ask}}
	if u, ok := tx.LatestUpdate(item.ID, KindFinalTurn); ok && u.ReplyTo == ask.ID {
		out.Updates = append(out.Updates, u)
	} else if h := tx.FinalByHost(repo)[host].Holder; h != nil {
		out.Updates[0].Body += fmt.Sprintf(" %s holds it until %s.", h.Task, h.Deadline.UTC().Format(time.RFC3339))
	}
	return out, nil
}

// grantNext grants repo's free turn to the first waiting task still ready
// for it. A waiter that is not is dropped, and told why.
func grantNext(tx *Tx, repo Item, host string, now time.Time) Item {
	f := tx.FinalByHost(repo)[host]
	if f.Holder != nil || len(f.Waiting) == 0 {
		return repo
	}
	for f.Holder == nil && len(f.Waiting) > 0 {
		next := f.Waiting[0]
		f.Waiting = f.Waiting[1:]
		item := tx.item(next.Task)
		err := turnReady(tx, item, Root(tx, item))
		if err == nil && item.Attempt != next.Attempt {
			err = problem(409, "its execution %s ended", next.Attempt)
		}
		if err != nil {
			tx.AppendUpdate(coordinatorActor, Request{ID: next.Task, ReplyTo: next.Asked}, KindFinalReleased,
				"Not granted "+repo.ID+"'s finalisation turn on "+host+": "+messageOf(err)+". Request it again once ready.", now)
			continue
		}
		next.Granted, next.Deadline = now, now.Add(FinalTurnWait)
		f.Holder = &next
		tx.AppendUpdate(coordinatorActor, Request{ID: next.Task, ReplyTo: next.Asked}, KindFinalTurn, fmt.Sprintf(
			"Granted %s's finalisation turn on %s until %s: only other merges on this host wait. Another host, an in-flight merge or an outside push can still land and leave your PR behind. Bring %s current with the default branch, validate its tip under the acceptance gate contract and request delivery with engine task merge-ready.",
			repo.ID, host, next.Deadline.UTC().Format(time.RFC3339), next.Plan), now)
	}
	return putFinal(tx, repo, f)
}

// messageOf is err's message without its status.
func messageOf(err error) string {
	var p *Problem
	if errors.As(err, &p) {
		return p.Message
	}
	return err.Error()
}

// releaseTurn ends the turn repo's holder holds, with one update on its
// task, written by a, saying why, and grants the next waiter. A final
// request standing on the turn leaves the merge queue with it.
func (f Finalisation) releaseTurn(tx *Tx, a Actor, repo Item, why string, now time.Time) (Item, Update) {
	h := f.Holder
	if h == nil {
		return repo, Update{}
	}
	f.Holder = nil
	repo = putFinal(tx, repo, f)
	text := fmt.Sprintf("Released %s's finalisation turn on %s: %s. Other merges on this host may resume unless another turn starts.", repo.ID, f.host, why)
	if dropFinalEntry(tx, h.Task, h.Request) {
		text += " Its final request left the merge queue."
	}
	u := tx.AppendUpdate(a, Request{ID: h.Task, ReplyTo: h.Asked}, KindFinalReleased, text, now)
	return grantNext(tx, repo, f.host, now), u
}

// finalEntry reports whether e, item's merge queue entry, is the final
// request standing on the turn item holds.
func finalEntry(tx *Tx, item Item, e QueueEntry) bool {
	_, standing := finalHeld(tx, item.ID, e.Request)
	return standing && e.Request != 0
}

// dropFinalEntry ends task's merge queue entry while it holds the final
// request request, and reports whether it did: the turn the request stood
// on, or the candidate it named, is gone.
func dropFinalEntry(tx *Tx, task string, request int) bool {
	e, ok := tx.QueueEntry(task)
	if request == 0 || !ok || e.Plan != "" || e.Request != request {
		return false
	}
	tx.DeleteQueueEntry(task)
	return true
}

// leaveFinal takes item out of its repository's turn, when it holds or
// waits for it: its execution stopped, moved or hit a hard stop (why). A
// waiter is told, with one update, as a holder is.
func leaveFinal(tx *Tx, a Actor, item Item, why string, now time.Time) {
	repo, ok := tx.Item(item.Repo)
	if !ok || repo.Final == nil {
		return
	}
	f := tx.turnOf(repo, item.ID)
	if f.Holder == nil && len(f.Waiting) == 0 {
		return
	}
	f.Waiting = slices.DeleteFunc(slices.Clone(f.Waiting), func(t FinalTurn) bool {
		if t.Task != item.ID {
			return false
		}
		tx.AppendUpdate(a, Request{ID: t.Task, ReplyTo: t.Asked}, KindFinalReleased,
			fmt.Sprintf("Left the wait for %s's finalisation turn on %s: %s. Request it again once ready.", repo.ID, f.host, why), now)
		return true
	})
	if f.Holder != nil && f.Holder.Task == item.ID {
		f.releaseTurn(tx, a, repo, why, now)
	} else {
		putFinal(tx, repo, f)
	}
}

// voidFinal withdraws the final request standing on item's turn, if any,
// with its merge queue entry, and reports whether there was one: the
// candidate it named is changing.
func voidFinal(tx *Tx, item Item) bool {
	repo := tx.item(item.Repo)
	f := tx.turnOf(repo, item.ID)
	if f.Holder == nil || f.Holder.Task != item.ID || f.Holder.Request == 0 {
		return false
	}
	h := *f.Holder
	dropFinalEntry(tx, item.ID, h.Request)
	h.Request = 0
	f.Holder = &h
	putFinal(tx, repo, f)
	return true
}

// extendFinal adds TurnWait to the turn the task's execution holds.
func (s Service) extendFinal(tx *Tx, a Actor, r Request) (Response, error) {
	item, _, err := acceptanceOf(tx, a, r.ID, "extend its finalisation turn")
	if err != nil {
		return Response{}, err
	}
	why := strings.TrimSpace(r.Body)
	if why == "" {
		return Response{}, problem(400, "give the reason for extending the finalisation turn with --body")
	}
	repo := tx.item(item.Repo)
	f := tx.turnOf(repo, item.ID)
	now := s.now()
	switch h := f.Holder; {
	case h == nil || h.Task != item.ID || h.Attempt != a.Attempt:
		return Response{}, problem(409, "%s does not hold %s's finalisation turn", item.ID, repo.ID)
	case !now.Before(h.Deadline):
		return Response{}, problem(409, "the finalisation turn has expired")
	case h.Extensions >= MaxTurnExtensions:
		return Response{}, problem(409, "finalisation turn extension limit reached")
	}
	h := *f.Holder
	h.Extensions++
	h.Deadline = h.Deadline.Add(TurnWait)
	f.Holder = &h
	repo = putFinal(tx, repo, f)
	u := tx.AppendUpdate(a, Request{ID: item.ID, ReplyTo: h.Asked}, KindFinalExtended, fmt.Sprintf(
		"Finalisation turn extended until %s (%d/%d) on %s. Only other merges there wait. %s", h.Deadline.UTC().Format(time.RFC3339), h.Extensions, MaxTurnExtensions, f.host, why), now)
	return Response{Item: &repo, Updates: []Update{u}}, nil
}

// releaseFinal is the task's own release of its turn, or of its place, with
// the outcome: a red final gate, say, whose evidence its one update keeps.
// The task returns to running, to repair.
func (s Service) releaseFinal(tx *Tx, a Actor, r Request) (Response, error) {
	item, _, err := acceptanceOf(tx, a, r.ID, "release its finalisation turn")
	if err != nil {
		return Response{}, err
	}
	outcome := strings.TrimSpace(r.Body)
	if outcome == "" {
		return Response{}, problem(400, "give the outcome with --body")
	}
	var ev *Evidence
	if r.Evidence != nil {
		e, err := attested(*r.Evidence)
		if err != nil {
			return Response{}, err
		}
		ev = &e
	}
	repo := tx.item(item.Repo)
	f := tx.turnOf(repo, item.ID)
	mine := func(t FinalTurn) bool { return t.Task == item.ID && t.Attempt == a.Attempt }
	now := s.now()
	var u Update
	switch i := slices.IndexFunc(f.Waiting, mine); {
	case f.Holder != nil && mine(*f.Holder):
		_, u = f.releaseTurn(tx, a, repo, "its task released it: "+outcome, now)
	case i >= 0:
		u = tx.AppendUpdate(a, Request{ID: item.ID, ReplyTo: f.Waiting[i].Asked}, KindFinalReleased,
			fmt.Sprintf("Left the wait for %s's finalisation turn on %s: %s.", repo.ID, f.host, outcome), now)
		f.Waiting = slices.Delete(slices.Clone(f.Waiting), i, i+1)
		putFinal(tx, repo, f)
	default:
		return Response{}, problem(409, "%s neither holds nor waits for %s's finalisation turn", item.ID, repo.ID)
	}
	u.Evidence = ev
	tx.PutUpdate(u)
	repair(tx, a, &item, now)
	return Response{Item: &item, Updates: []Update{u}}, nil
}

// repair returns an in-review acceptance task to running, to repair what
// failed.
func repair(tx *Tx, a Actor, item *Item, now time.Time) {
	if item.State == "in-review" {
		withdraw(tx, a, *item, "the task returned to running, to repair", now)
		item.State = "running"
		item.Version++
		tx.PutItem(*item)
	}
}

// attested is a worker's evidence of a gate, failed runs allowed, as the
// server stores it.
func attested(in Evidence) (Evidence, error) {
	ev := in
	ev.Source, ev.Text, ev.Form, ev.PriorTree = EvidenceWorker, strings.TrimSpace(ev.Text), "", ""
	switch {
	case ev.RefreshBase != "":
		return ev, problem(400, "refresh-base is only for an integration request")
	case !headRe.MatchString(ev.Head):
		return ev, problem(400, "the evidence's head must be a full 40-character commit")
	case len(ev.Runs) == 0 || ev.Started.IsZero() || ev.Ended.Before(ev.Started):
		return ev, problem(400, "the evidence needs the gate commands it ran and the gate's start and end")
	}
	for _, run := range ev.Runs {
		if strings.TrimSpace(run.Command) == "" || run.Result != RunPassed && run.Result != RunFailed {
			return ev, problem(400, "each gate run needs its command and a result of %s or %s", RunPassed, RunFailed)
		}
	}
	return ev, nil
}

// KeepTurn reports, on the sweep's transaction, whether a held turn whose
// deadline passed is kept for recovery to handle instead of released.
type KeepTurn func(tx *Tx, h FinalTurn) bool

// SweepFinalTurns releases each repository's turn whose holder's execution
// ended, whose plan stopped, or whose deadline passed unless keep keeps it,
// and grants each free turn to the next task waiting. The coordinator runs
// it every pass. A nil keep keeps none.
func (s Service) SweepFinalTurns(keep KeepTurn) error {
	return s.write(func(tx *Tx) error {
		now := s.now()
		for _, repo := range tx.ItemsByKindUnder("repo", "") {
			if repo.Final == nil {
				continue
			}
			sweepRepo(tx, repo, now, keep)
		}
		return nil
	})
}

// lapsed is why h no longer holds its turn, or empty, and whether only its
// deadline passed.
func lapsed(tx *Tx, h FinalTurn, now time.Time) (string, bool) {
	item := tx.item(h.Task)
	at := tx.attempt(h.Attempt)
	switch {
	case item.Attempt != h.Attempt || at.State == "ended":
		return "its execution " + h.Attempt + " ended", false
	case !Root(tx, item).Coordinating:
		return "its plan " + h.Plan + " was stopped", false
	case !now.Before(h.Deadline):
		return "its deadline " + h.Deadline.UTC().Format(time.RFC3339) + " passed", true
	}
	return "", false
}

// finalState keeps item's turn true to its state change to want: a hard
// stop or a failure gives the turn up, and rework (running) withdraws the
// final request standing on it, keeping the turn.
func finalState(tx *Tx, a Actor, item Item, want string, now time.Time) {
	switch want {
	case "needs-human":
		leaveFinal(tx, a, item, "its task hit a hard stop", now)
	case "failed":
		leaveFinal(tx, a, item, "its task failed", now)
	case "running":
		voidFinal(tx, item)
	}
}
