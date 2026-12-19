package control

import (
	"reflect"
	"testing"
)

func TestReviewAuditClassifiesTheDeliveredCommitRange(t *testing.T) {
	t.Parallel()
	opt, refresh, fix, unchecked := sha('a'), sha('b'), sha('c'), sha('d')
	approved := ReviewRound{ID: "v1", Head: sha('1'), Round: 1, Reason: "initial", Verdict: "APPROVED",
		Disposition: &ReviewDisposition{Attestation: &Attestation{Commits: []AttestedCommit{
			{SHA: opt, Covers: CoveredFinding, Finding: "v1.1"},
			{SHA: refresh, Covers: CoveredRefresh},
			{SHA: fix, Covers: CoveredRound, Round: 2},
			{SHA: unchecked, Covers: CoveredRound, Round: 3},
		}}}}
	later := ReviewRound{ID: "v2", Head: fix, Round: 2, Reason: "gate-fix", Verdict: "APPROVED"}
	refused := ReviewRound{ID: "v3", Head: unchecked, Round: 3, Reason: "ci-fix", Verdict: "CHANGES_REQUESTED"}
	for _, tc := range []struct {
		name   string
		rounds []ReviewRound
		input  []string
		want   []AuditCommit
		status string
	}{
		{"all covered", []ReviewRound{approved, later}, []string{opt, refresh, fix},
			[]AuditCommit{{opt, CoveredFinding}, {refresh, CoveredRefresh}, {fix, CoveredRound}}, AuditCovered},
		{"uncovered", []ReviewRound{approved, later, refused}, []string{refresh, unchecked, sha('e')},
			[]AuditCommit{{refresh, CoveredRefresh}, {unchecked, ""}, {sha('e'), ""}}, AuditUncovered},
		{"scoped round absent", []ReviewRound{approved}, []string{fix}, []AuditCommit{{fix, ""}}, AuditUncovered},
		{"no review", nil, nil, nil, AuditNoReview},
		{"no approval", []ReviewRound{refused}, nil, nil, AuditNoApproval},
		{"only scoped approval", []ReviewRound{later}, nil, nil, AuditNoApproval},
		{"same head", []ReviewRound{approved}, nil, nil, AuditCovered},
	} {
		t.Run(tc.name, func(t *testing.T) {
			round, coverage := deliveryApproval(tc.rounds)
			audit := reviewAuditRecord{ReviewAudit: ReviewAudit{ReviewedHead: round.Head}, Coverage: coverage, NoReview: len(tc.rounds) == 0}
			audit.finish(AuditEvidence{Head: sha('e'), Landed: sha('f'), Commits: tc.input})
			if audit.Status != tc.status || !reflect.DeepEqual(audit.Commits, tc.want) {
				t.Fatalf("audit = %s %+v, want %s %+v", audit.Status, audit.Commits, tc.status, tc.want)
			}
		})
	}
}
