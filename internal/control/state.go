package control

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"
)

func (s Service) transition(tx *Tx, a Actor, r Request) (Response, error) {
	item, ok := tx.Item(r.ID)
	if !ok {
		return Response{}, problem(404, "unknown item")
	}
	unversioned := r.Version == 0 && r.Op != "state"
	if r.Version != item.Version && !unversioned {
		return Response{}, problem(409, "version is %d", item.Version)
	}
	if item.Kind == "repo" {
		return Response{}, problem(400, "repository has no workflow state")
	}
	if item.Kind != "plan" && r.Op != "state" {
		return Response{}, problem(400, "only a plan is approved, run or stopped")
	}
	if err := noIdea(tx, item, r.Op); err != nil {
		return Response{}, err
	}
	why := ""
	switch r.Op {
	case "approve":
		if a.Role == "worker" {
			return s.approveQuoted(tx, a, executionOwner(tx, a), item, r)
		}
		if err := approvePlan(a, &item); err != nil {
			return Response{}, err
		}
	case "run", "stop":
		var err error
		if why, err = s.intent(tx, a, &item, r); err != nil {
			return Response{}, err
		}
	case "state":
		if err := moveState(tx, a, &item, r, s.now()); err != nil {
			return Response{}, err
		}
	}
	item.Version++
	tx.PutItem(item)
	state := item.State
	if len(item.After) > 0 {
		state += " (waiting on " + strings.Join(item.After, ", ") + ")"
	}
	tx.AppendUpdate(a, r, r.Op, because(fmt.Sprintf("%s (version %d)", state, item.Version), why), s.now())
	if retries(r) {
		s.tellDirected(tx, a, Root(tx, item), Parts{Lead: "retried " + item.ID + " of " + item.Plan, Next: "engine task stop " + item.ID})
	}
	if r.Op == "state" && item.State == "done" {
		s.planEnded(tx, item)
	}
	return Response{Item: &item}, nil
}

// moveState moves item to the state r gives, and its PR.
func moveState(tx *Tx, a Actor, item *Item, r Request, now time.Time) error {
	switch {
	case a.Role == "worker" && item.State == "failed" && retries(r):
		if err := retryable(tx, a, *item, r); err != nil {
			return err
		}
	case a.Role == "worker" && item.ID != executionOwner(tx, a).ID:
		return problem(403, "cannot change another execution's state")
	}
	if err := stateChange(tx, a, *item, r.State); err != nil {
		return err
	}
	if r.State != "in-review" && r.State != "needs-human" {
		withdraw(tx, a, *item, "the task moved to "+r.State, now)
	}
	finalState(tx, a, *item, r.State, now)
	if item.Kind == "plan" && r.State == "done" && EffectiveDelivery(*item) == DeliveryPlan {
		item.NoChange = &NoChange{At: now}
	}
	item.State = r.State
	if r.Item.PR != "" {
		item.PR = r.Item.PR
	}
	return nil
}

// approvePlan is the operator's own approval of plan.
func approvePlan(a Actor, plan *Item) error {
	if err := operator(a); err != nil {
		return err
	}
	if plan.State != "prepare" {
		return problem(409, "only a prepared plan can be approved")
	}
	markApproved(plan)
	return nil
}

// Both forms of operator approval promote an idea whose initiative is
// temporarily deleted. Restoring it must not hide a running plan.
func markApproved(plan *Item) {
	plan.State, plan.ApprovedVersion, plan.SessionStop = "approved", plan.Version, nil
	plan.Initiative = plan.Initiative.plan()
}

// intent is the operator's run or stop of a plan (coordinate), or a session's
// (sessionIntent), and the reason a stop gives, when it gives one.
func (s Service) intent(tx *Tx, a Actor, item *Item, r Request) (why string, err error) {
	if a.Role == "worker" {
		return s.sessionIntent(tx, a, item, r)
	}
	if err = operator(a); err != nil {
		return "", err
	}
	if r.Op == "stop" {
		if why, err = stopWhy(r); err != nil {
			return "", err
		}
	}
	return why, s.coordinate(tx, item, r.Op, r.Item.After)
}

// coordinate records a plan's run or stop intent; a stop records when
// coordination stopped. A run with after makes the plan wait on those
// plans and tasks instead (setAfter); any other run or stop ends a wait.
func (s Service) coordinate(tx *Tx, item *Item, op string, after []string) error {
	if item.State == StateCancelled || item.Dropped != nil {
		return problem(409, "%s is dropped, or about to be", item.ID)
	}
	if op == "run" && (!approved(tx, *item) || item.State == "done") {
		return problem(409, "plan requires approval before coordination")
	}
	if len(after) > 0 {
		if op != "run" {
			return problem(400, "only run takes --after")
		}
		item.SessionStop, item.SessionAfter = nil, nil
		return setAfter(tx, item, after)
	}
	if op == "stop" && item.Coordinating {
		item.StoppedAt = s.now()
	}
	if !item.Coordinating || op == "stop" {
		// What an earlier run found no longer says anything of this one.
		tx.dropCauses(item.ID)
	}
	item.Coordinating, item.SessionStop = op == "run", nil
	item.After, item.SessionAfter, item.AfterNotice, item.AfterSince = nil, nil, "", time.Time{}
	return nil
}

// approved reports whether item's plan, or the plan item itself, is approved.
func approved(tx *Tx, item Item) bool {
	plan := Root(tx, item)
	return plan.ApprovedVersion > 0 && plan.State != "prepare"
}

// Root is the plan that approves and coordinates item: a task's plan, or a
// plan itself. An initiative or an assignment, which no one approves or runs,
// has none.
func Root(tx *Tx, item Item) Item {
	switch item.Kind {
	case "task":
		return tx.item(item.Plan)
	case KindInitiative, KindAssignment:
		return Item{}
	}
	return item
}

func stateChange(tx *Tx, a Actor, item Item, want string) error {
	if item.Kind == "task" && (want == "running" || want == "in-review") && !active(tx, item) {
		return problem(409, "running state requires a current execution")
	}
	allowed := map[string][]string{
		"approved":    {"planned"},
		"planned":     {"done"},
		"todo":        {"running", "failed"},
		"running":     {"in-review", "needs-human", "failed", "done"},
		"in-review":   {"running", "needs-human", "failed", "done"},
		"needs-human": {"running", "in-review", "failed"},
		"failed":      {"todo"},
	}
	if !slices.Contains(allowed[item.State], want) {
		return problem(409, "cannot move %s to %s", StateWord(item.State), want)
	}
	if item.State == "failed" && a.Role == "coordinator" {
		return problem(403, "only the operator or a session retries a failed task")
	}
	if item.State == "needs-human" && a.Role != "operator" && a.Role != "coordinator" {
		return problem(403, "operator must resolve the hard stop")
	}
	if want != "failed" && OwnQuestion(tx, item.ID) > 0 {
		return problem(409, "operator question is unresolved")
	}
	if want == "planned" {
		if err := requireAcceptance(tx, item); err != nil {
			return err
		}
	}
	if want == "done" && item.Kind == "task" && a.Role == "worker" {
		return problem(409, "a session does not call its task done: request its merge or integration, or, with no change to land, run engine task finish %s", item.ID)
	}
	if ends := item.Kind == "plan" && a.Role == "coordinator" && EndsUnchanged(item, tx.ItemsOfPlan(item.ID)); want == "done" && !ends && EffectiveDelivery(Root(tx, item)) == DeliveryPlan {
		return problem(409, "%s is in plan delivery: only its integration completes a task, and only its verified delivery the plan, or the operator's override", Root(tx, item).ID)
	}
	if want == "done" && item.Kind == "plan" && (item.Dropped != nil || !tasksDone(tx.ItemsOfPlan(item.ID))) {
		return problem(409, "plan has unfinished tasks, no finished one, or a drop to apply")
	}
	return nil
}

func (s Service) reserve(tx *Tx, a Actor, r Request) (Response, error) {
	if a.Role != "coordinator" && a.Role != "operator" {
		return Response{}, problem(403, "only coordinator or operator can dispatch")
	}
	item, ok := tx.Item(r.ID)
	if !ok || item.Kind == "repo" {
		return Response{}, problem(404, "unknown task or plan")
	}
	if a.Role == "coordinator" && r.Version != item.Version {
		return Response{}, problem(409, "card changed since placement; version is %d", item.Version)
	}
	if a.Role == "coordinator" && r.PlanVersion != 0 && Root(tx, item).Version != r.PlanVersion {
		return Response{}, problem(409, "plan changed since placement")
	}
	if OwnQuestion(tx, item.ID) > 0 || NewStartHold(tx, item.ID) > 0 {
		return Response{}, problem(409, "operator question is unresolved")
	}
	if item.Held {
		return Response{}, problem(409, "task is held; resume it first")
	}
	if item.Dropped != nil || Root(tx, item).Dropped != nil {
		return Response{}, problem(409, "%s is dropped, or about to be", item.ID)
	}
	if !approved(tx, item) {
		return Response{}, problem(409, "item is not approved")
	}
	if a.Role == "coordinator" && !dispatchIntent(tx, item) {
		return Response{}, problem(409, "coordination was stopped")
	}
	if active(tx, item) {
		return Response{}, problem(409, "item already has an active execution")
	}
	if Closed(item.State) || item.State == "failed" || item.State == "needs-human" && !Vanished(tx, item) {
		return Response{}, problem(409, "item is not dispatchable")
	}
	for _, id := range item.Depends {
		if !satisfied(tx, item.Plan, tx.item(id)) {
			return Response{}, problem(409, "blocked by %s", id)
		}
	}
	if r.Body == "" || r.State == "" {
		return Response{}, problem(400, "dispatch requires host and harness")
	}
	return s.reserveAttempt(tx, a, r, item)
}

func (s Service) reserveAttempt(tx *Tx, a Actor, r Request, item Item) (Response, error) {
	if item.PlanMove != nil {
		return Response{}, problem(409, "a plan move is pending")
	}
	key, pinned := DispatchAuthentication(item, tx.attempt(item.Attempt))
	if err := cmp.Or(s.dispatchTarget(tx, item, r.Body, r.State, key), s.assistTook(tx, r)); err != nil {
		return Response{}, err
	}
	if key != "" && pinned != r.State {
		return Response{}, problem(409, "api key %q is pinned to harness %q, not %q", key, pinned, r.State)
	}
	id := tx.NextID("a")
	repo := tx.item(item.Repo)
	_, name, _ := cutSlug(repo.Slug)
	at := Attempt{ID: id, Item: item.ID, Host: r.Body, Harness: r.State, APIKeyName: key, RunID: fmt.Sprintf("%s-%d-%s", name, Number(item.ID), id), State: "dispatching", Started: s.now()}
	if r.Lender != "" {
		if a.Role != "coordinator" || item.Kind != "task" {
			return Response{}, problem(403, "only the coordinator lends to executors")
		}
		if err := tx.lend(&at, r.Lender, s.now()); err != nil {
			return Response{}, err
		}
	}
	secret := Secret()
	tx.PutCredential(digest([]byte(secret)), Actor{Name: id, Role: "worker", Attempt: id})
	tx.PutAttempt(at)
	archiveDue(tx, item, at)
	item.Attempt = id
	item.Version++
	// A resume of a task in the merge queue stays in-review, keeping its
	// place and its turn's bound; any other task starts running.
	if _, queued := tx.QueueEntry(item.ID); item.Kind == "task" && (!queued || item.State != "in-review") {
		item.State = "running"
	}
	tx.PutItem(item)
	tx.AppendUpdate(a, r, "dispatch", dispatchText(at, r.Rule), s.now())
	return Response{Item: &item, Attempt: &at, Credential: secret}, nil
}

// DispatchAuthentication returns the selector and harness for a new dispatch.
// After a keyed attempt has been recorded, recovery keeps its billing route
// and harness even when the task's card was edited.
func DispatchAuthentication(item Item, at Attempt) (key, harness string) {
	if at.APIKeyName != "" && (at.Window != "" || at.Reason != "") {
		return at.APIKeyName, at.Harness
	}
	return item.APIKeyName, item.Harness
}

// NewStartHold is the open plan question that holds task id from starting,
// or 0. A task with an earlier attempt is a recovery, not a new start, and
// is never held by it.
func NewStartHold(tx *Tx, id string) int {
	if len(tx.AttemptsFor(id)) > 0 {
		return 0
	}
	return PlanQuestion(tx, id)
}

func cutSlug(s string) (string, string, bool) {
	for i, c := range s {
		if c == '/' {
			return s[:i], s[i+1:], true
		}
	}
	return "", s, false
}

// SetAttempt records a host observation. Unknown dispatch outcomes stay reserved.
func (s Service) SetAttempt(id, state, window string) error {
	return s.setAttempt(id, state, window, "", "")
}

// setAttempt is SetAttempt, also recording the run's pane key and branch when given.
func (s Service) setAttempt(id, state, window, paneKey, branch string) error {
	return s.write(func(tx *Tx) error {
		at, ok := tx.Attempt(id)
		if !ok {
			return problem(404, "unknown execution")
		}
		if at.State == "ended" {
			if state == "ended" {
				return nil
			}
			return problem(409, "execution has ended")
		}
		if state == "ended" && assignmentRef.MatchString(at.Item) {
			return problem(409, "%s ends with its assignment, %s, not alone", id, at.Item)
		}
		if !slices.Contains([]string{"dispatching", "running", "ended"}, state) {
			return problem(400, "invalid execution state")
		}
		at.State, at.ReplayWait = state, ""
		if window != "" {
			at.Window = window
		}
		if paneKey != "" {
			at.PaneKey = paneKey
		}
		if branch != "" {
			at.Branch = branch
		}
		if state == "ended" {
			at.Ended = s.now()
		}
		tx.PutAttempt(at)
		tx.AppendUpdate(Actor{Name: "coordinator", Role: "coordinator"}, Request{ID: at.Item}, "execution", id+": "+state, s.now())
		return nil
	})
}

func dispatchIntent(tx *Tx, item Item) bool {
	return Root(tx, item).Coordinating
}

// CheckDispatch rechecks durable intent before a reserved dispatch reaches a
// host, marks the attempt Launching (and Unresolved if it already was), and
// returns the item's version, which a
// refusal of the launch (Service.Refused) is recorded against. A refused
// dispatch the operator stopped or moved (Attempt.Ending) is ended instead,
// and reported as a 409, so it is never launched again.
func (s Service) CheckDispatch(id, attempt string) (int, error) {
	out, err := s.CheckLaunch(id, attempt)
	return out.Version, err
}

// LaunchCheck is what a launch goes on with: the item's version, its
// repository's instructions, and the initiative whose page the task is to
// write into its PR (pageDue).
type LaunchCheck struct {
	Version            int
	Instructions, Page string
}

// CheckLaunch also reads the rest of LaunchCheck in the transaction that marks
// the task launching. A placement snapshot may predate a repository edit, or
// the start of the plan's other tasks.
func (s Service) CheckLaunch(id, attempt string) (LaunchCheck, error) {
	var out LaunchCheck
	ending := ""
	err := s.write(func(tx *Tx) error {
		item, ok := tx.Item(id)
		at := tx.attempt(attempt)
		if !ok || item.Attempt != attempt || at.State != "dispatching" {
			return problem(409, "dispatch is no longer current")
		}
		if at.Ending != "" {
			ending = at.DirectedBy() + " " + at.Ending
			s.endRefusedDispatch(tx, item, at)
			return nil
		}
		if !dispatchIntent(tx, item) {
			return problem(409, "coordination was stopped")
		}
		if OwnQuestion(tx, item.ID) > 0 {
			return problem(409, "operator question is unresolved")
		}
		if err := s.checkLoanLaunch(tx, item, at); err != nil {
			return err
		}
		if item.Kind == "task" {
			if text := tx.item(item.Repo).Instructions; text != nil {
				out.Instructions = *text
			}
			out.Page = pageDue(tx, item)
		}
		at.Unresolved = at.Unresolved || at.Launching
		at.Launching, at.ReplayWait = true, ""
		tx.PutAttempt(at)
		out.Version = item.Version
		return nil
	})
	if err == nil && ending != "" {
		return LaunchCheck{}, problem(409, "%s the task: its refused dispatch ended", ending)
	}
	return out, err
}

// endAttempt is the operator's attempt reconcile, after the host read
// confirmed the session gone (Service.Reconcile).
func (s Service) endAttempt(tx *Tx, a Actor, r Request) (Response, error) {
	at, ok := tx.Attempt(r.ID)
	if !ok {
		return Response{}, problem(404, "unknown execution")
	}
	switch at.State {
	case "ended":
	case "dispatching":
		at = s.endUnlaunched(tx, a, at, r.Body)
	default:
		at = s.endDead(tx, a, at, r.Body)
	}
	return Response{Attempt: &at}, nil
}
