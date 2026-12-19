package control

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

func TestOnlyTheCoordinatorRunsTheIncidentOperations(t *testing.T) {
	t.Parallel()
	s := service(t)
	task, worker, at := running(t, s)
	inc := opened(t, s, task.ID, at.ID).Incident
	open := IncidentRequest{IncidentKey: IncidentKey{Class: "session", Cause: "idle", Target: task.ID, Generation: at.ID}}
	for _, name := range IncidentOps {
		r := incidentOp(name, inc.ID, open)
		reject(t, s, worker, r, 403)
		reject(t, s, op, r, 403)
		r.Incident = nil
		reject(t, s, coord, r, 400)
	}
	// Every other operation refuses an incident.
	reject(t, s, coord, Request{Op: "say", ID: task.ID, Body: "hi", Incident: &open}, 400)
	reject(t, s, worker, Request{Op: "state", ID: task.ID, State: "in-review", Incident: &open}, 400)
}

func TestIncidentOperationsRefuseWhatTheyCannotRecord(t *testing.T) {
	t.Parallel()
	s := service(t)
	task, _, at := running(t, s)
	inc := opened(t, s, task.ID, at.ID).Incident
	long := strings.Repeat("x", maxText+1)
	key := IncidentKey{Class: "session", Cause: "idle", Target: task.ID, Generation: at.ID}
	refs := make([]string, maxRefs+1)
	for i := range refs {
		refs[i] = "ref"
	}
	for name, c := range map[string]struct {
		r      Request
		status int
	}{
		"an open without a cause":   {Request{Op: "incident-open", Incident: &IncidentRequest{IncidentKey: IncidentKey{Class: "session", Target: task.ID}}}, 400},
		"an open without a subject": {Request{Op: "incident-open", Incident: &IncidentRequest{IncidentKey: IncidentKey{Class: "session", Cause: "idle"}}}, 400},
		"a target and a host":       {Request{Op: "incident-open", Incident: &IncidentRequest{IncidentKey: IncidentKey{Class: "session", Cause: "idle", Target: task.ID, Host: "devbox"}}}, 400},
		"a long identity":           {Request{Op: "incident-open", Incident: &IncidentRequest{IncidentKey: key, Run: strings.Repeat("r", maxID+1)}}, 400},
		"a long round key":          {incidentOp("incident-round-start", inc.ID, IncidentRequest{Round: &RecoveryRound{Key: strings.Repeat("k", maxID+1)}}), 400},
		"a long action key": {incidentOp("incident-action", inc.ID, IncidentRequest{Action: &RecoveryAction{
			Key: strings.Repeat("k", maxID+1), Action: "wake", Target: task.ID, Mode: "auto"}}), 400},
		"progress on a long subject": {Request{Op: "incident-progress", Incident: &IncidentRequest{
			IncidentKey: IncidentKey{Class: "host", Host: strings.Repeat("h", maxID+1)}, Reason: "ok"}}, 400},
		"an unknown target": {Request{Op: "incident-open", Incident: &IncidentRequest{IncidentKey: IncidentKey{Class: "session", Cause: "idle", Target: "t999"}}}, 404},
		"a long summary": {Request{Op: "incident-open", Incident: &IncidentRequest{IncidentKey: key,
			Evidence: &RecoveryEvidence{Summary: strings.Repeat("x", maxSummary+1)}}}, 400},
		"too many refs":         {Request{Op: "incident-open", Incident: &IncidentRequest{IncidentKey: key, Evidence: &RecoveryEvidence{Refs: refs}}}, 400},
		"an empty ref":          {Request{Op: "incident-open", Incident: &IncidentRequest{IncidentKey: key, Evidence: &RecoveryEvidence{Refs: []string{""}}}}, 400},
		"an unknown incident":   {incidentOp("incident-round-start", "i999", round("r1")), 404},
		"a stale version":       {Request{Op: "incident-round-start", ID: inc.ID, Version: inc.Version + 1, Incident: &IncidentRequest{Round: &RecoveryRound{Key: "r1"}}}, 409},
		"a round without a key": {incidentOp("incident-round-start", inc.ID, IncidentRequest{Round: &RecoveryRound{}}), 400},
		"an unknown round's end": {incidentOp("incident-round-end", inc.ID,
			IncidentRequest{Round: &RecoveryRound{Key: "r9", Outcome: "wake"}}), 404},
		"an end without an outcome": {incidentOp("incident-round-end", inc.ID, IncidentRequest{Round: &RecoveryRound{Key: "r9"}}), 400},
		"a long outcome":            {incidentOp("incident-round-end", inc.ID, IncidentRequest{Round: &RecoveryRound{Key: "r9", Outcome: long}}), 400},
		"an action without a mode": {incidentOp("incident-action", inc.ID,
			IncidentRequest{Action: &RecoveryAction{Key: "x1", Action: "wake", Target: task.ID}}), 400},
		"an action in an unknown round": {incidentOp("incident-action", inc.ID, IncidentRequest{Action: &RecoveryAction{
			Key: "x1", Round: "r9", Action: "wake", Target: task.ID, Mode: "auto"}}), 404},
		"a long reason": {incidentOp("incident-action", inc.ID, IncidentRequest{Action: &RecoveryAction{
			Key: "x1", Action: "wake", Target: task.ID, Mode: "auto", Reason: long}}), 400},
		"an apply without a key":     {incidentOp("incident-apply", inc.ID, IncidentRequest{}), 400},
		"an unknown action":          {incidentOp("incident-apply", inc.ID, named("x9")), 404},
		"an escalation saying none":  {incidentOp("incident-escalate", inc.ID, IncidentRequest{}), 400},
		"a long escalation":          {incidentOp("incident-escalate", inc.ID, IncidentRequest{Reason: long}), 400},
		"a close without a reason":   {incidentOp("incident-close", inc.ID, IncidentRequest{}), 400},
		"a long close reason":        {incidentOp("incident-close", inc.ID, IncidentRequest{Reason: long}), 400},
		"progress without a subject": {Request{Op: "incident-progress", Incident: &IncidentRequest{IncidentKey: IncidentKey{Class: "session"}, Reason: "ok"}}, 400},
		"progress on a target and a host": {Request{Op: "incident-progress", Incident: &IncidentRequest{
			IncidentKey: IncidentKey{Class: "session", Target: task.ID, Host: "devbox"}, Reason: "ok"}}, 400},
		"progress on an unknown item": {Request{Op: "incident-progress", Incident: &IncidentRequest{
			IncidentKey: IncidentKey{Class: "session", Target: "t999"}, Reason: "ok"}}, 404},
		"a long progress reason": {Request{Op: "incident-progress", Incident: &IncidentRequest{
			IncidentKey: IncidentKey{Class: "session", Target: task.ID}, Reason: long}}, 400},
	} {
		t.Run(name, func(t *testing.T) { reject(t, s, coord, c.r, c.status) })
	}
	// A running round holds the next; an action is verified only once
	// applied, and only as verified or failed.
	// A limit of zero allows none.
	none := round("r1")
	none.Limit = new(0)
	reject(t, s, coord, incidentOp("incident-round-start", inc.ID, none), 409)
	noAction := action("x0", "wake", task.ID)
	noAction.Limit = new(0)
	reject(t, s, coord, incidentOp("incident-action", inc.ID, noAction), 409)
	call(t, s, coord, incidentOp("incident-round-start", inc.ID, round("r1")))
	reject(t, s, coord, incidentOp("incident-round-start", inc.ID, round("r2")), 409)
	call(t, s, coord, incidentOp("incident-action", inc.ID, action("x1", "wake", task.ID)))
	// An action in flight leaves the round running.
	reject(t, s, coord, incidentOp("incident-round-start", inc.ID, round("r2")), 409)
	reject(t, s, coord, incidentOp("incident-verify", inc.ID, IncidentRequest{Action: &RecoveryAction{Key: "x1", Status: ActionVerified}}), 409)
	call(t, s, coord, incidentOp("incident-apply", inc.ID, named("x1")))
	reject(t, s, coord, incidentOp("incident-apply", inc.ID, named("x1")), 409)
	for _, status := range []string{"", ActionSuperseded} {
		reject(t, s, coord, incidentOp("incident-verify", inc.ID, IncidentRequest{Action: &RecoveryAction{Key: "x1", Status: status}}), 400)
	}
	reject(t, s, coord, incidentOp("incident-verify", inc.ID, IncidentRequest{Action: &RecoveryAction{Key: "x1", Status: ActionVerified, Result: long}}), 400)
}

func TestARepeatedObservationKeepsOnlyTheNewestReferences(t *testing.T) {
	t.Parallel()
	old := RecoveryEvidence{Summary: "first", Refs: make([]string, maxRefs)}
	for i := range old.Refs {
		old.Refs[i] = string(rune('a' + i))
	}
	got := joinEvidence(old, RecoveryEvidence{Refs: []string{"a", "new"}})
	if got.Summary != "first" || len(got.Refs) != maxRefs || got.Refs[maxRefs-2] != "a" || got.Refs[maxRefs-1] != "new" || got.Refs[0] != "c" {
		t.Fatalf("joined %+v", got)
	}
}

// A current database made before the incident tables were added gets them
// on open.
func TestOpenAddsTheIncidentTablesAMadeDatabaseLacks(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "db")
	s := openAt(t, path)
	if _, err := s.writer.Exec("DROP TABLE incidents; DROP TABLE recovery_budgets;"); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = openAt(t, path)
	var n int
	if err := s.writer.QueryRow("SELECT count(*) FROM sqlite_schema WHERE name IN ('incidents','recovery_budgets','incidents_open','incidents_state','incidents_parent','incidents_acting','incidents_acting_host')").Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 7 {
		t.Fatalf("a reopened database has %d of the incident tables and indexes", n)
	}
}

// The unique indexes refuse a second open incident under one key, or a second
// action in flight on one target, instead of replacing the first.
func TestAConflictingIncidentFailsItsWriteAndKeepsTheFirst(t *testing.T) {
	t.Parallel()
	s := service(t)
	task, _, at := running(t, s)
	first := opened(t, s, task.ID, at.ID).Incident
	first = call(t, s, coord, incidentOp("incident-action", first.ID, action("x1", "wake", task.ID))).Incident
	for name, dup := range map[string]Incident{
		"the same open key":         {ID: "i990", IncidentKey: first.IncidentKey},
		"the same target in flight": {ID: "i991", IncidentKey: IncidentKey{Class: "merge", Cause: "ci", Target: task.ID}, Actions: []RecoveryAction{{Key: "y", Target: task.ID, Status: ActionIntent}}},
	} {
		err := s.Store.Write(context.Background(), func(tx *Tx) error { tx.PutIncident(dup); return nil })
		if err == nil {
			t.Errorf("%s: the conflicting incident was written", name)
		}
	}
	if open := openIncidents(t, s.Store); len(open) != 1 || open[0].ID != first.ID || open[0].Version != first.Version {
		t.Fatalf("after the refused writes: %+v", open)
	}
}

// An incident records at most maxEntries rounds and as many actions.
func TestAnIncidentsRoundsAndActionsAreBounded(t *testing.T) {
	t.Parallel()
	s := service(t)
	task, _, at := running(t, s)
	inc := opened(t, s, task.ID, at.ID).Incident
	for i := range maxEntries {
		key := fmt.Sprintf("r%d", i)
		call(t, s, coord, incidentOp("incident-round-start", inc.ID, round(key)))
		call(t, s, coord, incidentOp("incident-round-end", inc.ID, IncidentRequest{Round: &RecoveryRound{Key: key, Outcome: "wait"}}))
		advice := action(fmt.Sprintf("x%d", i), "restart", task.ID)
		advice.Action.Mode = ModeAdvise
		call(t, s, coord, incidentOp("incident-action", inc.ID, advice))
	}
	reject(t, s, coord, incidentOp("incident-round-start", inc.ID, round("r-last")), 409)
	reject(t, s, coord, incidentOp("incident-action", inc.ID, action("x-last", "restart", task.ID)), 409)
}
