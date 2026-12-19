package control

import (
	"strconv"
	"time"
)

// The reasons a review round runs.
var ReviewReasons = []string{"initial", "after-changes", "conflict-resolution", "gate-fix", "ci-fix"}

// The dispositions a builder gives a finding.
var FindingDispositions = []string{"implemented", "deferred", "declined", "disputed"}

// The findings states of a round: its report's findings block parsed, or
// not, in which case it has no findings until the reviewer resubmits.
const (
	FindingsParsed   = "parsed"
	FindingsUnparsed = "unparsed"
)

// The kinds of commit an attestation covers after an approved round's head.
const (
	CoveredFinding = "optional-finding"
	CoveredRefresh = "refresh"
	CoveredRound   = "round"
)

// maxReport is the most bytes a stored review report holds: small enough
// that a task's reviews read, which returns every round's report, holds
// about thirty full-length rounds within a response's limit (maxBody).
const maxReport = 64 << 10

// ReviewRound is one review round of a task, as its reviewer submitted it.
// Its key is Task, Attempt, Round and Head: a resubmission of the same key
// returns it as stored. Findings, Next and the findings' dispositions are
// filled in on read; the rest is stored.
type ReviewRound struct {
	ID      string `json:"id"`
	Repo    string `json:"repo"`
	Plan    string `json:"plan"`
	Task    string `json:"task"`
	Attempt string `json:"attempt"`
	Round   int    `json:"round"`
	// Reason is one of ReviewReasons.
	Reason  string `json:"reason"`
	Harness string `json:"harness"`
	Model   string `json:"model"`
	Effort  string `json:"effort,omitempty"`
	// Started is when the reviewer says it started; Finished is when the
	// server stored its first submission.
	Started  time.Time `json:"started"`
	Finished time.Time `json:"finished"`
	Base     string    `json:"base"`
	Head     string    `json:"head"`
	Report   string    `json:"report"`
	Verdict  string    `json:"verdict"`
	// FindingsState is FindingsParsed or FindingsUnparsed; FindingsProblem
	// says what was wrong with an unparsed block.
	FindingsState   string    `json:"findings_state"`
	FindingsProblem string    `json:"findings_problem,omitempty"`
	Findings        []Finding `json:"findings,omitempty"`
	// Disposition is the builder's record of what became of each finding.
	Disposition *ReviewDisposition `json:"disposition,omitempty"`
	// Next is, on read, the round that followed this one on the task.
	Next *ReviewFollow `json:"next,omitempty"`
}

// Finding is one stored finding of a round. Its ID is the round's ID, a
// dot, and its place in the round's findings block from 1, such as v12.3.
type Finding struct {
	ID     string `json:"id"`
	Review string `json:"review"`
	Task   string `json:"task"`
	BlockFinding
	// Disposition is, on read, the builder's disposition of it.
	Disposition *FindingDisposition `json:"disposition,omitempty"`
}

// ReviewFollow is the round that followed another on its task.
type ReviewFollow struct {
	ID     string `json:"id"`
	Round  int    `json:"round"`
	Reason string `json:"reason"`
}

// ReviewDisposition is the builder's record of one round: a disposition of
// each of its findings and, for an approved round, the attestation. Attempt
// and At are the server's: the execution that first stored it, and when.
type ReviewDisposition struct {
	Findings    []FindingDisposition `json:"findings"`
	Attestation *Attestation         `json:"attestation,omitempty"`
	Attempt     string               `json:"attempt,omitempty"`
	At          time.Time            `json:"at,omitzero"`
}

// FindingDisposition is what became of one finding: one of
// FindingDispositions, why, and the ID of the finding of an earlier round of
// the task that raised it first, if one did.
type FindingDisposition struct {
	Finding     string `json:"finding"`
	Disposition string `json:"disposition"`
	Reason      string `json:"reason,omitempty"`
	Earlier     string `json:"earlier,omitempty"`
}

// Attestation is what each commit after an approved round's head is.
type Attestation struct {
	Commits []AttestedCommit `json:"commits"`
}

// AttestedCommit is one commit after an approved round's head: an optional
// finding of that round (Finding), a clean refresh from the default branch,
// or work a later round of the task reviewed (Round, its number).
type AttestedCommit struct {
	SHA     string `json:"sha"`
	Covers  string `json:"covers"`
	Finding string `json:"finding,omitempty"`
	Round   int    `json:"round,omitempty"`
}

// ReviewSubmission is a review-submit's round, for the request's task.
type ReviewSubmission struct {
	Attempt string    `json:"attempt"`
	Round   int       `json:"round"`
	Reason  string    `json:"reason"`
	Harness string    `json:"harness"`
	Model   string    `json:"model"`
	Effort  string    `json:"effort,omitempty"`
	Started time.Time `json:"started"`
	Base    string    `json:"base"`
	Head    string    `json:"head"`
	Report  string    `json:"report"`
}

// reviewSchema creates the review tables when absent. A round's key is
// unique, and leads with its task, so it also answers the read by task.
// Neither table is ever swept.
const reviewSchema = `CREATE TABLE IF NOT EXISTS reviews (
 id TEXT PRIMARY KEY, task TEXT NOT NULL, attempt TEXT NOT NULL, round INTEGER NOT NULL, head TEXT NOT NULL,
 repo TEXT NOT NULL DEFAULT '', plan TEXT NOT NULL DEFAULT '', data TEXT NOT NULL);
CREATE UNIQUE INDEX IF NOT EXISTS reviews_key ON reviews(task, attempt, round, head);
CREATE TABLE IF NOT EXISTS findings (id TEXT PRIMARY KEY, review TEXT NOT NULL, task TEXT NOT NULL, data TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS findings_task ON findings(task);
`

// ReviewKeyed is the round stored under its key, if any.
func (t *Tx) ReviewKeyed(task, attempt string, round int, head string) (ReviewRound, bool) {
	return fetch[ReviewRound](t, "SELECT data FROM reviews WHERE task=? AND attempt=? AND round=? AND head=?", task, attempt, round, head)
}

// Review is the round with this ID.
func (t *Tx) Review(id string) (ReviewRound, bool) {
	return fetch[ReviewRound](t, "SELECT data FROM reviews WHERE id=?", id)
}

// ReviewsOf are the task's rounds, as stored, in the order they were first
// submitted.
func (t *Tx) ReviewsOf(task string) []ReviewRound {
	return fetchAll[ReviewRound](t, "SELECT data FROM reviews WHERE task=?"+byNumber, task)
}

// PutReview stores the round under its ID, without its findings.
func (t *Tx) PutReview(r ReviewRound) {
	t.mustWrite()
	r.Findings, r.Next = nil, nil
	t.exec("INSERT OR REPLACE INTO reviews(id,task,attempt,round,head,repo,plan,data) VALUES(?,?,?,?,?,?,?,?)",
		r.ID, r.Task, r.Attempt, r.Round, r.Head, r.Repo, r.Plan, t.encode(r))
}

// FindingsOf are the task's findings, by round and place in the round.
func (t *Tx) FindingsOf(task string) []Finding {
	out := fetchAll[Finding](t, "SELECT data FROM findings WHERE task=?", task)
	sortFindings(out)
	return out
}

// PutFinding stores a finding under its ID, without its disposition.
func (t *Tx) PutFinding(f Finding) {
	t.mustWrite()
	f.Disposition = nil
	t.exec("INSERT OR REPLACE INTO findings(id,review,task,data) VALUES(?,?,?,?)", f.ID, f.Review, f.Task, t.encode(f))
}

// findingID is the ID of the n-th finding, from 1, of round.
func findingID(round string, n int) string { return round + "." + strconv.Itoa(n) }
