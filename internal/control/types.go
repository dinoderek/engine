// Package control owns engine's server records and transactional operations.
package control

import "time"

// Item is a repository, an initiative, a feature-level plan, or a task. Version protects edits.
type Item struct {
	ReplayCommits []string  `json:"replay_commits,omitempty"`
	PlanMove      *PlanMove `json:"plan_move,omitempty"`
	PreviousBases []string  `json:"previous_bases,omitempty"`
	// Name is derived after receipt storage. A managed plan can also
	// point readers at its single visible task without changing its ID.
	AfterNames  []string `json:"after_names,omitempty"`
	DisplayName string   `json:"display_name,omitempty"`
	Managed     bool     `json:"managed,omitempty"` // task of a one-shot in a dashboard plan detail
	DisplayTask string   `json:"display_task,omitempty"`
	Name        string   `json:"name,omitempty"`
	Short       string   `json:"short,omitempty"`
	Word        string   `json:"word,omitempty"`
	OneShot     bool     `json:"one_shot,omitempty"`
	FollowUps   bool     `json:"follow_ups,omitempty"`
	Priority    string   `json:"priority,omitempty"`
	ID          string   `json:"id"`
	Kind        string   `json:"kind"`
	Version     int      `json:"version"`
	Repo        string   `json:"repo,omitempty"`
	Plan        string   `json:"plan,omitempty"`
	Title       string   `json:"title"`
	Body        string   `json:"body,omitempty"`
	Slug        string   `json:"slug,omitempty"`
	Remote      string   `json:"remote,omitempty"`
	State       string   `json:"state"`
	Depends     []string `json:"depends,omitempty"`
	Requires    []string `json:"requires,omitzero"`
	Harness     string   `json:"harness,omitempty"`
	Tier        string   `json:"tier,omitempty"`
	// Instructions supplement each task kickoff. On a repo edit, nil leaves
	// them alone and an empty string clears them.
	Instructions *string `json:"instructions,omitempty"`
	// PinReason is the operator’s reason for the current Harness.
	PinReason string `json:"pin_reason,omitempty"`
	// APIKeyName is the named API key a task runs on (hosts.toml's
	// [api_keys]), or empty for its harness's usual sign-in.
	APIKeyName string `json:"api_key_name,omitempty"`
	PR         string `json:"pr,omitempty"`
	// Result is what a done task delivered, in the line its admitted merge or
	// integration request gave. Only the server writes it.
	Result  string `json:"result,omitempty"`
	Attempt string `json:"attempt,omitempty"`
	// Coordinating and ApprovedVersion are a plan's run intent and the
	// version the operator approved; a task follows its plan's.
	Coordinating    bool `json:"coordinating,omitempty"`
	ApprovedVersion int  `json:"approved_version,omitempty"`
	// Status is a plan's PlanStatus in read responses, and a task's
	// DispatchStatus while its dispatch is refused. It is never stored.
	Status string `json:"status,omitempty"`
	// Question is a plan's oldest open question in read responses, however
	// it was asked. It is never stored.
	Question *UpdateRef `json:"question,omitempty"`
	// Created and Updated are, in read responses, when a plan was created
	// and its newest update on it or one of its tasks. Neither is stored.
	Created time.Time `json:"created,omitzero"`
	Updated time.Time `json:"updated,omitzero"`
	// StoppedAt is when this plan's coordination last stopped: the
	// operator's stop, or a planner's second death without a task.
	StoppedAt time.Time `json:"stopped_at,omitzero"`
	// Held is a todo task that was stopped, by the operator unless HeldBy is
	// HeldBySession, HeldByInitiative or HeldByAsked, or that recovery held
	// (HeldByRecovery): no pass places it until the operator or, unless they
	// stopped it, a session resumes it.
	Held   bool   `json:"held,omitempty"`
	HeldBy string `json:"held_by,omitempty"`
	// After are the plans and tasks an approved plan waits on: a pass
	// starts it once every one is done (after.go). AfterNotice is what stops
	// one of them, or one of a suspended task's dependencies, for good, so
	// each is told once; AfterSince is when anything first did.
	After       []string  `json:"after,omitempty"`
	AfterNotice string    `json:"after_notice,omitempty"`
	AfterSince  time.Time `json:"after_since,omitzero"`
	// Delivery is a repository's default delivery mode, or the mode a plan
	// froze at creation: DeliveryTask or DeliveryPlan. A record without
	// one is task delivery (EffectiveDelivery).
	Delivery string `json:"delivery,omitempty"`
	// Only the operator sets a repository rule for heads behind the base.
	BehindMode string      `json:"behind_mode,omitempty"`
	BehindRule *BehindRule `json:"behind_rule,omitempty"`
	// Gates is a repository's gate contract, or the snapshot of it a plan
	// froze at creation.
	Gates *GateContract `json:"gates,omitempty"`
	// Integration is a plan's integration branch. Only the server writes it.
	Integration *Integration `json:"integration,omitempty"`
	// Integrated is a plan-delivery task's record of its integration, set
	// when the coordinator records it (RecordIntegrated). Only the server
	// writes it.
	Integrated *TaskIntegration `json:"integrated,omitempty"`
	// Final is a repository's finalisation turn. Only the server writes it.
	Final *Finalisation `json:"final,omitempty"`
	// Delivered is a plan-delivery plan's verified delivery
	// (RecordDelivered). Only the server writes it.
	Delivered *PlanDelivery `json:"delivered,omitempty"`
	// NoChange is a task's finish without a change (finishTask), and that of
	// a plan in plan delivery with nothing to deliver. Only the server writes it.
	NoChange *NoChange `json:"no_change,omitempty"`
	// Dropped is a dropped item's drop, or one that waits to apply, and
	// Deleted its delete. Only the server writes them.
	Dropped *Drop     `json:"dropped,omitempty"`
	Deleted *Deletion `json:"deleted,omitempty"`
	// Initiative is a plan's place in its initiative, when it has one.
	Initiative *InitiativeLink `json:"initiative,omitempty"`
	// Host is where an initiative keeps its session, when not on the host the
	// server's setting names (InitiativeSettings).
	Host string `json:"host,omitempty"`
	// SessionStop is set while a plan is stopped by a session, or was when one
	// dropped it.
	SessionStop *SessionStop `json:"session_stop,omitempty"`
	// SessionAfter are those of After that a session named, and may take back:
	// the others are the operator's.
	SessionAfter []string `json:"session_after,omitempty"`
	// Progress is a plan in plan delivery's derived facts, and Landed and
	// DeliveryWait a task's of such a plan, in read responses (withDelivery).
	// None is ever stored.
	Progress     *DeliveryProgress `json:"progress,omitempty"`
	Landed       string            `json:"landed,omitempty"`
	DeliveryWait string            `json:"delivery_wait,omitempty"`
}

// Attempt persists a dispatch before the host is contacted.
type Attempt struct {
	CI       CIWait `json:"ci_wait,omitzero"`
	Loan     Loan   `json:"loan,omitzero"`
	Planning string `json:"planning,omitempty"`
	ID       string `json:"id"`
	Item     string `json:"item"`
	Host     string `json:"host"`
	Harness  string `json:"harness"`
	// APIKeyName is fixed at dispatch, even when the task changes.
	APIKeyName   string    `json:"api_key_name,omitempty"`
	RunID        string    `json:"run_id"`
	State        string    `json:"state"`
	Window       string    `json:"window,omitempty"`
	Branch       string    `json:"branch,omitempty"` // the worktree's branch, recorded when its window opens
	Started      time.Time `json:"started"`
	Ended        time.Time `json:"ended,omitempty"`
	WaitingSince time.Time `json:"waiting_since,omitempty"`
	// IdleSince is when the session was first seen idle in its current
	// spell: waiting, or busy only in a background job.
	IdleSince  time.Time `json:"idle_since,omitzero"`
	Notice     time.Time `json:"notice,omitempty"`
	ResetsAt   int64     `json:"resets_at,omitempty"`
	ResumedFor int64     `json:"resumed_for,omitempty"`
	ResumeAt   time.Time `json:"resume_at,omitempty"`
	// OperatorSpoke and SessionSpoke are when each side last spoke in the
	// session's pane, by its host's clock: the operator's last text
	// (operatorSpoke), and the session's last activity once a turn ended.
	OperatorSpoke time.Time `json:"operator_spoke,omitzero"`
	SessionSpoke  time.Time `json:"session_spoke,omitzero"`
	// LimitedSince is when the session was first seen limited in its current
	// spell at a usage limit.
	LimitedSince time.Time `json:"limited_since,omitzero"`
	Seen         int       `json:"seen,omitempty"`
	// Woke is when the session was last woken, and Wait what of engine's it
	// waits on, zero when nothing (EngineWait).
	Woke time.Time  `json:"woke,omitzero"`
	Wait EngineWait `json:"wait,omitzero"`
	// Parked is set while the session holds no slot, as the latest pass that
	// read its host settled before it placed anything. A session not parked
	// is counted on its host, so it may start work at once.
	Parked bool `json:"parked,omitempty"`
	// Unsure is set from before a finalisation turn's wake is typed until a
	// wake is recorded: text of engine's may stand unsent in the session's
	// input box, so every wake looks there first.
	Unsure bool `json:"unsure,omitempty"`
	// DeferredRefresh is the merge request whose refresh awaits a free slot.
	DeferredRefresh int `json:"deferred_refresh,omitempty"`
	// CleanupWake records delivery after a merged session waited for a slot.
	CleanupWake time.Time `json:"cleanup_wake,omitzero"`
	// WokenFor is the start, in Unix nanoseconds, of the server outage the
	// session was last woken for.
	WokenFor int64 `json:"woken_for,omitempty"`
	FarFor   int64 `json:"far_for,omitempty"`
	StuckFor int64 `json:"stuck_for,omitempty"`
	// LiveAt is the last coordinator pass that saw the attempt's window live.
	LiveAt time.Time `json:"live_at,omitzero"`
	// Reason is why the attempt ended: EndVanished, EndEarlyDeath or
	// EndFailed for a dead window, EndStopped for the operator's stop or
	// the session's own, EndWaiting for a wait on another task,
	// EndMoved for the operator's, recovery's or its session's move, EndRefused for a launch its host's
	// own setup refused or a refused dispatch the operator stopped or moved
	// (Ending), and empty for a session released once its work was done.
	Reason string `json:"reason,omitempty"`
	// Early is set when the session died before claiming its task, or a
	// planner's before writing any task, whether that ended the attempt
	// early-death or failed; Tail is the end of its pane log then, when the
	// host showed one.
	Early bool   `json:"early,omitempty"`
	Tail  string `json:"tail,omitempty"`
	// Crashed is set when a session that claimed its item, or a planner that
	// wrote tasks, died alone: a death that counts toward DeathCap, whether
	// it ended the attempt vanished or failed. Its Tail is kept.
	Crashed bool `json:"crashed,omitempty"`
	// Limited is set when the session ended at a usage limit: its window
	// died with the run's limit marker set. ResetsAt is then that limit's
	// reset, or zero when unknown, and the attempt ended vanished.
	Limited bool `json:"limited,omitempty"`
	// HostLost is set when the session's window went in a host-wide loss:
	// its host's tmux server was lost, with every window last seen live
	// (SawTmux). Its death is no crash and no early death: it neither counts
	// toward DeathCap nor resets it.
	HostLost bool `json:"host_lost,omitempty"`
	// LostAt is when that loss was settled: the loss's identity, shared by
	// every attempt it marked.
	LostAt time.Time `json:"lost_at,omitzero"`
	// Upgraded is set when the session's window died while `engine upgrade`
	// ran (duringUpgrade), which should never happen: an engine bug. Its
	// death neither counts toward DeathCap nor resets it, and its Tail is
	// kept for the operator's notice.
	Upgraded bool `json:"upgraded,omitempty"`
	// OOM is set when the session's host recorded the kernel's OOM kill in
	// its scope as its window died (EndOOM); MemoryPeak is then the most
	// memory the scope held, in bytes, or zero when unknown.
	OOM        bool  `json:"oom,omitempty"`
	MemoryPeak int64 `json:"memory_peak,omitempty"`
	// PaneKey is the public key, in hex, of the run's pane key, which its
	// prompt hook signs the operator's pane input with.
	PaneKey string `json:"pane_key,omitempty"`
	// MoveHost and MoveHarness are where an attempt that ended moved sends
	// its task's next dispatch: empty MoveHost is any host but this
	// attempt's, empty MoveHarness the task's own choice. MovedBlind is set
	// when the operator moved it while the latest pass could not read its
	// host: its session may still run and push, so the task is dispatched
	// without waiting for that host.
	MoveHost    string `json:"move_host,omitempty"`
	MoveHarness string `json:"move_harness,omitempty"`
	MovedBlind  bool   `json:"moved_blind,omitempty"`
	// MoveReleased is set once the coordinator released a moved, stopped or
	// waiting attempt's window: nothing of it is left to release. MoveHead is the branch's
	// head the release found, and MoveLeft what it said origin lacks.
	MoveReleased bool   `json:"move_released,omitempty"`
	MoveHead     string `json:"move_head,omitempty"`
	MoveLeft     string `json:"move_left,omitempty"`
	// Recovery is the key of the recovery action that ended the attempt moved, restarting or moving
	// its session (recovery_transition.go), until the operator moves the task again.
	Recovery string `json:"recovery,omitempty"`
	MoveTimes
	// RefusedSince, Refusals, Refusal and RefusalCause are the attempt's
	// refused launches (Service.Refused): when its host first refused it,
	// how many times, and the latest refusal's reason and cause
	// (hostops.CauseConfig or CauseTransient).
	RefusedSince   time.Time `json:"refused_since,omitzero"`
	RefusalNoticed bool      `json:"refusal_noticed,omitempty"` // the repeated-refusal notice went out for this attempt
	Refusals       int       `json:"refusals,omitempty"`
	Refusal        string    `json:"refusal,omitempty"`
	RefusalCause   string    `json:"refusal_cause,omitempty"`
	// APIKeyRejected records an actual API rejection on the named key.
	APIKeyRejected bool `json:"api_key_rejected,omitempty"`
	// ReplayWait is why a reserved keyed dispatch cannot be replayed now.
	ReplayWait string `json:"replay_wait,omitempty"`
	// ReplayUnread is since when that is only for a host that could not be
	// read; zero for any other wait.
	ReplayUnread time.Time `json:"replay_unread,omitzero"`
	// Launching is set while a launch of the dispatching attempt is in
	// flight, or its outcome unresolved: from CheckDispatch until its host
	// refuses it (Service.Refused).
	Launching bool `json:"launching,omitempty"`
	// Unresolved is set, for good, once CheckDispatch finds Launching still
	// set: an earlier launch's outcome was never resolved, and its window
	// may be open whatever a later launch's host answers.
	Unresolved bool `json:"unresolved,omitempty"`
	// Ending is the operator's stop (EndStopped) or move (EndMoved) of a
	// refused dispatch (RefusedDispatch): the coordinator ends the attempt
	// EndRefused before its next launch, instead of launching it.
	Ending string `json:"ending,omitempty"`
}

// Update is immutable history; a resolution is a separate record.
type Update struct {
	Undo          string    `json:"undo,omitempty"`
	Reserved      string    `json:"reserved,omitempty"`
	Reason        string    `json:"reason,omitempty"`
	Told          bool      `json:"told,omitempty"` // the session it is for knew when it was written, so it wakes no one
	ID            int       `json:"id"`
	Item          string    `json:"item,omitempty"`
	Author        string    `json:"author"`
	At            time.Time `json:"at"`
	Kind          string    `json:"kind"`
	Body          string    `json:"body"`
	Recipient     string    `json:"recipient,omitempty"`
	ReplyTo       int       `json:"reply_to,omitempty"`
	RequiresReply bool      `json:"requires_reply,omitempty"`
	// Task is the task whose session asked a plan question.
	Task     string       `json:"task,omitempty"`
	Snapshot *Item        `json:"snapshot,omitempty"`
	Pin      *PinDecision `json:"pin,omitempty"`
	// Merge is a merge request's details; only merge-request updates carry it.
	Merge *MergeRequest `json:"merge,omitempty"`
	// Result is a merge or integration request's result line.
	Result string `json:"result,omitempty"`
	// Offers is the merge approval a question's ChoiceMergeHead grants, and
	// Approval the one a merge-approved update records (merge_approval.go).
	Offers   *MergeApproval `json:"offers,omitempty"`
	Approval *MergeApproval `json:"approval,omitempty"`
	// Pane is a pane answer's or message's post, and Quote the operator's
	// words a session's answered resolution rests on (answered.go).
	Pane  *PaneText  `json:"pane,omitempty"`
	Quote *PaneQuote `json:"quote,omitempty"`
	// About is what an assignment-notice points to (assignment_return.go).
	About *AssignmentNotice `json:"about,omitempty"`
	// Behind is how a merged update's PR merged while behind its base.
	Behind *MergedBehind `json:"behind,omitempty"`
	// Refresh is what a merge-turn update's refresh must test.
	Refresh *MergeRefresh `json:"refresh,omitempty"`
	// Evidence is what an integration request attests, or what the
	// coordinator verified when it integrated the request.
	Evidence *Evidence `json:"evidence,omitempty"`
	// Left is what a cleaned update says the session could not remove.
	Left string `json:"left,omitempty"`
	// Choices are a question's answers to pick from; Recommended, when set,
	// is the asker's pick, an index into Choices from 0; Class is its
	// hard-stop class (HardStopClasses). Only a question carries them.
	Choices     []string `json:"choices,omitempty"`
	Recommended *int     `json:"recommended,omitempty"`
	Class       string   `json:"class,omitempty"`
	// Host is the host a fleet question or a host notice (ClassHost) is
	// about. A fleet question has no item, so it holds no task or plan
	// (unreachable.go).
	Host string `json:"host,omitempty"`
	// Parts are an ask's or a say's message parts, when it was written with
	// them; PartsOf gives a renderer the parts of any message.
	Parts
}

// Request is the versioned command envelope shared by HTTP and the CLI.
type Request struct {
	Lender        string                 `json:"lender,omitempty"`
	RecordAfter   *RecordCursor          `json:"record_after,omitempty"`
	File          *InitiativeFileRequest `json:"file,omitempty"`
	Measure       *Measurement           `json:"measure,omitempty"`
	Search        *SearchRequest         `json:"search,omitempty"`
	Supersede     *SupersedeRequest      `json:"supersede,omitempty"`
	Resolution    *Resolution            `json:"resolution,omitempty"`
	SeenDecisions []int                  `json:"seen_decisions,omitempty"`
	Setting       *Setting               `json:"setting,omitempty"`
	Undo          string                 `json:"undo,omitempty"`
	Reserved      string                 `json:"reserved,omitempty"`
	DecisionWhy   string                 `json:"decision_why,omitempty"`
	FollowUp      *FollowUpRequest       `json:"follow_up,omitempty"`

	PlanVersion int    `json:"plan_version,omitempty"`
	Snapshot    string `json:"snapshot,omitempty"`
	Op          string `json:"op"`
	Key         string `json:"key,omitempty"`
	ID          string `json:"id,omitempty"`
	Version     int    `json:"version,omitempty"`
	// IDs name, in place of ID, the items a drop, reopen, delete or restore
	// changes together (changeOps).
	IDs           []string `json:"ids,omitempty"`
	Item          Item     `json:"item,omitempty"`
	PinReason     string   `json:"pin_reason,omitempty"`
	Body          string   `json:"body,omitempty"`
	Recipient     string   `json:"recipient,omitempty"`
	ReplyTo       int      `json:"reply_to,omitempty"`
	RequiresReply bool     `json:"requires_reply,omitempty"`
	After         int      `json:"after,omitempty"`
	// Set names the fields an edit of a plan or task changes (EditFields);
	// the others keep their value. Without it, Item replaces them all.
	Set []string `json:"set,omitempty"`
	// Before bounds decisions and a host's log to updates numbered below it; 0 is no bound.
	Before int `json:"before,omitempty"`
	// Waiting adds the plans that wait to start to a list with no ID: ps.
	// A server without it refuses the field instead of listing too little.
	Waiting bool   `json:"waiting,omitempty"`
	Attempt string `json:"attempt,omitempty"`
	State   string `json:"state,omitempty"`
	// Waiters are the tasks to wait for the one a running task adds (adding):
	// nil is each that waits for the adding task, and empty is none.
	Waiters []string `json:"waiters,omitzero"`
	// Merge is a merge-request's PR, head, method and verdict.
	Merge *MergeRequest `json:"merge,omitempty"`
	// Result is a merge-request's, an integrate-request's or a task-finish's (resultField).
	Result string `json:"result,omitempty"`
	// MergeHead is the head a merge-approve approves, or an ask offers to
	// (merge_approval.go); every other operation refuses it.
	MergeHead string `json:"merge_head,omitempty"`
	// Evidence is an integrate-request's, a plan's final merge-request's or
	// a final-release's; every other operation refuses it.
	Evidence *Evidence `json:"evidence,omitempty"`
	// Pane is how a pane-input post's prompt hook vouches for it.
	Pane *PaneInput `json:"pane,omitempty"`
	// Quote is the operator's words an answer or approval rests on (quoteField).
	Quote string `json:"quote,omitempty"`
	// Force ends what holds an override back (overrideField).
	Force bool `json:"force,omitempty"`
	// Move is only a task-move's destination, or a host-move's filter and consent.
	Move *MoveRequest `json:"move,omitempty"`
	// Choices, Recommended and Class are an ask's (Update); every other
	// operation refuses them.
	Choices     []string `json:"choices,omitempty"`
	Recommended *int     `json:"recommended,omitempty"`
	Class       string   `json:"class,omitempty"`
	// Parts are an ask's or a say's, in place of its body (partFields).
	Parts
	// Host is the host a coordinator's host notice is about (hostField).
	Host string `json:"host,omitempty"`
	// Rule is the placement rule that picked a claim's harness
	// (DispatchRules); every other operation refuses it.
	Rule string `json:"rule,omitempty"`
	// Incident is a recovery incident operation's (IncidentOps); every other
	// operation refuses it.
	Incident *IncidentRequest `json:"incident,omitempty"`
	// Transition is a recovery transition's (TransitionOps); every other
	// operation refuses it.
	Transition *Transition `json:"transition,omitempty"`
	// Outage is an outage-report's; every other operation refuses it.
	Outage  *OutageReport  `json:"outage,omitempty"`
	Balance *BalanceChange `json:"balance,omitempty"`
	// Upgrade is an upgrade op's; every other operation refuses it
	// (upgradeField).
	Upgrade *UpgradeRequest `json:"upgrade,omitempty"`
	// Review is a review-submit's round, and Disposition a
	// review-dispose's; every other operation refuses them (reviewFields).
	Review      *ReviewSubmission  `json:"review,omitempty"`
	Disposition *ReviewDisposition `json:"disposition,omitempty"`
	// Filter is the review-metrics read's or an export's selection; every
	// other operation refuses it (filterField).
	Filter *ReviewFilter `json:"filter,omitempty"`
	// Since is the timeline-floor read's inclusive completion cutoff, and with
	// Until the progress read's period.
	Since time.Time `json:"since,omitzero"`
	Until time.Time `json:"until,omitzero"`
	// Limit bounds the selected gate runs, coverage batches or repositories.
	Limit        int `json:"limit,omitempty"`
	QuietSeconds int `json:"quiet_seconds,omitempty"` // how long a host-quiet holds
	// Report selects gate-report or gate-adoption; every other operation refuses
	// it (reportFields).
	Report *GateReportRequest `json:"report,omitempty"`
	// ReportSettings are the settings a report-settings-change sets, by key;
	// every other operation refuses them (settingsField).
	ReportSettings map[string]string `json:"report_settings,omitempty"`
	// Observations is a gate-observations-submit's; every other operation
	// refuses it.
	Observations *ObservationUpload `json:"observations,omitempty"`
	// What an attach copies (sessionField), and an operation on a round (roundField), a page or a close (changeField) takes.
	Session *SessionSource    `json:"session,omitempty"`
	Round   *RoundRequest     `json:"round,omitempty"`
	Change  *InitiativeChange `json:"change,omitempty"`
	// Seen is LaunchSlot's, for a claim made in process: no client sets it, and
	// a replay under the same key may differ in it.
	Seen time.Time `json:"-"`
	// Assignment is an assignment-spawn's (assignmentField).
	Assignment *AssignmentRequest `json:"assignment,omitempty"`
	// Tree is an assignment-stop's of all below it, and WaitFor what an
	// assignment-wait names: assignments and question numbers.
	Tree    bool     `json:"tree,omitempty"`
	WaitFor []string `json:"wait_for,omitempty"`
	// Assist is an assist-start's or an assist-close's (assistField).
	Assist *AssistRequest `json:"assist,omitempty"`
}
