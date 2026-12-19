package control

import (
	"errors"
	"strings"
	"testing"
)

// disposed is a review-dispose of the round.
func disposed(round string, d ReviewDisposition) Request {
	return Request{Op: "review-dispose", ID: round, Disposition: &d}
}

// approvedWithOptional submits round 1, requesting changes with two
// findings, then round 2, approving with one optional finding, and returns
// both.
func approvedWithOptional(t *testing.T, s Service, task Item, a Actor) (ReviewRound, ReviewRound) {
	t.Helper()
	first := call(t, s, a, submitted(task.ID, 1, reviewHead, twoFindings)).Review
	r := submitted(task.ID, 2, sha('4'), fenced(VerdictApproved, `[{"classification": "optional", "file": "b.go", "explanation": "name", "fix": "rename"}]`))
	r.Review.Reason = "after-changes"
	second := call(t, s, a, r).Review
	return *first, *second
}

func TestADispositionIsStoredOnceAndShownOnEachFinding(t *testing.T) {
	t.Parallel()
	s, task, a, now := reviewing(t)
	first, _ := approvedWithOptional(t, s, task, a)
	d := ReviewDisposition{Findings: []FindingDisposition{
		{Finding: first.ID + ".2", Disposition: "deferred", Reason: "a later card"},
		{Finding: first.ID + ".1", Disposition: "implemented"},
	}}
	got := call(t, s, a, disposed(first.ID, d)).Review
	stored := got.Disposition
	if stored == nil || stored.Attempt != a.Attempt || !stored.At.Equal(*now) || stored.Findings[0].Finding != first.ID+".1" {
		t.Fatalf("disposition %s", Encode(got.Disposition))
	}
	if f := got.Findings; f[0].Disposition.Disposition != "implemented" || f[1].Disposition.Reason != "a later card" {
		t.Fatalf("findings %s", Encode(f))
	}
	// The same again, in any order, changes nothing.
	d.Findings[0], d.Findings[1] = d.Findings[1], d.Findings[0]
	if again := call(t, s, a, disposed(first.ID, d)).Review; Encode(again) != Encode(got) {
		t.Fatalf("a repeated disposition changed it: %s", Encode(again))
	}
	// Another is refused, showing the stored one.
	d.Findings[1].Disposition = "declined"
	_, err := s.Execute(a, withKey(disposed(first.ID, d)))
	if p, ok := errors.AsType[*Problem](err); !ok || p.Status != 409 || !strings.Contains(p.Message, `"disposition":"deferred"`) {
		t.Fatalf("a different disposition: %v", err)
	}
	read := call(t, s, op, Request{Op: "reviews", ID: task.ID}).Reviews[0]
	if Encode(read) != Encode(*withNext(got, read.Next)) {
		t.Fatalf("read back %s", Encode(read))
	}
}

func TestADispositionCoversEachFindingOfItsRound(t *testing.T) {
	t.Parallel()
	s, task, a, _ := reviewing(t)
	first, second := approvedWithOptional(t, s, task, a)
	both := func(edit func([]FindingDisposition)) Request {
		fds := []FindingDisposition{{Finding: first.ID + ".1", Disposition: "implemented"}, {Finding: first.ID + ".2", Disposition: "declined", Reason: "no"}}
		edit(fds)
		return disposed(first.ID, ReviewDisposition{Findings: fds})
	}
	other, b, _ := inReview(t, s, readTx(s).item(task.Repo), readTx(s).item(task.Plan))
	theirs := call(t, s, b, submitted(other.ID, 1, reviewHead, fenced(VerdictApproved, "[]"))).Review
	for name, c := range map[string]struct {
		r      Request
		actor  Actor
		status int
	}{
		"one left out":         {disposed(first.ID, ReviewDisposition{Findings: []FindingDisposition{{Finding: first.ID + ".1", Disposition: "implemented"}}}), a, 400},
		"twice":                {both(func(f []FindingDisposition) { f[1].Finding = first.ID + ".1" }), a, 400},
		"another round's":      {both(func(f []FindingDisposition) { f[1].Finding = second.ID + ".1" }), a, 400},
		"unknown disposition":  {both(func(f []FindingDisposition) { f[0].Disposition = "fixed" }), a, 400},
		"declined, no reason":  {both(func(f []FindingDisposition) { f[1].Reason = " " }), a, 400},
		"a later earlier":      {both(func(f []FindingDisposition) { f[0].Earlier = second.ID + ".1" }), a, 400},
		"its own as earlier":   {both(func(f []FindingDisposition) { f[0].Earlier = first.ID + ".2" }), a, 400},
		"server fields":        {disposed(first.ID, ReviewDisposition{Attempt: a.Attempt}), a, 400},
		"an attested change":   {withAttestation(both(func([]FindingDisposition) {})), a, 400},
		"unknown round":        {disposed("v999", ReviewDisposition{}), a, 404},
		"the operator":         {both(func([]FindingDisposition) {}), op, 403},
		"another execution":    {both(func([]FindingDisposition) {}), b, 403},
		"no disposition":       {Request{Op: "review-dispose", ID: first.ID}, a, 400},
		"another task's round": {disposed(theirs.ID, ReviewDisposition{Findings: []FindingDisposition{}}), a, 403},
	} {
		t.Run(name, func(t *testing.T) { reject(t, s, c.actor, c.r, c.status) })
	}
	// A finding raised in an earlier round names it.
	d := ReviewDisposition{Findings: []FindingDisposition{{Finding: second.ID + ".1", Disposition: "disputed", Reason: "naming is fine", Earlier: first.ID + ".2"}}}
	if got := call(t, s, a, disposed(second.ID, d)).Review; got.Findings[0].Disposition.Earlier != first.ID+".2" {
		t.Fatalf("earlier %s", Encode(got.Findings))
	}
}

func TestAnApprovedRoundsAttestationGrowsOnlyByNewCommits(t *testing.T) {
	t.Parallel()
	s, task, a, _ := reviewing(t)
	first, second := approvedWithOptional(t, s, task, a)
	optional := second.ID + ".1"
	fds := []FindingDisposition{{Finding: optional, Disposition: "implemented"}}
	att := func(commits ...AttestedCommit) Request {
		return disposed(second.ID, ReviewDisposition{Findings: fds, Attestation: &Attestation{Commits: commits}})
	}
	opt := AttestedCommit{SHA: sha('5'), Covers: CoveredFinding, Finding: optional}
	refresh := AttestedCommit{SHA: sha('6'), Covers: CoveredRefresh}
	later := AttestedCommit{SHA: sha('7'), Covers: CoveredRound, Round: 3}
	for name, c := range map[string]Request{
		"short sha":             att(AttestedCommit{SHA: "555", Covers: CoveredRefresh}),
		"twice":                 att(refresh, refresh),
		"unknown cover":         att(AttestedCommit{SHA: sha('5'), Covers: "rebase"}),
		"a must-fix finding":    att(AttestedCommit{SHA: sha('5'), Covers: CoveredFinding, Finding: first.ID + ".1"}),
		"an earlier optional":   att(AttestedCommit{SHA: sha('5'), Covers: CoveredFinding, Finding: first.ID + ".2"}),
		"a finding and a round": att(AttestedCommit{SHA: sha('5'), Covers: CoveredFinding, Finding: optional, Round: 3}),
		"a refresh's finding":   att(AttestedCommit{SHA: sha('6'), Covers: CoveredRefresh, Finding: optional}),
		"a round without one":   att(AttestedCommit{SHA: sha('7'), Covers: CoveredRound}),
		"a round's finding":     att(AttestedCommit{SHA: sha('7'), Covers: CoveredRound, Round: 3, Finding: optional}),
	} {
		t.Run(name, func(t *testing.T) { reject(t, s, a, c, 400) })
	}
	stored := call(t, s, a, att(opt)).Review.Disposition
	if Encode(stored.Attestation) != Encode(&Attestation{Commits: []AttestedCommit{opt}}) {
		t.Fatalf("attestation %s", Encode(stored))
	}
	// A refresh and a later round after it add to it; the stored commits
	// may come in any order.
	grown := call(t, s, a, att(refresh, opt, later)).Review.Disposition
	if Encode(grown.Attestation.Commits) != Encode([]AttestedCommit{opt, refresh, later}) || !grown.At.Equal(stored.At) {
		t.Fatalf("grown %s", Encode(grown))
	}
	if same := call(t, s, a, att(opt, refresh, later)).Review.Disposition; Encode(same) != Encode(grown) {
		t.Fatalf("a repeat changed it: %s", Encode(same))
	}
	// Leaving out or changing a stored commit, or another disposition, is
	// refused.
	reject(t, s, a, att(opt, later), 409)
	reject(t, s, a, att(opt, refresh, AttestedCommit{SHA: sha('7'), Covers: CoveredRound, Round: 4}), 409)
	reject(t, s, a, disposed(second.ID, ReviewDisposition{Findings: []FindingDisposition{{Finding: optional, Disposition: "deferred", Reason: "later"}},
		Attestation: grown.Attestation}), 409)
	// A disposition first stored without one gains it the same way.
	call(t, s, a, disposed(first.ID, ReviewDisposition{Findings: []FindingDisposition{
		{Finding: first.ID + ".1", Disposition: "implemented"}, {Finding: first.ID + ".2", Disposition: "implemented"}}}))
	r := submitted(task.ID, 3, sha('7'), fenced(VerdictApproved, "[]"))
	r.Review.Reason = "conflict-resolution"
	third := call(t, s, a, r).Review
	call(t, s, a, disposed(third.ID, ReviewDisposition{Findings: []FindingDisposition{}}))
	if got := call(t, s, a, disposed(third.ID, ReviewDisposition{Findings: []FindingDisposition{}, Attestation: &Attestation{Commits: []AttestedCommit{refresh}}})).Review; got.Disposition.Attestation == nil {
		t.Fatalf("the attestation was not added: %s", Encode(got))
	}
}

// withAttestation is r with an empty attestation.
func withAttestation(r Request) Request {
	r.Disposition.Attestation = &Attestation{}
	return r
}

func withKey(r Request) Request {
	r.Key = Secret()
	return r
}

func withNext(r *ReviewRound, next *ReviewFollow) *ReviewRound {
	out := *r
	out.Next = next
	return &out
}
