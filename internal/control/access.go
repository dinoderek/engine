package control

import "slices"

// access is how an operation is granted to a session: an initiative's own, a
// kept planning conversation, a dispatched planner, a task's executor or an
// assignment's own.
type access string

const (
	// accessRead is an ordinary read: any session's, of its repository
	// (reach).
	accessRead access = "read"
	// accessWork is ordinary management and coordination of plans, tasks and
	// initiatives: any session's, of its repository (sharedScope), but what
	// directing keeps of a human's decision or another's execution.
	accessWork access = "work"
	// accessNarrow is a human decision, a destructive change or a host's
	// hold, of which a session has at most the right its own check names.
	accessNarrow access = "narrow"
	// accessSelf is evidence or intent of one execution, from that execution.
	accessSelf access = "self"
	// accessPrivileged is refused to every session.
	accessPrivileged access = "privileged"
)

// LINT.IfChange(session_access)
// accessOps classifies every operation, those Execute answers by itself too.
var accessOps = map[access][]string{
	accessRead: {"get", "list", "attempts", "updates", "plan-view", "merge-queue", "unattended-show", OpChangePreview,
		"reviews", "review-metrics", "review-export", "timeline", "timeline-floor", "timeline-export",
		OpInitiative, OpBrief, OpLoad, OpOutcomes, OpPage, OpFileGet, OpFileList, OpFileSuperseded, OpMeasureList, OpSearch, OpFindingGet, OpAssignmentGet, OpAssignmentShow, OpAssignmentList},
	accessWork: {"create", "edit", "priority", "conversion-preview", "delivery", "say", "reply",
		"run", "stop", "task-stop", "task-resume", "task-move", "task-wait", "drop", "reopen", "cancel", "task-cancel",
		OpFinding, OpFindingClose, OpFilePut, OpFileRemove, OpFileRestore, OpFileSupersede, OpFileUnsupersede, OpMeasureAdd, OpMeasureTarget, OpPageEdit, OpRules,
		OpAssignmentSpawn, OpAssignmentStop, OpAssignmentRetry},
	accessNarrow: {"approve", "delete", OpPlanningOpen, OpPlanningClose, OpHostQuiet, OpHostQuietEnd, OpHostQuietShow},
	accessSelf: {KindStep, "state", "ask", "answered", "pane-input", "checkpoint", "follow-up", OpTaskFinish, "cleaned",
		"merge-request", "merge-extend", "integrate-request", "final-wait", "final-turn", "final-extend", "final-release",
		"review-submit", "review-dispose", "gate-submit", OpObservationSubmit, OpRoundSaved, OpRoundReady,
		OpAssignmentCheckpoint, OpAssignmentWait, OpAssignmentResume, OpAssignmentFinish, OpAssignmentFail},
	accessPrivileged: slices.Concat([]string{"inbox", "resolve", "decide", "decisions", "decisions-seen", "overturn", "unattended",
		"merge-approve", KindOverride, "complete-external", OpPlanFinish, "restore", "do", "claim", "attempt-reconcile",
		"summary", "overview", "plan-detail", "session-view", OpDeleted, OpInitiatives, OpStatus, OpProgress, OpFleetQueue,
		"gates", "repo-short", "repo-behind", "repo-follow-ups", "balance-show", "balance-change", OpReportSettings, OpReportSettingsChange,
		OpInitiativeSettings, OpInitiativeSettingsChange, OpSessionOpen, OpSessionClose, OpSessionAttach, OpSessionRestart, OpRound,
		OpClose, OpInitiativeReopen, OpAssistStart, OpAssistClose, OpAssists, OpAssignmentClaim,
		"archive-list", "archive-get", "gate-runs", "gate-report", "gate-adoption", OpObservationRead,
		"host-status", "host-log", "host-pause", "host-resume", "host-move", "recovery-status", "upgrade", "outage-report"},
		TransitionOps, IncidentOps),
}

// sessionRights are the operations an initiative's own session may run besides
// what every session has (accessRead, sharedWork), each with the check of what it
// may run it on; apply refuses it every other one.
var sessionRights = map[string]func(tx *Tx, own Item, r Request) error{
	OpPlanningOpen: unchecked, OpPlanningClose: unchecked,
	"say": tells, "reply": unchecked, KindStep: itself, "pane-input": inPane, OpRoundSaved: itself, OpRoundReady: itself,
	// The operation itself holds a session to its own hold.
	OpHostQuiet: unchecked, OpHostQuietEnd: unchecked, OpHostQuietShow: unchecked,
	"approve": approvesOwn,
}

// accessByOp is accessOps by operation.
var accessByOp = func() map[string]access {
	out := map[string]access{}
	for class, ops := range accessOps {
		for _, op := range ops {
			out[op] = class
		}
	}
	return out
}()

// privileged refuses a session an operation no session has.
func privileged(a Actor, op string) error {
	if a.Role == "worker" && accessByOp[op] == accessPrivileged {
		return operator(a)
	}
	return nil
}

// retries reports whether r tries a failed task again, which is work that every
// session coordinates, though every other change of state is its own execution's.
func retries(r Request) bool { return r.Op == "state" && r.State == "todo" }

// sharedRead reports whether op is a read that every session has alike.
func sharedRead(op string) bool { return accessByOp[op] == accessRead }

// accessFor is the effective class used by both enforcement and the audit log.
func accessFor(r Request) access {
	if retries(r) {
		return accessWork
	}
	return accessByOp[r.Op]
}

// sharedWork applies the repository check to ordinary writes. Messages have
// their own recipient and thread checks instead.
func sharedWork(r Request) bool {
	return accessFor(r) == accessWork && r.Op != "say" && r.Op != "reply"
}

// LINT.ThenChange(../../plugins/engine/skills/engine/references/permissions.md:session_access)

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

// initiativeField refuses an operation that names an initiative unless it is
// one of initiativeOps, so that nothing meant for a plan or a task reaches
// one, and holds a session to what it may write: ordinary work in its repository
// (sharedScope), and besides it an initiative's own its rights (ownSession). One
// a session may not read is refused as one there is not (resolveWork), also
// where the ID should be a repository's.
func initiativeField(tx *Tx, a Actor, r Request) error {
	if err := recordFields(r); err != nil {
		return err
	}
	worker, shared := a.Role == "worker", sharedRead(r.Op)
	if worker && sharedWork(r) {
		if err := sharedScope(tx, a, r); err != nil {
			return err
		}
		shared = true
	}
	if own := initiativeSession(tx, a); own.ID != "" && !shared {
		return ownSession(tx, a, own, r)
	}
	shared = shared || r.Op == "say" // a reply names no item
	for _, id := range namedItems(tx, a, r) {
		if worker && initiativeRef.MatchString(id) && !readable(tx, a, id) {
			return problem(403, "%s is outside this execution's scope", id)
		}
		if !initiativeID(tx, id) {
			continue
		}
		if worker && !shared {
			return problem(403, "%s is outside this execution's scope", id)
		}
		if !slices.Contains(initiativeOps, r.Op) {
			return problem(400, "%s is an initiative: %s takes none", id, r.Op)
		}
	}
	return nil
}
