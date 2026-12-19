package control

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sort"
	"strings"
	"time"
)

// Service applies commands within one database transaction.
type Service struct {
	CheckWork func(Attempt) BranchStatus
	BranchTip func(Item, string) string
	Store     *Store
	Now       func() time.Time
	// Reconcile verifies the host before an operator ends an execution.
	Reconcile func(string) error
	// Observe reads an attempt's cached host observation; nil reports unknown.
	Observe func(attempt string) Observation
	// Hosts reads the coordinator's latest pass over the hosts; nil reports none.
	Hosts func() HostStatus
	// RecoveryPolicy reads the policy the coordinator holds; nil reports none.
	RecoveryPolicy func() RecoveryPolicyStatus
	// CheckAPIKey checks a task's selection of a named API key for its
	// harness against the fleet config; nil refuses every selection. A
	// *Problem it returns keeps its status; any other error is a 400.
	CheckAPIKey func(name, harness string) error
	// CheckAPIKeyHost validates the current declaration before a keyed move.
	CheckAPIKeyHost func(name, harness, host string) error
	// PlacementWait is the latest placement reason for a keyed task.
	PlacementWait func(Item) string
}

// write runs fn in the store's one writing transaction.
func (s Service) write(fn func(*Tx) error) error {
	return s.Store.Write(context.Background(), fn)
}

func (s Service) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

// readOps change no record: each runs on a view, beside the others.
var readOps = []string{"conversion-preview", "get", "list", "plan-view", "updates", "inbox", "attempts", "merge-queue", "session-view", "host-status", "recovery-status", "overview", "plan-detail", "reviews", "timeline", "review-metrics", "review-export", "timeline-export", "archive-list", "archive-get"}

// Execute deduplicates successful writes by actor and caller-supplied request key.
func (s Service) Execute(a Actor, r Request) (Response, error) {
	if a.Role == "operator" && (r.Op == "conversion-preview" || r.Op == "delivery") {
		s.checkConversion(r)
	}
	checked := "" // the attempt's state the host check confirmed
	if r.Op == "attempt-reconcile" {
		var err error
		if checked, err = s.checkReconcile(a, r); err != nil {
			return Response{}, err
		}
	}
	var out Response
	write := !slices.Contains(readOps, r.Op)
	run := s.Store.Write
	if !write {
		run = s.Store.Read
	}
	err := run(context.Background(), func(tx *Tx) error {
		var err error
		out, err = s.executeIn(tx, a, r, checked)
		return err
	})
	if sup, ok := errors.AsType[*supersession](err); ok {
		return Response{}, s.supersede(sup)
	}
	return out, err
}

// Writes sweep expired receipts, then replay or store a receipt.
func (s Service) executeIn(tx *Tx, a Actor, r Request, checked string) (Response, error) {
	write := !slices.Contains(readOps, r.Op)
	if err := authorizeExecution(tx, a); err != nil {
		return Response{}, err
	}
	if r.Op == "attempt-reconcile" {
		if err := stillChecked(tx, r.ID, checked); err != nil {
			return Response{}, err
		}
	}
	if write && (r.Key == "" || len(r.Key) > 200) {
		return Response{}, problem(400, "a request key of 1–200 characters is required")
	}
	if write {
		s.sweepReceipts(tx)
	}
	key := fingerprint([]string{a.Name, a.Attempt, r.Key})
	hash := fingerprint(digested(r))
	if prev, ok := tx.Receipt(key); write && ok {
		if prev.Digest != hash {
			return Response{}, problem(409, "request key was already used for a different command")
		}
		return prev.Response, nil
	}
	out, err := s.apply(tx, a, r)
	if err != nil {
		return Response{}, err
	}
	if write {
		tx.PutReceipt(key, receipt{Digest: hash, Response: out}, s.now())
	}
	return out, nil
}

// checkReconcile runs the operator's attempt reconcile's host check and
// returns the attempt's state as it stood before the check, which the check
// confirmed.
func (s Service) checkReconcile(a Actor, r Request) (string, error) {
	if err := operator(a); err != nil {
		return "", err
	}
	if s.Reconcile == nil || r.Body == "" {
		return "", &Problem{Status: 409, Reason: ReasonReconcileRefused, Message: "host reconciliation and evidence are required"}
	}
	var state string
	err := s.Store.Read(context.Background(), func(tx *Tx) error {
		at, _ := tx.Attempt(r.ID)
		state = at.State
		return nil
	})
	if err != nil {
		return "", err
	}
	return state, s.Reconcile(r.ID)
}

// stillChecked refuses a reconcile whose attempt moved on after its host
// check, such as a dispatch a coordinator pass launched meanwhile: the check
// never confirmed the state it is in now.
func stillChecked(tx *Tx, id, checked string) error {
	at, ok := tx.Attempt(id)
	if !ok || at.State == checked || at.State == "ended" {
		return nil
	}
	return &Problem{Status: 409, Reason: ReasonReconcileRefused,
		Message: "execution moved from " + checked + " to " + at.State + " while its host was checked; reconcile again"}
}

func authorizeExecution(tx *Tx, a Actor) error {
	if a.Role != "worker" {
		return nil
	}
	at, ok := tx.Attempt(a.Attempt)
	if item, _ := tx.Item(at.Item); !ok || at.State == "ended" || item.Attempt != at.ID {
		return problem(403, "execution credential is no longer active")
	}
	return nil
}

func (s Service) apply(tx *Tx, a Actor, r Request) (Response, error) {
	if err := messageFields(a, r); err != nil {
		return Response{}, err
	}
	if r.Move != nil && r.Op != "task-move" && r.Op != "host-move" {
		return Response{}, problem(400, "only task-move and host-move take a move")
	}
	if r.Evidence != nil && r.Op != "integrate-request" && r.Op != "merge-request" && r.Op != "final-release" {
		return Response{}, problem(400, "only integrate-request, merge-request and final-release take evidence")
	}
	if err := ruleField(r); err != nil {
		return Response{}, err
	}
	if err := deliveryFields(a, r); err != nil {
		return Response{}, err
	}
	if err := cmp.Or(incidentField(a, r), reviewFields(r), filterField(r)); err != nil {
		return Response{}, err
	}
	if r.Incident != nil {
		return s.incident(tx, r)
	}
	switch r.Op {
	case "conversion-preview":
		return s.preview(tx, a, r.ID)
	case "delivery":
		return s.setDelivery(tx, a, r)
	case "gates":
		return s.setGates(tx, a, r)
	case "plan-view":
		return planView(tx, a, r.ID)
	case "session-view":
		return s.sessionView(tx, a)
	case "overview":
		return s.overview(tx, a)
	case "plan-detail":
		return s.planDetail(tx, a, r.ID)
	case "host-status":
		return s.hostStatus(tx, a)
	case "review-submit", "review-dispose", "reviews":
		return s.reviews(tx, a, r)
	case "timeline":
		return s.readTimeline(tx, a, r.ID)
	case "archive-list", "archive-get":
		return s.readArchive(tx, a, r)
	case "review-metrics":
		return reviewMetrics(tx, a, r)
	case "review-export", "timeline-export":
		return s.exportRecords(tx, a, r)
	case "recovery-status":
		return s.recoveryStatus(tx, a)
	case "get", "list", "attempts":
		return s.readItems(tx, a, r)
	case "updates", "inbox", "say", "ask", "reply", "ack", "resolve":
		return s.messages(tx, a, r)
	case "ack-all":
		return s.ackAll(tx, a, r)
	case "create":
		return s.create(tx, a, r)
	case "priority":
		return s.prioritize(tx, a, r)
	case "edit":
		return s.edit(tx, a, r)
	case "complete-external":
		return s.completeExternal(tx, a, r)
	case "approve", "run", "stop", "state":
		return s.transition(tx, a, r)
	case "cancel":
		return s.cancel(tx, a, r)
	case "claim":
		return s.reserve(tx, a, r)
	case "attempt-reconcile":
		return s.endAttempt(tx, a, r)
	case "task-stop":
		return s.stopTask(tx, a, r)
	case "task-resume":
		return s.resumeTask(tx, a, r)
	case "task-move":
		return s.moveTask(tx, a, r)
	case "host-pause", "host-resume":
		return s.pauseHost(tx, a, r)
	case "host-move":
		return s.moveHost(tx, a, r)
	case "merge-extend":
		return s.extendMerge(tx, a, r)
	case "merge-request":
		return s.mergeRequest(tx, a, r)
	case "merge-queue":
		return mergeQueue(tx, a, r.ID)
	case "integrate-request":
		return s.integrateRequest(tx, a, r)
	case "final-turn":
		return s.finalTurn(tx, a, r)
	case "final-extend":
		return s.extendFinal(tx, a, r)
	case "final-release":
		return s.releaseFinal(tx, a, r)
	case "cleaned":
		return s.cleaned(tx, a, r)
	case "pane-input":
		return s.paneInput(tx, a, r)
	case "upgrade":
		return s.upgrade(tx, a, r)
	case "outage-report":
		return s.outageReport(tx, a, r)
	case "recovery-restart", "recovery-move", "recovery-hold", "recovery-pause", "recovery-unpause":
		return s.recoveryTransition(tx, a, r)
	default:
		return Response{}, problem(400, "unknown operation %q", r.Op)
	}
}

// get is one item, with its merge queue entry if it has one.
func get(tx *Tx, id string) (Response, error) {
	item, ok := tx.Item(id)
	if !ok {
		return Response{}, problem(404, "unknown item %s", id)
	}
	item = withDelivery(tx, []Item{withStatus(tx, item)})[0]
	out := Response{Item: &item}
	if e, queued := tx.QueueEntry(item.ID); queued {
		out.Queue = []QueueEntry{e}
	}
	return out, nil
}

func (s Service) readItems(tx *Tx, a Actor, r Request) (Response, error) {
	if r.ID != "" && !readable(tx, a, r.ID) {
		return Response{}, problem(403, "item is outside this execution's read scope")
	}
	if r.Op == "get" {
		out, err := get(tx, r.ID)
		if err == nil {
			s.describeKeyedTask(tx, out.Item)
		}
		return out, err
	}
	out := Response{}
	if r.Op == "attempts" {
		for _, at := range tx.AttemptsFor(r.ID) {
			if readable(tx, a, at.Item) {
				out.Attempts = append(out.Attempts, at)
			}
		}
		oldestFirst(out.Attempts)
		return out, nil
	}
	items := tx.ItemsByKindUnder(r.State, r.ID)
	if r.Waiting && r.ID == "" {
		items = append(items, tx.WaitingPlans()...)
	}
	for _, item := range items {
		if readable(tx, a, item.ID) {
			item = withStatus(tx, item)
			s.describeKeyedTask(tx, &item)
			out.Items = append(out.Items, item)
		}
	}
	sort.Slice(out.Items, func(i, j int) bool { return Number(out.Items[i].ID) < Number(out.Items[j].ID) })
	out.Items = withDelivery(tx, out.Items)
	return out, nil
}

func workerItem(tx *Tx, a Actor, id string) bool {
	if a.Role == "operator" || a.Role == "coordinator" {
		return true
	}
	at := tx.attempt(a.Attempt)
	owner := tx.item(at.Item)
	item := tx.item(id)
	return id == owner.ID || owner.Kind == "plan" && item.Plan == owner.ID
}

func (s Service) create(tx *Tx, a Actor, r Request) (Response, error) {
	item := r.Item
	if item.Priority != "" {
		p, err := priorityChange(a, item.Kind, item.Priority)
		if err != nil {
			return Response{}, err
		}
		item.Priority = p
	}
	if strings.TrimSpace(item.Title) == "" {
		return Response{}, problem(400, "title is required")
	}
	if item.ID != "" || item.Version != 0 || item.Attempt != "" || item.Coordinating || item.ApprovedVersion != 0 || item.State != "" || readOnly(item) || item.Held || item.HeldBy != "" || len(item.After) > 0 || item.AfterNotice != "" {
		return Response{}, problem(400, "server-owned fields cannot be set on creation")
	}
	if err := validateCreation(tx, a, item); err != nil {
		return Response{}, err
	}
	if err := s.checkAPIKey(item); err != nil {
		return Response{}, err
	}
	item.ID = tx.NextID(map[string]string{"repo": "r", "plan": "p", "task": "t"}[item.Kind])
	item.Version = 1
	item.State = map[string]string{"repo": "active", "plan": "prepare", "task": "todo"}[item.Kind]
	if item.Kind == "plan" {
		if err := freezeDelivery(tx, &item); err != nil {
			return Response{}, err
		}
	}
	tx.PutItem(item)
	if err := validateGraph(tx, item, nil); err != nil {
		return Response{}, err
	}
	if err := acceptanceGuard(tx, Root(tx, item)); err != nil {
		return Response{}, err
	}
	r.ID = item.ID
	tx.AppendUpdate(a, r, "created", item.Title, s.now())
	return Response{Item: &item}, nil
}

func (s Service) edit(tx *Tx, a Actor, r Request) (Response, error) {
	old, ok := tx.Item(r.ID)
	if !ok {
		return Response{}, problem(404, "unknown item")
	}
	if !workerItem(tx, a, r.ID) {
		return Response{}, problem(403, "cannot edit another execution's item")
	}
	if r.Version != old.Version {
		return Response{}, problem(409, "version is %d", old.Version)
	}
	if old.Kind == "repo" {
		return s.editRepo(tx, a, r, old)
	}
	if active(tx, old) {
		return Response{}, problem(409, "stop the active execution before editing its card")
	}
	if old.State == StateCancelled {
		return Response{}, problem(409, "%s is cancelled", old.ID)
	}
	item := r.Item
	if strings.TrimSpace(item.Title) == "" {
		return Response{}, problem(400, "title is required")
	}
	// Identity, approval and execution state cannot be replaced by a card edit.
	if item.Priority != "" {
		p, err := priorityChange(a, old.Kind, item.Priority)
		if err != nil {
			return Response{}, err
		}
		old.Priority = p
	}
	kept := old.Depends
	old.Title, old.Body, old.Depends, old.Requires = item.Title, item.Body, item.Depends, item.Requires
	old.Harness, old.Tier, old.APIKeyName = item.Harness, item.Tier, item.APIKeyName
	if err := s.checkAPIKey(old); err != nil {
		return Response{}, err
	}
	old.Version++
	if old.Kind == "plan" {
		old.ApprovedVersion = 0
		old.State = "prepare"
		old.Coordinating = false
		old.After, old.AfterNotice = nil, ""
	}
	tx.PutItem(old)
	if err := validateGraph(tx, old, kept); err != nil {
		return Response{}, err
	}
	if err := acceptanceGuard(tx, Root(tx, old)); err != nil {
		return Response{}, err
	}
	tx.AppendUpdate(a, r, "edited", old.Body, s.now())
	return Response{Item: &old}, nil
}

// checkAPIKey checks a task's named API key, when it has one: only a task
// selects one, and the fleet config must allow it for the task's harness.
func (s Service) checkAPIKey(item Item) error {
	if item.APIKeyName == "" {
		return nil
	}
	if item.Kind != "task" {
		return problem(400, "only a task selects an api key")
	}
	if s.CheckAPIKey == nil {
		return problem(400, "api key %q: this server reads no api key declarations", item.APIKeyName)
	}
	err := s.CheckAPIKey(item.APIKeyName, item.Harness)
	var p *Problem
	if err == nil || errors.As(err, &p) {
		return err
	}
	return problem(400, "%v", err)
}

func active(tx *Tx, item Item) bool {
	at, ok := tx.Attempt(item.Attempt)
	if ok && at.State != "ended" {
		return true
	}
	if item.Kind == "plan" {
		for _, child := range tx.ItemsOfPlan(item.ID) {
			at, ok = tx.Attempt(child.Attempt)
			if ok && at.State != "ended" {
				return true
			}
		}
	}
	return false
}

func validateGraph(tx *Tx, item Item, kept []string) error {
	if item.Kind != "task" && len(item.Depends) > 0 {
		return problem(400, "only tasks have dependencies")
	}
	if id := deadEnd(tx, item.Depends, kept); id != "" {
		return problem(400, "%s can never be done: its plan was cancelled", id)
	}
	seen := map[string]bool{}
	stack := slices.Clone(item.Depends)
	for len(stack) > 0 {
		id := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if id == item.ID {
			return problem(400, "dependency cycle")
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		dep, ok := tx.Item(id)
		if !ok || dep.Kind != "task" || dep.Repo != item.Repo {
			return problem(400, "dependency must be a task in this repository")
		}
		stack = append(stack, dep.Depends...)
	}
	// A dependency on a task whose plan waits, in turn, on this task's plan
	// would never start.
	if len(item.Depends) > 0 && waitsOn(tx, item, item.Depends) {
		return problem(400, "dependency cycle through a plan that waits")
	}
	if item.Tier != "" && !slices.Contains([]string{"deep", "standard", "light"}, item.Tier) {
		return problem(400, "invalid tier")
	}
	return nil
}

// Encode is a JSON value for a CLI or test.
func Encode(v any) string { b, _ := json.Marshal(v); return string(b) }
