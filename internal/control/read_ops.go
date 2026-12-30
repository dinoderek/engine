package control

// readOps change no record: each runs on a view, beside the others.
var readOps = []string{"unattended-show", "decisions", "conversion-preview", "get", "list", "plan-view", "updates", "inbox", "attempts", "merge-queue", "session-view", "host-status", "host-log", OpHostQuietShow, "balance-show", "recovery-status", "overview", "summary", "plan-detail", "reviews", "timeline", "timeline-floor", "review-metrics", "review-export", "timeline-export", "archive-list", "archive-get", "gate-runs", "gate-report", "gate-adoption", OpProgress, OpStatus, OpFleetQueue, OpReportSettings, OpChangePreview, OpDeleted, OpInitiative, OpInitiatives, OpBrief, OpLoad, OpOutcomes, OpPage, OpFileGet, OpFileList, OpMeasureList, OpInitiativeSettings, OpAssists}
