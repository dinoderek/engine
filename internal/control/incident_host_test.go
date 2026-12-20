package control

import (
	"context"
	"errors"
	"testing"
)

// A move off a paused host, between a host intervention's intent and its
// apply, supersedes it: the host's pause itself is unchanged.
func TestAMoveOffAPausedHostSupersedesAnInterventionOnIt(t *testing.T) {
	t.Parallel()
	s := service(t)
	call(t, s, op, Request{Op: "host-pause", ID: "devbox"})
	inc := call(t, s, coord, Request{Op: "incident-open", Incident: &IncidentRequest{
		IncidentKey: IncidentKey{Class: "host", Cause: "unreachable", Host: "devbox", Generation: "tmux-1"}}}).Incident
	call(t, s, coord, incidentOp("incident-action", inc.ID, action("x1", "evacuate", "devbox")))
	call(t, s, op, Request{Op: "host-move", ID: "devbox", Move: &MoveRequest{Confirm: true}})
	_, err := s.Execute(coord, Request{Op: "incident-apply", ID: inc.ID, Key: Secret(), Incident: &IncidentRequest{Action: &RecoveryAction{Key: "x1"}}})
	var p *Problem
	if !errors.As(err, &p) || p.Reason != ReasonSuperseded {
		t.Fatalf("apply after a move: %v", err)
	}
}

// A host incident's intervention on the host is superseded by the operator's
// resume of it, as by a pause.
func TestAHostResumeBetweenIntentAndApplySupersedesTheIntervention(t *testing.T) {
	t.Parallel()
	s := service(t)
	call(t, s, op, Request{Op: "host-pause", ID: "devbox"})
	inc := call(t, s, coord, Request{Op: "incident-open", Incident: &IncidentRequest{
		IncidentKey: IncidentKey{Class: "host", Cause: "unreachable", Host: "devbox", Generation: "tmux-1"}}}).Incident
	call(t, s, coord, incidentOp("incident-action", inc.ID, action("x1", "evacuate", "devbox")))
	call(t, s, op, Request{Op: "host-resume", ID: "devbox"})
	_, err := s.Execute(coord, Request{Op: "incident-apply", ID: inc.ID, Key: Secret(), Incident: &IncidentRequest{Action: &RecoveryAction{Key: "x1"}}})
	var p *Problem
	if !errors.As(err, &p) || p.Reason != ReasonSuperseded {
		t.Fatalf("apply after a resume: %v", err)
	}
}

// An operator's answer to a fleet question about the target's host, given
// between intent and apply, supersedes the intervention; the host's later
// pause and moves too.
func TestAFleetAnswerOrAHostMoveBetweenIntentAndApplySupersedesTheIntervention(t *testing.T) {
	t.Parallel()
	for name, write := range map[string]func(t *testing.T, s Service, question int){
		"a fleet answer": func(t *testing.T, s Service, question int) {
			call(t, s, op, Request{Op: "reply", ReplyTo: question, Body: "Wait"})
		},
		"a host move": func(t *testing.T, s Service, _ int) {
			call(t, s, op, Request{Op: "host-move", ID: "devbox", Move: &MoveRequest{Confirm: true}})
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := service(t)
			task, _, at := running(t, s)
			call(t, s, op, Request{Op: "host-pause", ID: "devbox"})
			var question int
			edit(t, s.Store, func(tx *Tx) {
				u := tx.AppendUpdate(coord, Request{Recipient: "operator", RequiresReply: true}, "ask", "devbox is unreachable: wait or move?", s.now())
				rec := tx.Host("devbox")
				rec.Question, rec.Tasks, question = u.ID, []string{task.ID}, u.ID
				tx.PutHost("devbox", rec)
			})
			inc := opened(t, s, task.ID, at.ID).Incident
			call(t, s, coord, incidentOp("incident-action", inc.ID, action("x1", "move", task.ID)))
			host := call(t, s, coord, Request{Op: "incident-open", Incident: &IncidentRequest{
				IncidentKey: IncidentKey{Class: "host", Cause: "unreachable", Host: "devbox", Generation: "tmux-1"}}}).Incident
			write(t, s, question)
			_, err := s.Execute(coord, Request{Op: "incident-apply", ID: inc.ID, Key: Secret(), Incident: &IncidentRequest{Action: &RecoveryAction{Key: "x1"}}})
			var p *Problem
			if !errors.As(err, &p) || p.Reason != ReasonSuperseded {
				t.Fatalf("apply after %s: %v", name, err)
			}
			// The superseded intent no longer holds the host.
			call(t, s, coord, incidentOp("incident-action", host.ID, action("h1", "evacuate", "devbox")))
		})
	}
}

// A fleet answer given before a host intervention's intent leaves its apply
// alone; one given after supersedes it.
func TestAFleetAnswerSupersedesOnlyAHostInterventionItFollows(t *testing.T) {
	t.Parallel()
	s := service(t)
	var question int
	edit(t, s.Store, func(tx *Tx) {
		u := tx.AppendUpdate(coord, Request{Recipient: "operator", RequiresReply: true}, "ask", "devbox is unreachable: wait or move?", s.now())
		rec := tx.Host("devbox")
		rec.Question, question = u.ID, u.ID
		tx.PutHost("devbox", rec)
	})
	call(t, s, op, Request{Op: "reply", ReplyTo: question, Body: "Wait"})
	host := call(t, s, coord, Request{Op: "incident-open", Incident: &IncidentRequest{
		IncidentKey: IncidentKey{Class: "host", Cause: "unreachable", Host: "devbox", Generation: "tmux-1"}}}).Incident
	call(t, s, coord, incidentOp("incident-action", host.ID, action("h1", "unpause", "devbox")))
	call(t, s, coord, incidentOp("incident-apply", host.ID, named("h1")))
	call(t, s, coord, incidentOp("incident-verify", host.ID, IncidentRequest{Action: &RecoveryAction{Key: "h1", Status: ActionFailed}}))
	call(t, s, coord, incidentOp("incident-action", host.ID, action("h2", "evacuate", "devbox")))
	call(t, s, op, Request{Op: "reply", ReplyTo: question, Body: "Move after all"})
	_, err := s.Execute(coord, Request{Op: "incident-apply", ID: host.ID, Key: Secret(), Incident: &IncidentRequest{Action: &RecoveryAction{Key: "h2"}}})
	var p *Problem
	if !errors.As(err, &p) || p.Reason != ReasonSuperseded {
		t.Fatalf("apply after a later answer: %v", err)
	}
}

// An intervention on a host and one on an item there exclude each other, in
// either order; items on one host do not.
func TestAHostInterventionAndOneOnAnItemThereAreSerialised(t *testing.T) {
	t.Parallel()
	s := service(t)
	task, _, at := running(t, s)
	repo, plan := call(t, s, op, Request{Op: "get", ID: task.Repo}).Item, call(t, s, op, Request{Op: "get", ID: task.Plan}).Item
	other := newTask(t, s, repo.ID, plan.ID)
	_, claimed := dispatch(t, s, other)
	launched(t, s, claimed.Attempt.ID)
	host := call(t, s, coord, Request{Op: "incident-open", Incident: &IncidentRequest{
		IncidentKey: IncidentKey{Class: "host", Cause: "unreachable", Host: "devbox", Generation: "tmux-1"}}}).Incident
	first := opened(t, s, task.ID, at.ID).Incident
	second := opened(t, s, other.ID, claimed.Attempt.ID).Incident
	call(t, s, coord, incidentOp("incident-action", first.ID, action("x1", "restart", task.ID)))
	call(t, s, coord, incidentOp("incident-action", second.ID, action("y1", "restart", other.ID)))
	reject(t, s, coord, incidentOp("incident-action", host.ID, action("h1", "evacuate", "devbox")), 409)
	for _, inc := range []*Incident{first, second} {
		call(t, s, coord, incidentOp("incident-close", inc.ID, IncidentRequest{Reason: "recovered"}))
	}
	call(t, s, coord, incidentOp("incident-action", host.ID, action("h1", "evacuate", "devbox")))
	reject(t, s, coord, incidentOp("incident-action", opened(t, s, task.ID, "a-next").Incident.ID, action("x2", "restart", task.ID)), 409)
}

func TestChildIncidentsCorrelateUnderAFleetIncident(t *testing.T) {
	t.Parallel()
	s := service(t)
	task, _, at := running(t, s)
	fleet := call(t, s, coord, Request{Op: "incident-open", Incident: &IncidentRequest{
		IncidentKey: IncidentKey{Class: "host", Cause: "unreachable", Host: "devbox", Generation: "tmux-1"}}}).Incident
	child := call(t, s, coord, Request{Op: "incident-open", Incident: &IncidentRequest{
		IncidentKey: IncidentKey{Class: "death", Cause: "host-lost", Target: task.ID, Generation: at.ID}, Parent: fleet.ID}}).Incident
	if child.Parent != fleet.ID {
		t.Fatalf("child %+v", child)
	}
	escalated := call(t, s, coord, incidentOp("incident-escalate", fleet.ID, IncidentRequest{Reason: "devbox is unreachable"})).Incident
	if escalated.State != IncidentEscalated || escalated.Escalated.IsZero() {
		t.Fatalf("escalated %+v", escalated)
	}
	reject(t, s, coord, incidentOp("incident-escalate", fleet.ID, IncidentRequest{Reason: "again"}), 409)
	// A join keeps its parent.
	other := call(t, s, coord, Request{Op: "incident-open", Incident: &IncidentRequest{
		IncidentKey: IncidentKey{Class: "host", Cause: "tmux-lost", Host: "devbox", Generation: "tmux-1"}}}).Incident
	reject(t, s, coord, Request{Op: "incident-open", Incident: &IncidentRequest{
		IncidentKey: child.IncidentKey, Parent: other.ID}}, 409)
	// One level only: a parent is an open host incident, and only an incident
	// with a target has one.
	reject(t, s, coord, Request{Op: "incident-open", Incident: &IncidentRequest{
		IncidentKey: IncidentKey{Class: "host", Cause: "tmux-lost", Host: "devbox", Generation: "tmux-1"}, Parent: fleet.ID}}, 400)
	for _, parent := range []string{child.ID, "i999"} {
		reject(t, s, coord, Request{Op: "incident-open", Incident: &IncidentRequest{
			IncidentKey: IncidentKey{Class: "death", Cause: "other", Target: task.ID, Generation: at.ID}, Parent: parent}}, 409)
	}
	call(t, s, coord, incidentOp("incident-close", fleet.ID, IncidentRequest{Reason: "devbox answered"}))
	reject(t, s, coord, Request{Op: "incident-open", Incident: &IncidentRequest{
		IncidentKey: IncidentKey{Class: "death", Cause: "other", Target: task.ID, Generation: at.ID}, Parent: fleet.ID}}, 409)
	var under []Incident
	if err := s.Store.Read(context.Background(), func(tx *Tx) error { under = tx.IncidentsUnder(fleet.ID); return nil }); err != nil {
		t.Fatal(err)
	}
	if len(under) != 1 || under[0].ID != child.ID || under[0].State != IncidentOpen {
		t.Fatalf("children %+v", under)
	}
}
