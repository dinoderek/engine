package control

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sort"
	"time"
)

// Service applies commands within one database transaction.
type Service struct {
	CheckWork func(Attempt) BranchStatus
	// CheckUnchanged has a run's host confirm that it holds no change to
	// land, beside its plan's branch when one is named; nil confirms nothing.
	CheckUnchanged  func(at Attempt, base string) BranchStatus
	BranchTip       func(Item, string) string
	Store           *Store
	BalanceDefaults func() (BalanceDefaults, error)
	Now             func() time.Time
	// Reconcile verifies the host before an operator ends an execution.
	Reconcile func(string) error
	// Observe reads an attempt's cached host observation; nil reports unknown.
	Observe func(attempt string) Observation
	// Sight reads what the session loop last saw of an initiative's session;
	// nil reports unknown. SessionChanged has the loop look at once.
	Sight          func(attempt string) Sight
	SessionChanged func()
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
	// CheckDocument refuses an address that is no document's in the apps of
	// harness; nil refuses every address.
	CheckDocument func(harness, address string) error
	// PlacementWait is why the latest pass did not start a ready task.
	PlacementWait func(Item) string
	StatusPass    func() StatusPass
	// Logf logs what the service skips without failing an operation, such
	// as a gate record it cannot ingest; nil logs nothing.
	Logf func(string, ...any)
	// FreeSpace is the free space of a directory's volume, which bounds the
	// observation cache; nil asks the system.
	FreeSpace func(dir string) (uint64, error)
	// observationCaps, when set, replaces the observation cache's limits.
	observationCaps *observationLimits
	// exportPage, when set, replaces the export page's byte bound, and
	// reportPage a gate-report page's.
	exportPage int
	reportPage int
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
var readOps = []string{"unattended-show", "decisions", "conversion-preview", "get", "list", "plan-view", "updates", "inbox", "attempts", "merge-queue", "session-view", "host-status", "host-log", OpHostQuietShow, "balance-show", "recovery-status", "overview", "summary", "plan-detail", "reviews", "timeline", "timeline-floor", "review-metrics", "review-export", "timeline-export", "archive-list", "archive-get", "gate-runs", "gate-report", "gate-adoption", OpProgress, OpStatus, OpReportSettings, OpChangePreview, OpDeleted, OpInitiative, OpInitiatives, OpBrief, OpLoad, OpOutcomes, OpPage, OpFileGet, OpFileList, OpMeasureList, OpInitiativeSettings}

// unknownOperation opens the refusal of an operation this server lacks, by
// which a newer client tells an older server.
const unknownOperation = "unknown operation"

// Execute deduplicates successful writes by actor and caller-supplied request key.
func (s Service) Execute(a Actor, r Request) (Response, error) {
	if r.Op == OpObservationSubmit {
		return s.keepObservations(a, r)
	}
	if r.Op == OpObservationRead {
		return s.readObservations(a, r)
	}
	if a.Role == "operator" && (r.Op == "conversion-preview" || r.Op == "delivery") {
		s.checkConversion(r)
	}
	if r.Op == OpTaskFinish {
		s.checkNoChange(a, r)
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
	var refused error
	err := run(context.Background(), func(tx *Tx) error {
		// A late answer may fail after the timer won. Commit the decisions
		// but discard all side effects of the refused command.
		settled := deadlineSensitive(r.Op) && s.settleDue(tx)
		if settled {
			tx.exec("SAVEPOINT command")
		}
		var err error
		out, err = s.executeIn(tx, a, r, checked)
		if err == nil {
			nameResponse(tx, &out)
		} else if settled {
			tx.exec("ROLLBACK TO command")
			refused = err
			return nil
		}
		return err
	})
	err = cmp.Or(err, refused)
	if sup, ok := errors.AsType[*supersession](err); ok {
		return Response{}, s.supersede(sup)
	}
	if err == nil && s.SessionChanged != nil && wakesSessions(r) {
		s.SessionChanged()
	}
	return out, err
}

// Writes sweep expired receipts, then replay or store a receipt.
func (s Service) executeIn(tx *Tx, a Actor, r Request, checked string) (Response, error) {
	write := !slices.Contains(readOps, r.Op)
	if err := authorizeExecution(tx, a); err != nil {
		if selfEnding[r.Op] == "" || resolveNames(tx, a, &r) != nil {
			return Response{}, err
		}
		if out, ok := replayedEnd(tx, a, r); ok {
			return out, nil
		}
		return Response{}, err
	}
	if err := resolveNames(tx, a, &r); err != nil {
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
		s.sweep(tx)
	}
	key := receiptID(a, r)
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
		s.closeInvalidPlanning(tx, a, r)
		tx.PutReceipt(key, receipt{Digest: hash, Response: out}, s.now())
	}
	return out, nil
}

// receiptID is where a's receipt for r's request key is stored.
func receiptID(a Actor, r Request) string { return fingerprint([]string{a.Name, a.Attempt, r.Key}) }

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
		if state = at.State; tx.item(at.Item).Kind == KindInitiative {
			// No run records its window, so the host check would find none.
			return &Problem{Status: 409, Reason: ReasonReconcileRefused, Message: "end an initiative's session with engine initiative session close " + at.Item}
		}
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
	if item, _ := tx.Item(at.Item); !ok || at.State == "ended" || !tx.currentAttempt(item, at) {
		return problem(403, "execution credential is no longer active")
	}
	return nil
}

func (s Service) apply(tx *Tx, a Actor, r Request) (Response, error) {
	if err := initiativeField(tx, a, r); err != nil {
		return Response{}, err
	}
	if r.FollowUp != nil && r.Op != "follow-up" {
		return Response{}, problem(400, "only follow-up accepts a repair report")
	}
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
	if err := cmp.Or(behindFields(a, r), overrideField(r), idsField(r), quoteField(a, r), hostField(a, r), observationField(r), instructionField(r), incidentField(a, r), reviewFields(r), filterField(r), floorFields(r), progressFields(r), gateFields(r), reportFields(r), upgradeField(r), quietField(r), resultField(r), balanceField(r), settingsField(r), pinFields(r), setField(r), sessionField(r), roundField(r), changeField(r), waitersField(r)); err != nil {
		return Response{}, err
	}
	if r.Incident != nil {
		return s.incident(tx, r)
	}
	if a.Role == "worker" && (r.Op == "stop" || r.Op == "task-stop") && initiativeSession(tx, a).ID == "" {
		return s.stopOwn(tx, a, r)
	}
	switch r.Op {
	case "unattended", "unattended-show":
		return s.unattended(tx, a, r)
	case "decide", "decisions", "overturn", "decisions-seen":
		return s.decisionCommand(tx, a, r)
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
	case "summary":
		return s.workSummary(tx, a)
	case "overview":
		return s.overview(tx, a)
	case "plan-detail":
		return s.planDetail(tx, a, r.ID)
	case "balance-show", "balance-change":
		return s.balanceCommand(tx, a, r)
	case "host-status":
		return s.hostStatus(tx, a)
	case "host-log":
		return hostLog(tx, a, r)
	case "review-submit", "review-dispose", "reviews":
		return s.reviews(tx, a, r)
	case "timeline":
		return s.readTimeline(tx, a, r.ID)
	case "timeline-floor":
		return s.readTaskFloor(tx, a, r)
	case OpStatus:
		return s.readStatus(tx, a)
	case OpProgress:
		return s.readProgress(tx, a, r)
	case OpReportSettings, OpReportSettingsChange:
		return s.reportSettings(tx, a, r)
	case "archive-list", "archive-get":
		return s.readArchive(tx, a, r)
	case "gate-submit":
		return s.submitGate(tx, a, r)
	case "gate-runs":
		return s.readGateRuns(tx, a, r)
	case "gate-report", "gate-adoption":
		return s.readGateReport(tx, a, r)
	case "review-metrics":
		return reviewMetrics(tx, a, r)
	case "review-export", "timeline-export":
		return s.exportRecords(tx, a, r)
	case "recovery-status":
		return s.recoveryStatus(tx, a)
	case "get", "list", "attempts":
		return s.readItems(tx, a, r)
	case "updates", "inbox", "say", "ask", "reply", "resolve":
		return s.messages(tx, a, r)
	case KindStep:
		return s.step(tx, a, r)
	case "do":
		return s.do(tx, a, r)
	case "task-cancel":
		return s.cancelOne(tx, a, r, "task")
	case "repo-short":
		return s.setShort(tx, a, r)
	case "create":
		return s.create(tx, a, r)
	case "priority":
		return s.prioritize(tx, a, r)
	case "edit":
		return s.edit(tx, a, r)
	case "complete-external":
		return s.completeExternal(tx, a, r)
	case KindOverride:
		return s.override(tx, a, r)
	case "approve", "run", "stop", "state":
		return s.transition(tx, a, r)
	case "cancel":
		return s.cancelOne(tx, a, r, "plan")
	case "drop":
		return s.drop(tx, a, r)
	case "reopen":
		return s.reopen(tx, a, r)
	case "delete":
		return s.remove(tx, a, r)
	case "restore":
		return s.restore(tx, a, r)
	case OpInitiative, OpBrief, OpLoad, OpOutcomes, OpFinding, OpFindingClose,
		OpFilePut, OpFileGet, OpFileList, OpFileRemove, OpFileRestore, OpMeasureAdd, OpMeasureList, OpMeasureTarget,
		OpRound, OpRoundSaved, OpRoundReady, OpPage, OpPageEdit, OpRules, OpClose, OpInitiativeReopen:
		return s.initiative(tx, a, r)
	case OpPlanningOpen, OpPlanningClose:
		return s.planning(tx, a, r)
	case OpSessionOpen, OpSessionClose, OpSessionAttach, OpSessionRestart:
		return s.session(tx, a, r)
	case OpInitiativeSettings, OpInitiativeSettingsChange:
		return s.initiativeSettings(tx, a, r)
	case OpPlanFinish:
		return s.finishIdea(tx, a, r)
	case OpChangePreview:
		return s.previewChange(tx, a, r)
	case OpDeleted:
		return s.listDeleted(tx, a)
	case OpInitiatives:
		return s.listInitiatives(tx, a)
	case "claim":
		return s.reserve(tx, a, r)
	case "attempt-reconcile":
		return s.endAttempt(tx, a, r)
	case "task-stop":
		return s.stopTask(tx, a, r)
	case "follow-up":
		return s.followUp(tx, a, r)
	case "repo-behind":
		return s.setBehind(tx, a, r)
	case "repo-follow-ups":
		return s.setFollowUps(tx, a, r)
	case OpTaskFinish:
		return s.finishTask(tx, a, r)
	case "task-wait":
		return s.waitTask(tx, a, r)
	case "task-resume":
		return s.resumeTask(tx, a, r)
	case "task-move":
		return s.moveTask(tx, a, r)
	case "host-pause", "host-resume":
		return s.pauseHost(tx, a, r)
	case OpHostQuiet, OpHostQuietEnd, OpHostQuietShow:
		return s.quietHost(tx, a, r)
	case "host-move":
		return s.moveHost(tx, a, r)
	case "merge-extend":
		return s.extendMerge(tx, a, r)
	case "merge-approve":
		return s.approveMerge(tx, a, r)
	case "merge-request":
		return s.mergeRequest(tx, a, r)
	case "merge-queue":
		return s.mergeQueue(tx, a, r.ID)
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
	case "answered":
		return s.answered(tx, a, r)
	case "pane-input":
		return s.paneInput(tx, a, r)
	case "upgrade":
		return s.upgrade(tx, a, r)
	case "outage-report":
		return s.outageReport(tx, a, r)
	case "recovery-restart", "recovery-move", "recovery-hold", "recovery-pause", "recovery-unpause":
		return s.recoveryTransition(tx, a, r)
	default:
		return Response{}, problem(400, unknownOperation+" %q", r.Op)
	}
}

// get is one item, with its merge queue entry if it has one.
func get(tx *Tx, id string) (Response, error) {
	item, ok := tx.Item(id)
	if !ok {
		return Response{}, problem(404, "unknown item %s", id)
	}
	item = withDelivery(tx, []Item{withStatus(tx, item)})[0]
	if item.OneShot {
		if tasks := tx.TasksOf(item); len(tasks) == 1 {
			item.DisplayTask = tasks[0].ID
		}
	}
	out := Response{Item: &item}
	if e, queued := tx.QueueEntry(item.ID); queued {
		out.Queue = []QueueEntry{e}
	}
	return out, nil
}

func (s Service) readItems(tx *Tx, a Actor, r Request) (Response, error) {
	if r.ID != "" && (!cardReadable(tx, a, r.ID) || r.Op == "attempts" && !readable(tx, a, r.ID)) {
		return Response{}, problem(403, "item is outside this execution's read scope")
	}
	if r.Op == "get" {
		out, err := get(tx, r.ID)
		if err == nil {
			s.describeWait(tx, out.Item)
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
	if r.State == KindInitiative && r.ID != "" && tx.item(r.ID).Kind != "repo" {
		return Response{}, problem(404, "unknown repository %s", r.ID)
	}
	items := tx.ItemsByKindUnder(r.State, r.ID)
	if r.Waiting && r.ID == "" {
		items = append(items, tx.WaitingPlans()...)
	}
	if tx.item(r.ID).Kind != "plan" {
		items = withoutCards(items)
	}
	for _, item := range items {
		if cardReadable(tx, a, item.ID) {
			item = withStatus(tx, item)
			s.describeWait(tx, &item)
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
	return id == owner.ID || owner.Kind == "plan" && item.Plan == owner.ID || owner.Kind == KindInitiative && initiativeOf(tx, item) == owner.ID
}

// Encode is a JSON value for a CLI or test.
func Encode(v any) string { b, _ := json.Marshal(v); return string(b) }
