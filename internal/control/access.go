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
