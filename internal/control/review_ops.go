package control

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// reviewSkew is how far ahead of the server's clock a round's start may be:
// the reviewer's host keeps its own.
const reviewSkew = 5 * time.Minute

// reviewFields refuses a submission or a disposition on any other operation,
// and either operation without its own.
func reviewFields(r Request) error {
	switch {
	case r.Review != nil && r.Op != "review-submit", r.Disposition != nil && r.Op != "review-dispose":
		return problem(400, "only review-submit takes a review and only review-dispose a disposition")
	case r.Op == "review-submit" && r.Review == nil:
		return problem(400, "review-submit takes a review")
	case r.Op == "review-dispose" && r.Disposition == nil:
		return problem(400, "review-dispose takes a disposition")
	}
	return nil
}

// reviews runs a review operation: the reviewer's submit, the builder's
// dispositions, or the read by task.
func (s Service) reviews(tx *Tx, a Actor, r Request) (Response, error) {
	switch r.Op {
	case "review-submit":
		return s.submitReview(tx, a, r)
	case "review-dispose":
		return s.disposeReview(tx, a, r)
	}
	return readReviews(tx, a, r.ID)
}

// ownTask is the task id when it is the actor's own: only a task's current
// execution writes its review records.
func ownTask(tx *Tx, a Actor, id, what string) (Item, error) {
	item, ok := tx.Item(id)
	if a.Role != "worker" || !ok || item.Kind != "task" || item.Attempt != a.Attempt {
		return Item{}, problem(403, "only the task's execution can %s", what)
	}
	return item, nil
}

// submitReview stores a reviewer's round of the request's task. A round
// already stored under the same key is returned as stored, unless its
// findings are unparsed and this report's block parses: those findings then
// replace the unparsed ones, and nothing else changes.
func (s Service) submitReview(tx *Tx, a Actor, r Request) (Response, error) {
	task, err := ownTask(tx, a, r.ID, "submit its review rounds")
	if err != nil {
		return Response{}, err
	}
	sub := *r.Review
	sub.Attempt = cmp.Or(sub.Attempt, a.Attempt)
	if err = s.checkSubmission(a, sub); err != nil {
		return Response{}, err
	}
	verdict, err := ReportVerdict(sub.Report)
	if err != nil {
		return Response{}, problem(400, "%v", err)
	}
	found, parseErr := ReportFindings(sub.Report)
	if stored, ok := tx.ReviewKeyed(task.ID, sub.Attempt, sub.Round, sub.Head); ok {
		return resubmitReview(tx, stored, verdict, found, parseErr)
	}
	round := ReviewRound{ID: tx.NextID("v"), Repo: task.Repo, Plan: task.Plan, Task: task.ID, Attempt: sub.Attempt,
		Round: sub.Round, Reason: sub.Reason, Harness: sub.Harness, Model: sub.Model, Effort: sub.Effort,
		Started: sub.Started.UTC(), Finished: s.now(), Base: sub.Base, Head: sub.Head, Report: sub.Report, Verdict: verdict}
	setFindings(tx, &round, found, parseErr)
	tx.PutReview(round)
	return Response{Review: &round}, nil
}

// checkSubmission is what is wrong with a submission, or nil.
func (s Service) checkSubmission(a Actor, sub ReviewSubmission) error {
	switch {
	case sub.Attempt != a.Attempt:
		return problem(403, "a round is submitted by its own execution %s, not %s", a.Attempt, sub.Attempt)
	case sub.Round < 1:
		return problem(400, "the round is a number from 1")
	case !slices.Contains(ReviewReasons, sub.Reason):
		return problem(400, "the reason is one of %s", strings.Join(ReviewReasons, ", "))
	case strings.TrimSpace(sub.Harness) == "" || strings.TrimSpace(sub.Model) == "":
		return problem(400, "the reviewer's harness and model are required")
	case sub.Started.IsZero() || sub.Started.After(s.now().Add(reviewSkew)):
		return problem(400, "the start is the time the review began, not later than now")
	case !headRe.MatchString(sub.Base) || !headRe.MatchString(sub.Head):
		return problem(400, "the base and head are full 40-character commits")
	case len(sub.Report) > maxReport:
		return problem(400, "the report is %d bytes, over the %d-byte limit", len(sub.Report), maxReport)
	}
	return nil
}

// setFindings gives round the findings found, or marks them unparsed with
// what was wrong.
func setFindings(tx *Tx, round *ReviewRound, found []BlockFinding, parseErr error) {
	if parseErr != nil {
		round.FindingsState = FindingsUnparsed
		round.FindingsProblem = parseErr.Error() + "; fix the block and submit the round again with the same task, attempt, round and head"
		return
	}
	round.FindingsState, round.FindingsProblem, round.Findings = FindingsParsed, "", nil
	for i, f := range found {
		stored := Finding{ID: findingID(round.ID, i+1), Review: round.ID, Task: round.Task, BlockFinding: f}
		tx.PutFinding(stored)
		round.Findings = append(round.Findings, stored)
	}
}

// resubmitReview answers a submission of a key already stored.
func resubmitReview(tx *Tx, stored ReviewRound, verdict string, found []BlockFinding, parseErr error) (Response, error) {
	if stored.FindingsState == FindingsUnparsed {
		if parseErr == nil && verdict != stored.Verdict {
			return Response{}, problem(409, "round %s is stored with verdict %s, not %s", stored.ID, stored.Verdict, verdict)
		}
		setFindings(tx, &stored, found, parseErr)
		tx.PutReview(stored)
		return Response{Review: &stored}, nil
	}
	rounds := assembleReviews([]ReviewRound{stored}, tx.FindingsOf(stored.Task))
	return Response{Review: &rounds[0]}, nil
}

// disposeReview stores the builder's disposition of a round of its own
// task. The same disposition again changes nothing; one that only adds
// commits to the attestation adds them; any other is refused with the
// stored one shown.
func (s Service) disposeReview(tx *Tx, a Actor, r Request) (Response, error) {
	round, ok := tx.Review(r.ID)
	if !ok {
		return Response{}, problem(404, "unknown review round %s", r.ID)
	}
	if _, err := ownTask(tx, a, round.Task, "dispose of its review findings"); err != nil {
		return Response{}, err
	}
	if round.FindingsState != FindingsParsed {
		return Response{}, problem(409, "round %s's findings are unparsed: its reviewer must submit it again with a valid %s block", round.ID, FindingsBlock)
	}
	all := tx.FindingsOf(round.Task)
	d, err := checkDisposition(round, all, *r.Disposition)
	if err != nil {
		return Response{}, err
	}
	if round.Disposition == nil {
		d.Attempt, d.At = a.Attempt, s.now()
		round.Disposition = &d
		tx.PutReview(round)
	} else {
		merged, changed, err := extendDisposition(*round.Disposition, d)
		if err != nil {
			return Response{}, problem(409, "round %s already has a different disposition (%v): %s", round.ID, err, Encode(round.Disposition))
		}
		if changed {
			round.Disposition = &merged
			tx.PutReview(round)
		}
	}
	rounds := assembleReviews([]ReviewRound{round}, all)
	return Response{Review: &rounds[0]}, nil
}

// checkDisposition checks d against its round and the task's findings, and
// returns it with its findings in the round's order.
func checkDisposition(round ReviewRound, all []Finding, d ReviewDisposition) (ReviewDisposition, error) {
	if d.Attempt != "" || !d.At.IsZero() {
		return d, problem(400, "the server records a disposition's execution and time")
	}
	mine := map[string]Finding{}
	earlier := map[string]bool{}
	for _, f := range all {
		if f.Review == round.ID {
			mine[f.ID] = f
		} else if Number(f.Review) < Number(round.ID) {
			earlier[f.ID] = true
		}
	}
	seen := map[string]bool{}
	for _, fd := range d.Findings {
		if err := checkFindingDisposition(round, fd, mine, earlier, seen); err != nil {
			return d, err
		}
	}
	if len(seen) != len(mine) {
		return d, problem(400, "give each of round %s's %d findings one disposition", round.ID, len(mine))
	}
	d.Findings = append([]FindingDisposition{}, d.Findings...)
	sortDispositions(d.Findings)
	return d, checkAttestation(round, mine, d.Attestation)
}

func checkFindingDisposition(round ReviewRound, fd FindingDisposition, mine map[string]Finding, earlier, seen map[string]bool) error {
	switch {
	case mine[fd.Finding].ID == "":
		return problem(400, "%q is not a finding of round %s", fd.Finding, round.ID)
	case seen[fd.Finding]:
		return problem(400, "finding %s has more than one disposition", fd.Finding)
	case !slices.Contains(FindingDispositions, fd.Disposition):
		return problem(400, "finding %s's disposition is one of %s", fd.Finding, strings.Join(FindingDispositions, ", "))
	case fd.Disposition != "implemented" && strings.TrimSpace(fd.Reason) == "":
		return problem(400, "finding %s is %s: give the reason", fd.Finding, fd.Disposition)
	case fd.Earlier != "" && !earlier[fd.Earlier]:
		return problem(400, "finding %s's earlier finding %q is not a finding of an earlier round of %s", fd.Finding, fd.Earlier, round.Task)
	}
	seen[fd.Finding] = true
	return nil
}

// checkAttestation checks an attestation: only an approved round has one,
// and each commit is attested once, as one of its own optional findings, a
// refresh, or a later round.
func checkAttestation(round ReviewRound, mine map[string]Finding, at *Attestation) error {
	if at == nil {
		return nil
	}
	if round.Verdict != VerdictApproved {
		return problem(400, "only an approved round has an attestation; round %s's verdict is %s", round.ID, round.Verdict)
	}
	seen := map[string]bool{}
	for _, c := range at.Commits {
		if err := checkCommit(round, mine, c, seen); err != nil {
			return err
		}
	}
	return nil
}

func checkCommit(round ReviewRound, mine map[string]Finding, c AttestedCommit, seen map[string]bool) error {
	f := mine[c.Finding]
	switch {
	case !headRe.MatchString(c.SHA):
		return problem(400, "an attested commit is a full 40-character commit, not %q", c.SHA)
	case seen[c.SHA]:
		return problem(400, "commit %s is attested twice", c.SHA)
	case c.Covers == CoveredFinding && (f.Classification != FindingOptional || c.Round != 0):
		return problem(400, "commit %s covers %q, which is not an optional finding of round %s", c.SHA, c.Finding, round.ID)
	case c.Covers == CoveredRefresh && (c.Finding != "" || c.Round != 0):
		return problem(400, "commit %s is a refresh: it names no finding or round", c.SHA)
	case c.Covers == CoveredRound && (c.Round < 1 || c.Finding != ""):
		return problem(400, "commit %s covers a later round: give its number, and no finding", c.SHA)
	case !slices.Contains([]string{CoveredFinding, CoveredRefresh, CoveredRound}, c.Covers):
		return problem(400, "commit %s covers one of %s, %s or %s", c.SHA, CoveredFinding, CoveredRefresh, CoveredRound)
	}
	seen[c.SHA] = true
	return nil
}

// extendDisposition is stored with the commits next attests beyond it, and
// whether there were any. Next must repeat every finding's disposition and
// every attested commit as stored.
func extendDisposition(stored, next ReviewDisposition) (ReviewDisposition, bool, error) {
	if Encode(stored.Findings) != Encode(next.Findings) {
		return stored, false, errors.New("the findings' dispositions differ")
	}
	given := map[string]AttestedCommit{}
	for _, c := range commitsOf(next.Attestation) {
		given[c.SHA] = c
	}
	for _, c := range commitsOf(stored.Attestation) {
		if g, ok := given[c.SHA]; !ok || g != c {
			return stored, false, fmt.Errorf("the attestation leaves out or changes commit %s", c.SHA)
		}
		delete(given, c.SHA)
	}
	if len(given) == 0 {
		return stored, false, nil
	}
	out := stored
	out.Attestation = &Attestation{Commits: slices.Clone(commitsOf(stored.Attestation))}
	for _, c := range commitsOf(next.Attestation) {
		if _, added := given[c.SHA]; added {
			out.Attestation.Commits = append(out.Attestation.Commits, c)
		}
	}
	return out, true, nil
}

func commitsOf(at *Attestation) []AttestedCommit {
	if at == nil {
		return nil
	}
	return at.Commits
}

// readReviews is the reviews read: a task's rounds in order, each with its
// findings, their dispositions, and the round that followed it.
func readReviews(tx *Tx, a Actor, id string) (Response, error) {
	item, ok := tx.Item(id)
	if !ok || item.Kind != "task" {
		return Response{}, problem(404, "unknown task %s", id)
	}
	if !readable(tx, a, id) {
		return Response{}, problem(403, "item is outside this execution's read scope")
	}
	return Response{Reviews: assembleReviews(tx.ReviewsOf(id), tx.FindingsOf(id)), Audits: tx.ReviewAuditsOf(id)}, nil
}

// assembleReviews gives each round, in order, its findings with their
// dispositions and the round after it.
func assembleReviews(rounds []ReviewRound, findings []Finding) []ReviewRound {
	byRound := map[string][]Finding{}
	for _, f := range findings {
		byRound[f.Review] = append(byRound[f.Review], f)
	}
	out := make([]ReviewRound, 0, len(rounds))
	for i, r := range rounds {
		r.Findings = nil
		disposed := map[string]FindingDisposition{}
		if r.Disposition != nil {
			for _, fd := range r.Disposition.Findings {
				disposed[fd.Finding] = fd
			}
		}
		for _, f := range byRound[r.ID] {
			if fd, ok := disposed[f.ID]; ok {
				f.Disposition = &fd
			}
			r.Findings = append(r.Findings, f)
		}
		if i+1 < len(rounds) {
			n := rounds[i+1]
			r.Next = &ReviewFollow{ID: n.ID, Round: n.Round, Reason: n.Reason}
		}
		out = append(out, r)
	}
	return out
}

// findingPlace is a finding ID's round number and place in it, for ordering.
func findingPlace(id string) (int, int) {
	round, place, _ := strings.Cut(id, ".")
	n, _ := strconv.Atoi(place)
	return Number(round), n
}

func compareFindingIDs(a, b string) int {
	ra, pa := findingPlace(a)
	rb, pb := findingPlace(b)
	return cmp.Or(cmp.Compare(ra, rb), cmp.Compare(pa, pb))
}

func sortFindings(fs []Finding) {
	slices.SortFunc(fs, func(a, b Finding) int { return compareFindingIDs(a.ID, b.ID) })
}

func sortDispositions(ds []FindingDisposition) {
	slices.SortFunc(ds, func(a, b FindingDisposition) int { return compareFindingIDs(a.Finding, b.Finding) })
}
