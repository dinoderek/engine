package control

// Response contains one operation's result. Credentials are only returned at dispatch.
type Response struct {
	Checkpoint string `json:"checkpoint,omitempty"`
	// RecordNext is where the next page starts, when there is one.
	RecordNext     *RecordCursor     `json:"record_next,omitempty"`
	Files          []InitiativeFile  `json:"files,omitempty"`
	Measurements   []Measurement     `json:"measurements,omitempty"`
	Supersessions  []Supersession    `json:"supersessions,omitempty"`
	DecisionBefore int               `json:"decision_before,omitempty"`
	Effective      *EffectiveSetting `json:"effective,omitempty"`
	Decisions      []Decision        `json:"decisions,omitempty"`
	// Stuck is what an overview shows stuck (StuckItems).
	Stuck      []Stuck     `json:"stuck,omitempty"`
	Repair     *Repair     `json:"repair,omitempty"`
	Conversion *Conversion `json:"conversion,omitempty"`
	Item       *Item       `json:"item,omitempty"`
	Items      []Item      `json:"items,omitempty"`
	Updates    []Update    `json:"updates,omitempty"`
	// Changes are what a drop, reopen, delete or restore did to each item.
	Changes []Change `json:"changes,omitempty"`
	Effects []string `json:"effects,omitempty"` // a change-preview's, a sentence each
	// Next is, in reply to a session's ask, what closes its question, and,
	// in reply to its own stop, what it does now and what still runs.
	Next     string       `json:"next,omitempty"`
	Attempt  *Attempt     `json:"attempt,omitempty"`
	Attempts []Attempt    `json:"attempts,omitempty"`
	Queue    []QueueEntry `json:"queue,omitempty"`
	// Final is a repository merge queue read's finalisation turn: its
	// holder and waiters, while it has any.
	Final    *Finalisation `json:"final,omitempty"`
	Sessions []SessionRow  `json:"sessions,omitempty"`
	// Questions are the statuses of an item's questions, as an updates read
	// of one item returns them. It is present, even empty, in every such
	// read, which tells a client the server sends statuses.
	Questions  []QuestionStatus `json:"questions,omitzero"`
	Credential string           `json:"credential,omitempty"`
	Summary    *WorkSummary     `json:"summary,omitempty"`
	// Fleet is the host-status op's reply.
	Fleet   *HostStatus     `json:"fleet,omitempty"`
	Balance *BackendBalance `json:"balance,omitempty"`
	// Host is a host-pause, host-resume, host-move or quiet hold's reply.
	Host *HostChange `json:"host,omitempty"`
	// Incident and Budget are a recovery incident operation's reply: the
	// incident as written, and its class and subject's budget.
	Incident *Incident       `json:"incident,omitempty"`
	Budget   *RecoveryBudget `json:"budget,omitempty"`
	// Recovery is the recovery-status op's reply.
	Recovery *RecoveryStatus `json:"recovery,omitempty"`
	// Review is a review-submit's or review-dispose's round, and Reviews
	// and Audits the reviews read's rounds and delivery audits of a task.
	Review  *ReviewRound  `json:"review,omitempty"`
	Reviews []ReviewRound `json:"reviews,omitempty"`
	Audits  []ReviewAudit `json:"audits,omitempty"`
	// Metrics is the review-metrics read's, and Export an export's page.
	Metrics *ReviewMetrics `json:"metrics,omitempty"`
	Export  *ExportPage    `json:"export,omitempty"`
	// Timeline is the timeline read's task timeline.
	Timeline *Timeline `json:"timeline,omitempty"`
	// TaskFloor is the timeline-floor read's repository summary.
	TaskFloor *TaskFloor    `json:"task_floor,omitempty"`
	Status    *StatusReport `json:"status,omitempty"`
	// FleetQueue is the fleet-queue read's snapshot.
	FleetQueue *FleetQueue     `json:"fleet_queue,omitempty"`
	Progress   *ProgressReport `json:"progress,omitempty"`
	// Archive is an archive-list's index rows, and Blob an archive-get's
	// chunk of one file.
	Archive []ArchiveFile `json:"archive,omitempty"`
	Blob    *ArchiveChunk `json:"blob,omitempty"`
	// Gate is a gate-submit's stored run, and GateRuns a gate-runs read's
	// runs; GateRunsCut says the read left older runs out to bound its
	// reply.
	Gate        *StoredGateRun  `json:"gate,omitempty"`
	GateRuns    []StoredGateRun `json:"gate_runs,omitempty"`
	GateRunsCut bool            `json:"gate_runs_cut,omitempty"`
	// Report is a gate-report or gate-adoption page.
	Report *GateReport `json:"report,omitempty"`
	// ReportSettings are both report-settings operations' reply.
	ReportSettings *ReportSettings `json:"report_settings,omitempty"`
	// Observations is a gate-observations-submit's reply, and Observed a get's.
	Observations *ObservationsKept `json:"observations,omitempty"`
	Observed     *ObservedRun      `json:"observed,omitempty"`
	// Search is an initiative-search's page.
	Search *SearchResult `json:"search,omitempty"`
	// Initiative is an initiative read's.
	Initiative         *InitiativeView     `json:"initiative,omitempty"`
	InitiativeSettings *InitiativeSettings `json:"initiative_settings,omitempty"`
	// Initiatives is an initiative-list's.
	Initiatives []InitiativeRow `json:"initiatives,omitempty"`
	// Approval is, in a plan-detail, the plan's approval in its initiative's
	// session.
	Approval *SessionApproval `json:"approval,omitempty"`
	// Assist is the helper that an assist-start opens or an assist-close
	// ends, and Assists an assists read's.
	Assist  *AssistView `json:"assist,omitempty"`
	Assists *AssistList `json:"assists,omitempty"`
	// Assignment is the one an operation on it read or changed, and Assignments
	// a list's rows, or what a stop's tree stopped with it, without their long
	// texts. Context is an assignment-show's, and Settled what an
	// assignment-wait named that came first, so that it did not begin.
	Assignment  *Assignment        `json:"assignment,omitempty"`
	Assignments []Assignment       `json:"assignments,omitempty"`
	Context     *AssignmentContext `json:"context,omitempty"`
	Settled     []string           `json:"settled,omitempty"`
	// replayed is set when a write changed nothing, as it was done before.
	replayed bool
}
