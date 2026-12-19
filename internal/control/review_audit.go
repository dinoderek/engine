package control

import (
	"fmt"
	"strconv"
	"time"
)

const (
	AuditMerged     = "merged"
	AuditIntegrated = "integrated"
	AuditDelivered  = "delivered"

	AuditPending    = "pending"
	AuditFailed     = "failed"
	AuditCovered    = "covered"
	AuditUncovered  = "uncovered"
	AuditNoReview   = "no-review"
	AuditNoApproval = "no-approval"

	SourceReviewAudit      = "review-audit"
	EventReviewAudited     = "review-audited"
	EventReviewAuditFailed = "review-audit-failed"
)

// ReviewAudit is the result for one delivery request. DeliveredHead is the
// source head that landed; LandedCommit is the commit on the target branch.
// For an integration they are the same. A failed audit remains due.
type ReviewAudit struct {
	Task          string        `json:"task"`
	Repo          string        `json:"repo"`
	Plan          string        `json:"plan"`
	Request       int           `json:"request"`
	Attempt       string        `json:"attempt"`
	Outcome       string        `json:"outcome"`
	At            time.Time     `json:"at"`
	PR            string        `json:"pr,omitempty"`
	Sync          bool          `json:"sync,omitempty"`
	Base          string        `json:"base,omitempty"`
	ValidatedHead string        `json:"validated_head"`
	DeliveredHead string        `json:"delivered_head,omitempty"`
	LandedCommit  string        `json:"landed_commit,omitempty"`
	Review        string        `json:"review,omitempty"`
	ReviewedHead  string        `json:"reviewed_head,omitempty"`
	Status        string        `json:"status"`
	Commits       []AuditCommit `json:"commits,omitempty"`
	Failures      int           `json:"failures,omitempty"`
	Failure       string        `json:"failure,omitempty"`
	Due           time.Time     `json:"due,omitzero"`
}

// AuditCommit is a commit in the delivery's range. Covers is the
// attestation category, empty when no attestation covers the commit.
type AuditCommit struct {
	SHA    string `json:"sha"`
	Covers string `json:"covers,omitempty"`
}

// AuditEvidence is the head, landed commit and range read on the host.
type AuditEvidence struct {
	Head, Landed string
	Commits      []string
}

type reviewAuditRecord struct {
	ReviewAudit
	// Freeze coverage at delivery so later rounds and dispositions cannot
	// change the result of a retry.
	Coverage map[string]string `json:"coverage,omitempty"`
	NoReview bool              `json:"no_review,omitempty"`
}

const reviewAuditSchema = `CREATE TABLE IF NOT EXISTS review_audits (
 task TEXT NOT NULL, request INTEGER NOT NULL, due TEXT, data TEXT NOT NULL,
 PRIMARY KEY(task, request)) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS review_audits_due ON review_audits(due) WHERE due IS NOT NULL;
`

// ReviewAuditsOf returns the task's audit results in request order,
// including pending and failed audits.
func (t *Tx) ReviewAuditsOf(task string) []ReviewAudit {
	return fetchAll[ReviewAudit](t, "SELECT data FROM review_audits WHERE task=? ORDER BY request", task)
}

// ReviewAuditsDue returns a bounded batch of audits due by now.
func (t *Tx) ReviewAuditsDue(now time.Time, limit int) []ReviewAudit {
	return fetchAll[ReviewAudit](t, "SELECT data FROM review_audits WHERE due<=? ORDER BY due, task, request LIMIT ?", now.UTC().Format(timeLayout), limit)
}

func (t *Tx) putReviewAudit(a reviewAuditRecord, replace bool) {
	t.mustWrite()
	var due any
	if !a.Due.IsZero() {
		due = a.Due.UTC().Format(timeLayout)
	}
	insert := "INSERT OR IGNORE"
	if replace {
		insert = "INSERT OR REPLACE"
	}
	t.exec(insert+" INTO review_audits(task,request,due,data) VALUES(?,?,?,?)", a.Task, a.Request, due, t.encode(a))
}

func (t *Tx) scheduleMergeAudit(task string, request int, at time.Time) {
	req, ok := t.Update(request)
	if !ok || req.Merge == nil {
		return
	}
	t.scheduleReviewAudit(ReviewAudit{Task: task, Request: request, At: at, Outcome: AuditMerged,
		PR: req.Merge.PR, ValidatedHead: req.Merge.Head})
}

func (t *Tx) scheduleReviewAudit(a ReviewAudit) {
	item := t.item(a.Task)
	req := t.update(a.Request)
	a.Repo, a.Plan, a.Attempt = item.Repo, item.Plan, req.Author
	a.Status, a.Due = AuditPending, a.At
	rounds := t.ReviewsOf(a.Task)
	review, coverage := deliveryApproval(rounds)
	a.Review, a.ReviewedHead = review.ID, review.Head
	t.putReviewAudit(reviewAuditRecord{ReviewAudit: a, Coverage: coverage, NoReview: len(rounds) == 0}, false)
}

// RecordReviewAudit settles the due audit, or schedules a retry. A repeated
// result for the same attempt has no effect.
func (s Service) RecordReviewAudit(due ReviewAudit, evidence AuditEvidence, failed bool) error {
	return s.write(func(tx *Tx) error {
		a, ok := fetch[reviewAuditRecord](tx, "SELECT data FROM review_audits WHERE task=? AND request=?", due.Task, due.Request)
		if !ok || a.Due.IsZero() || a.Failures != due.Failures {
			return nil
		}
		now := s.now()
		id := strconv.Itoa(a.Request)
		if failed || !headRe.MatchString(evidence.Head) || !headRe.MatchString(evidence.Landed) {
			a.Failures++
			a.Status, a.Failure = AuditFailed, "Could not read the delivered head or its commit history"
			a.Due = now.Add(min(time.Hour, time.Minute<<min(a.Failures-1, 6)))
			tx.AppendTimeline(TimelineEvent{Task: a.Task, Source: SourceReviewAudit, SourceID: fmt.Sprintf("%s/failed/%d", id, a.Failures),
				Kind: EventReviewAuditFailed, At: now, Attempt: a.Attempt, Detail: a.Failure})
		} else {
			a.finish(evidence)
			tx.AppendTimeline(TimelineEvent{Task: a.Task, Source: SourceReviewAudit, SourceID: id,
				Kind: EventReviewAudited, At: now, Attempt: a.Attempt, Detail: fmt.Sprintf("%s %s (validated %s): %s",
					a.Outcome, a.DeliveredHead, a.ValidatedHead, a.Status)})
		}
		tx.putReviewAudit(a, true)
		return nil
	})
}

func (a *reviewAuditRecord) finish(e AuditEvidence) {
	a.Due, a.Failure = time.Time{}, ""
	a.DeliveredHead, a.LandedCommit = e.Head, e.Landed
	switch {
	case a.NoReview:
		a.Status = AuditNoReview
	case a.ReviewedHead == "":
		a.Status = AuditNoApproval
	default:
		a.Status = AuditCovered
		for _, sha := range e.Commits {
			covers := a.Coverage[sha]
			if covers == "" {
				a.Status = AuditUncovered
			}
			a.Commits = append(a.Commits, AuditCommit{SHA: sha, Covers: covers})
		}
	}
	a.Coverage = nil
}

// deliveryApproval finds the latest whole-head approval. Scoped approvals
// cover commits via the whole-head round's attestation.
func deliveryApproval(rounds []ReviewRound) (ReviewRound, map[string]string) {
	for i := len(rounds) - 1; i >= 0; i-- {
		r := rounds[i]
		if r.Verdict == "APPROVED" && !scopedReview(r.Reason) {
			return r, auditCoverage(r, rounds[i+1:])
		}
	}
	return ReviewRound{}, nil
}

func scopedReview(reason string) bool {
	switch reason {
	case "conflict-resolution", "gate-fix", "ci-fix":
		return true
	}
	return false
}

func auditCoverage(approved ReviewRound, later []ReviewRound) map[string]string {
	if approved.Disposition == nil {
		return nil
	}
	scoped := make(map[int]bool)
	for _, r := range later {
		if r.Verdict == "APPROVED" && scopedReview(r.Reason) {
			scoped[r.Round] = true
		}
	}
	coverage := make(map[string]string)
	for _, c := range commitsOf(approved.Disposition.Attestation) {
		switch c.Covers {
		case CoveredFinding, CoveredRefresh:
			coverage[c.SHA] = c.Covers
		case CoveredRound:
			if scoped[c.Round] {
				coverage[c.SHA] = c.Covers
			}
		}
	}
	return coverage
}
