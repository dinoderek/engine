package control

import (
	"math/big"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// spawning is a spawn of an assignment for objective, which add changes.
func spawning(objective string, add ...func(*AssignmentRequest)) Request {
	q := AssignmentRequest{Role: RoleResearch, Objective: objective}
	for _, fn := range add {
		fn(&q)
	}
	return Request{Op: OpAssignmentSpawn, Assignment: &q, Key: Secret()}
}

func spawned(t *testing.T, s Service, a Actor, objective string, add ...func(*AssignmentRequest)) Assignment {
	t.Helper()
	return *call(t, s, a, spawning(objective, add...)).Assignment
}

// started claims as for a host, and is its session.
func started(t *testing.T, s Service, as Assignment) (Assignment, Actor) {
	t.Helper()
	out := call(t, s, coordinatorActor, Request{Op: OpAssignmentClaim, ID: as.ID, Version: as.Version, Body: "devbox", State: "claude"})
	a, err := s.Authenticate(out.Credential, "operator-secret")
	if err != nil || a.Role != "worker" || a.Attempt != out.Attempt.ID {
		t.Fatalf("the credential is %+v's: %v", a, err)
	}
	return *out.Assignment, a
}

// onIt is op on as, at its version, with body.
func onIt(op string, as Assignment, body string) Request {
	return Request{Op: op, ID: as.ID, Version: as.Version, Body: body}
}

// stepped is the assignment after r.
func stepped(t *testing.T, s Service, a Actor, r Request) Assignment {
	t.Helper()
	return *call(t, s, a, r).Assignment
}

func assignmentOf(t *testing.T, s Service, id string) Assignment {
	t.Helper()
	return *call(t, s, op, Request{Op: OpAssignmentGet, ID: id}).Assignment
}

// history are the kinds of the updates on id, oldest first.
func history(t *testing.T, s Service, id string) (out []string) {
	t.Helper()
	for _, u := range call(t, s, op, Request{Op: "updates", ID: id}).Updates {
		out = append(out, u.Kind)
	}
	return out
}

// The server says who asked, in which repository and under which assignment,
// whatever session asks.
func TestAnAssignmentsPlaceAndAncestryComeFromItsCallersSession(t *testing.T) {
	t.Parallel()
	w := newAccessWorld(t)
	_, w.executor = working(t, w.s, w.next)
	ungrouped, loose := working(t, w.s, w.single)
	for _, c := range []struct {
		by         Actor
		want       Requester
		initiative string
	}{
		{w.main, Requester{KindInitiative, w.in.ID, w.main.Attempt}, w.in.ID},
		{w.planning, Requester{"planning", w.idea.ID, w.planning.Attempt}, w.in.ID},
		{w.planner, Requester{"planner", w.ownerOf(t, w.planner), w.planner.Attempt}, w.in.ID},
		{w.executor, Requester{"executor", w.next.ID, w.executor.Attempt}, w.in.ID},
		{loose, Requester{"executor", ungrouped.ID, loose.Attempt}, ""},
	} {
		first := spawned(t, w.s, c.by, "Find out")
		if first.Requester != c.want || first.Repo != w.plan.Repo || first.Initiative != c.initiative || first.Parent != "" || first.Root != first.ID ||
			first.State != AssignmentQueued || first.Version != 1 || first.Attempt != "" {
			t.Errorf("asked for by %s: %+v", c.want.Kind, first)
		}
		// Its own session delegates again, and so does that one's.
		above := first
		for range 2 {
			_, a := started(t, w.s, above)
			child := spawned(t, w.s, a, "Find out more than "+above.ID, func(q *AssignmentRequest) { q.Role = RolePlanning })
			if want := (Requester{KindAssignment, above.ID, a.Attempt}); child.Requester != want || child.Parent != above.ID || child.Root != first.ID || child.Initiative != c.initiative {
				t.Errorf("a child of %s: %+v", above.ID, child)
			}
			above = child
		}
	}
}

// ownerOf is the item whose attempt a runs.
func (w *accessWorld) ownerOf(t *testing.T, a Actor) (id string) {
	t.Helper()
	inTx(t, w.s, func(tx *Tx) { id = executionOwner(tx, a).ID })
	return id
}

// A session places an assignment anywhere in its repository, and nowhere else.
func TestASpawnReachesAcrossGroupsAndNoRepository(t *testing.T) {
	t.Parallel()
	w := newAccessWorld(t)
	to := func(id string) func(*AssignmentRequest) {
		return func(q *AssignmentRequest) { q.Initiative = &id }
	}
	of := func(ids ...string) func(*AssignmentRequest) { return func(q *AssignmentRequest) { q.Work = ids } }
	far := spawned(t, w.s, op, "Elsewhere", to(w.far.ID))
	gone := newTask(t, w.s, w.plan.Repo, w.alone.ID)
	call(t, w.s, op, Request{Op: "delete", ID: gone.ID})
	for kind, a := range w.sessions() {
		first := spawned(t, w.s, a, "Compare", to("demo-goal-"+w.other.ID), of(strings.ToUpper(w.strange.ID), w.alone.ID, w.other.ID, w.strange.ID))
		if first.Initiative != w.other.ID || !slices.Equal(first.Work, []string{w.strange.ID, w.alone.ID, w.other.ID}) {
			t.Errorf("by the %s session: %+v", kind, first)
		}
		if got := spawned(t, w.s, a, "Follow up", to(""), of(strings.ToUpper(first.ID))); got.Initiative != "" || !slices.Equal(got.Work, []string{first.ID}) {
			t.Errorf("for an assignment, in no initiative, by the %s session: %+v", kind, got)
		}
		for name, c := range map[string]struct {
			add    func(*AssignmentRequest)
			status int
		}{
			"repository":              {func(q *AssignmentRequest) { q.Repo = w.farPlan.Repo }, 403},
			"repository by its slug":  {func(q *AssignmentRequest) { q.Repo = "owner/other" }, 403},
			"initiative":              {to(w.far.ID), 403},
			"task":                    {of(w.single.ID, w.farTask.ID), 403},
			"plan":                    {of(w.farPlan.ID), 403},
			"assignment":              {of(far.ID), 403},
			"unknown work":            {of("t999"), 403},
			"deleted work":            {of(gone.ID), 409},
			"repository as work":      {of(w.plan.Repo), 404},
			"plan as the initiative":  {to(w.alone.ID), 404},
			"more work than it takes": {of(w.manyTasks(t)...), 400},
			"role":                    {func(q *AssignmentRequest) { q.Role = "executor" }, 400},
			"no objective":            {func(q *AssignmentRequest) { q.Objective = " \n" }, 400},
			"long objective":          {func(q *AssignmentRequest) { q.Objective = strings.Repeat("x", objectiveMax+1) }, 400},
			"long constraints":        {func(q *AssignmentRequest) { q.Constraints = strings.Repeat("x", MaxRepairBody+1) }, 400},
		} {
			if got := refusedWith(t, w.s, a, spawning("No", c.add)); got != c.status {
				t.Errorf("another or a wrong %s by the %s session: HTTP %d, want %d", name, kind, got, c.status)
			}
		}
		for _, r := range []Request{{Op: OpAssignmentGet, ID: far.ID}, {Op: OpAssignmentList, ID: far.ID}, {Op: OpAssignmentList, ID: w.farPlan.Repo},
			{Op: OpAssignmentStop, ID: far.ID, Body: "No"}, {Op: OpAssignmentRetry, ID: far.ID, Version: 1}} {
			if got := refusedWith(t, w.s, a, r); got != 403 {
				t.Errorf("%s of another repository's assignment by the %s session: HTTP %d", r.Op, kind, got)
			}
		}
	}
	if got := assignmentOf(t, w.s, far.ID); !reflect.DeepEqual(got, far) {
		t.Errorf("a refused operation changed it: %+v", got)
	}
	reject(t, w.s, op, spawning("Nowhere"), 400)
	// Its number wraps around to far's in 64 bits.
	wraps := "s" + new(big.Int).Add(new(big.Int).Lsh(big.NewInt(1), 64), big.NewInt(int64(Number(far.ID)))).String()
	reject(t, w.s, op, Request{Op: OpAssignmentGet, ID: wraps}, 404)
	reject(t, w.s, op, spawning("By another name", to(w.far.ID), of(wraps)), 404)
	reject(t, w.s, op, spawning("Two places", to(w.far.ID), func(q *AssignmentRequest) { q.Repo = w.plan.Repo }), 400)
	reject(t, w.s, coordinatorActor, spawning("By no one", to(w.far.ID)), 403)
}

// manyTasks are more tasks than an assignment refers to.
func (w *accessWorld) manyTasks(t *testing.T) (out []string) {
	t.Helper()
	for range assignmentWorkMax + 1 {
		out = append(out, newTask(t, w.s, w.plan.Repo, w.alone.ID).ID)
	}
	return out
}

// An assignment goes through its states as its session reports them, each at
// the version read and each kept in its history.
func TestAnAssignmentRunsWaitsAndCompletes(t *testing.T) {
	t.Parallel()
	w := newAccessWorld(t)
	as := spawned(t, w.s, w.executor, "Find out", func(q *AssignmentRequest) {
		q.Collaborative, q.Deliverable, q.Constraints = true, "A page", "Read only"
	})
	if !as.Collaborative || as.Deliverable != "A page" || as.Constraints != "Read only" {
		t.Errorf("it is %+v", as)
	}
	reject(t, w.s, w.executor, Request{Op: OpAssignmentRetry, ID: as.ID, Version: 1}, 409)
	reject(t, w.s, coordinatorActor, Request{Op: OpAssignmentClaim, ID: as.ID, Version: 9, Body: "devbox", State: "claude"}, 409)
	reject(t, w.s, coordinatorActor, Request{Op: OpAssignmentClaim, ID: as.ID, Version: 1, Body: "devbox"}, 400)
	as, a := started(t, w.s, as)
	if as.State != AssignmentRunning || as.Attempt != a.Attempt {
		t.Fatalf("started: %+v", as)
	}
	inTx(t, w.s, func(tx *Tx) {
		if at := tx.attempt(a.Attempt); at.Item != as.ID || at.State != "dispatching" || at.Host != "devbox" || at.Harness != "claude" || len(tx.DispatchTokens(at.ID)) != 1 {
			t.Errorf("its attempt: %+v", at)
		}
	})
	reject(t, w.s, coordinatorActor, Request{Op: OpAssignmentClaim, ID: as.ID, Version: as.Version, Body: "devbox", State: "claude"}, 409)
	reject(t, w.s, a, Request{Op: OpAssignmentCheckpoint, ID: as.ID, Version: as.Version - 1, Body: "Stale"}, 409)
	reject(t, w.s, a, Request{Op: OpAssignmentCheckpoint, ID: as.ID, Version: as.Version}, 400)
	reject(t, w.s, a, Request{Op: OpAssignmentWait, ID: as.ID, Version: as.Version}, 400)
	reject(t, w.s, a, Request{Op: OpAssignmentResume, ID: as.ID, Version: as.Version}, 409)
	as = stepped(t, w.s, a, onIt(OpAssignmentCheckpoint, as, "Halfway"))
	as = stepped(t, w.s, a, onIt(OpAssignmentWait, as, "the other one"))
	if as.State != AssignmentWaiting || as.Reason != "the other one" || as.Checkpoint == nil || as.Checkpoint.Text != "Halfway" || as.Checkpoint.Attempt != a.Attempt {
		t.Errorf("waiting: %+v", as)
	}
	as = stepped(t, w.s, a, onIt(OpAssignmentResume, as, ""))
	if as.State != AssignmentRunning || as.Reason != "" {
		t.Errorf("resumed: %+v", as)
	}
	// Only its own session reports on it, not the one that asked.
	for kind, other := range w.sessions() {
		for _, name := range []string{OpAssignmentCheckpoint, OpAssignmentWait, OpAssignmentResume, OpAssignmentFinish, OpAssignmentFail} {
			r := Request{Op: name, ID: as.ID, Version: as.Version, Body: "Mine"}
			if name == OpAssignmentResume {
				r.Body = ""
			}
			if got := refusedWith(t, w.s, other, r); got != 403 {
				t.Errorf("%s by the %s session: HTTP %d", name, kind, got)
			}
		}
	}
	reject(t, w.s, op, Request{Op: OpAssignmentFinish, ID: as.ID, Version: as.Version, Body: "Mine"}, 403)
	as = stepped(t, w.s, a, onIt(OpAssignmentFinish, as, "It is so"))
	if as.State != AssignmentCompleted || as.Result == nil || as.Result.Text != "It is so" || as.EndedBy != a.Name || as.Ended.IsZero() {
		t.Errorf("completed: %+v", as)
	}
	for _, r := range []Request{{Op: OpAssignmentRetry, Version: as.Version}, {Op: OpAssignmentStop, Body: "Late"}} {
		r.ID = as.ID
		reject(t, w.s, w.executor, r, 409)
	}
	want := []string{OpAssignmentSpawn, OpAssignmentClaim, OpAssignmentCheckpoint, OpAssignmentWait, OpAssignmentResume, OpAssignmentFinish}
	if got := history(t, w.s, as.ID); !slices.Equal(got, want) {
		t.Errorf("its history is %v", got)
	}
}

// A failed assignment is tried again by a new attempt, which alone then
// reports on it. A stopped one is not.
func TestARetryReplacesAFailedExecution(t *testing.T) {
	t.Parallel()
	w := newAccessWorld(t)
	as, lost := started(t, w.s, spawned(t, w.s, w.main, "Find out"))
	as = stepped(t, w.s, lost, onIt(OpAssignmentCheckpoint, as, "Halfway"))
	as = stepped(t, w.s, coordinatorActor, onIt(OpAssignmentFail, as, "its window is gone"))
	if as.State != AssignmentFailed || as.Reason != "its window is gone" || as.EndedBy != coordinatorActor.Name {
		t.Fatalf("failed: %+v", as)
	}
	reject(t, w.s, coordinatorActor, Request{Op: OpAssignmentRetry, ID: as.ID, Version: as.Version}, 403)
	as = *call(t, w.s, w.planner, Request{Op: OpAssignmentRetry, ID: as.ID, Version: as.Version}).Assignment
	if as.State != AssignmentQueued || as.Reason != "" || !as.Ended.IsZero() || as.Checkpoint == nil {
		t.Errorf("queued again: %+v", as)
	}
	late := Request{Op: OpAssignmentFinish, ID: as.ID, Version: as.Version, Body: "Late"}
	reject(t, w.s, lost, late, 403)
	as, a := started(t, w.s, as)
	late.Version = as.Version
	reject(t, w.s, lost, late, 403)
	reject(t, w.s, lost, spawning("Forged"), 403)
	if a.Attempt == lost.Attempt {
		t.Error("the retry runs in the old attempt")
	}
	if got := call(t, w.s, op, Request{Op: OpAssignmentGet, ID: as.ID}); len(got.Attempts) != 2 || got.Attempts[0].Reason != EndAssignmentFailed {
		t.Errorf("its attempts: %+v", got.Attempts)
	}
	reject(t, w.s, w.main, Request{Op: OpAssignmentStop, ID: as.ID}, 400)
	reject(t, w.s, w.main, Request{Op: OpAssignmentStop, ID: as.ID, Version: as.Version - 1, Body: "Stale"}, 409)
	as = stepped(t, w.s, w.main, onIt(OpAssignmentStop, as, "No longer needed"))
	if as.State != AssignmentStopped || as.EndedBy != w.main.Name {
		t.Errorf("stopped: %+v", as)
	}
	late.Version = as.Version
	reject(t, w.s, a, late, 403)
	reject(t, w.s, w.main, Request{Op: OpAssignmentRetry, ID: as.ID, Version: as.Version}, 409)
	if got := assignmentOf(t, w.s, as.ID); !reflect.DeepEqual(got, as) {
		t.Errorf("a late report changed it: %+v", got)
	}
}

// A list has what its item asked for, holds or is for, a page at a time and
// without the long texts.
func TestAssignmentsAreListedByWhatTheyAreFor(t *testing.T) {
	t.Parallel()
	w := newAccessWorld(t)
	long := func(q *AssignmentRequest) { q.Constraints, q.Objective = "secret detail", "One\ntwo" }
	byTask := spawned(t, w.s, w.executor, "", long)
	_, a := started(t, w.s, byTask)
	child := spawned(t, w.s, a, "Child", func(q *AssignmentRequest) { none := ""; q.Initiative = &none })
	about := spawned(t, w.s, op, "About", func(q *AssignmentRequest) { q.Repo, q.Work = w.plan.Repo, []string{w.own.ID, byTask.ID, w.in.ID} })
	far := spawned(t, w.s, op, "Far", func(q *AssignmentRequest) { q.Repo = "other" })
	for _, c := range []struct {
		by   Actor
		r    Request
		want []string
	}{
		{op, Request{}, []string{byTask.ID, child.ID, about.ID, far.ID}},
		{w.main, Request{}, []string{byTask.ID, child.ID, about.ID}},
		{op, Request{ID: "owner/other"}, []string{far.ID}},
		{op, Request{ID: w.own.ID}, []string{byTask.ID, about.ID}},
		{op, Request{ID: strings.ToUpper(byTask.ID)}, []string{child.ID, about.ID}},
		{op, Request{ID: w.in.ID}, []string{byTask.ID, about.ID}},
		{op, Request{State: AssignmentRunning}, []string{byTask.ID}},
		{a, Request{ID: w.own.ID, State: AssignmentQueued}, []string{about.ID}},
		{op, Request{ID: w.plan.Repo, After: Number(byTask.ID)}, []string{child.ID, about.ID}},
		{op, Request{ID: w.single.ID}, nil},
	} {
		c.r.Op = OpAssignmentList
		var got []string
		for _, as := range call(t, w.s, c.by, c.r).Assignments {
			got = append(got, as.ID)
			if as.Constraints != "" || strings.Contains(as.Objective, "\n") {
				t.Errorf("a row holds %+v", as)
			}
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%+v lists %v, want %v", c.r, got, c.want)
		}
	}
	reject(t, w.s, op, Request{Op: OpAssignmentList, State: "todo"}, 400)
	reject(t, w.s, op, Request{Op: OpAssignmentList, ID: "t999"}, 404)
}
