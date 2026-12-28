package control

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const moveWhy = "The fault shows only on macOS"

func moveSelf(id, host string) Request {
	return Request{Op: "task-move", ID: id, Body: moveWhy, Move: &MoveRequest{Host: host}}
}

// selfMovable is a coordinated task running on devbox, which a pass read
// beside mac: mac can take it.
func selfMovable(t *testing.T) (s Service, fleet *HostStatus, task Item, worker Actor) {
	t.Helper()
	s = service(t)
	fleet = &HostStatus{At: s.now(), Hosts: []HostRow{{Name: "devbox", Harnesses: []string{"claude"}, Capabilities: []string{"linux"}},
		{Name: "mac", Harnesses: []string{"claude"}, Capabilities: []string{"macos", "ios"}}}}
	s.Hosts = func() HostStatus { return *fleet }
	task, worker, _ = repairing(t, s)
	return s, fleet, task, worker
}

func TestASessionMovesItsOwnTask(t *testing.T) {
	t.Parallel()
	s, _, task, worker := selfMovable(t)
	call(t, s, worker, Request{Op: "state", ID: task.ID, Version: task.Version, State: "in-review", Item: Item{PR: good().PR}})
	call(t, s, worker, ready(task.ID, good()))
	out := call(t, s, worker, moveSelf(task.ID, "mac"))
	at := out.Attempt
	if at.State != "ended" || at.Reason != EndMoved || at.MoveHost != "mac" || at.MoveHarness != "" || at.MovedBlind || !at.SelfMoved {
		t.Fatalf("the moved attempt: %+v", at)
	}
	if out.Item.State != "in-review" || out.Item.Held {
		t.Fatalf("the moved task: %+v", out.Item)
	}
	if q := call(t, s, op, Request{Op: "merge-queue", ID: task.Repo}).Queue; len(q) != 1 || q[0].Task != task.ID {
		t.Errorf("the move lost the queue place: %+v", q)
	}
	if u := latestOf(t, s, task.ID, "execution-ended"); u.Author != worker.Name || !strings.Contains(u.Body, "its own session moved the task") || !strings.Contains(u.Body, moveWhy) {
		t.Errorf("its update: %+v", u)
	}
	n := notes(mustSnapshot(t, s), task.ID)
	if len(n) != 1 || n[0].Notice != NoticeSession || n[0].Next != "engine task move "+task.ID+" --host devbox" || !strings.Contains(n[0].Lead, "from devbox to mac") || !strings.Contains(n[0].Detail, moveWhy) {
		t.Fatalf("notices: %+v", n)
	}
	if !strings.Contains(out.Next, "End your turn") {
		t.Errorf("the reply does not say what to do next: %q", out.Next)
	}
	reject(t, s, worker, Request{Op: "say", ID: task.ID, Body: "still here"}, 403)
	reject(t, s, op, Request{Op: "claim", ID: task.ID, Body: "devbox", State: "claude"}, 409)
	if next := call(t, s, op, Request{Op: "claim", ID: task.ID, Body: "mac", State: "claude"}); next.Attempt.Host != "mac" || next.Item.State != "in-review" {
		t.Fatalf("its next dispatch: %+v, %+v", next.Attempt, next.Item)
	}
}

func TestASessionMovesNothingElse(t *testing.T) {
	t.Parallel()
	s, _, task, worker := selfMovable(t)
	sibling, _ := working(t, s, newTask(t, s, task.Repo, task.Plan))
	drafted := approvedPlan(t, s, task.Repo, "Drafted")
	planner, _ := dispatch(t, s, drafted)
	ended, endedBy := working(t, s, newTask(t, s, task.Repo, task.Plan))
	call(t, s, op, Request{Op: "task-stop", ID: ended.ID})
	with := func(change func(*Request)) Request {
		r := moveSelf(task.ID, "mac")
		change(&r)
		return r
	}
	for name, tt := range map[string]struct {
		a      Actor
		r      Request
		status int
	}{
		"another task of its plan": {worker, moveSelf(sibling.ID, "mac"), 403},
		"an unknown task":          {worker, moveSelf("t999", "mac"), 403},
		"its plan":                 {worker, moveSelf(task.Plan, "mac"), 403},
		"a planner's plan":         {planner, moveSelf(drafted.ID, "mac"), 403},
		"an ended attempt":         {endedBy, moveSelf(ended.ID, "mac"), 403},
		"the coordinator":          {coordinatorActor, moveSelf(task.ID, "mac"), 403},
		"every task of its host":   {worker, Request{Op: "host-move", ID: "devbox", Move: &MoveRequest{}}, 403},
		"another harness":          {worker, with(func(r *Request) { r.Move.Harness = "codex" }), 403},
		"a blind move":             {worker, with(func(r *Request) { r.Move.Confirm = true }), 403},
		"no destination":           {worker, with(func(r *Request) { r.Move = nil }), 400},
		"no host":                  {worker, with(func(r *Request) { r.Move.Host = "" }), 400},
		"no reason":                {worker, with(func(r *Request) { r.Body = " \n" }), 400},
		"a reason too long":        {worker, with(func(r *Request) { r.Body = strings.Repeat("é", DetailRunes+1) }), 400},
		"a stale version":          {worker, with(func(r *Request) { r.Version = task.Version - 1 }), 409},
	} {
		t.Run(name, func(t *testing.T) { reject(t, s, tt.a, tt.r, tt.status) })
	}
	unchanged(t, s, task)
	unchanged(t, s, sibling)
	if n := notes(mustSnapshot(t, s), task.ID); len(n) != 0 {
		t.Errorf("a refused move told the operator %+v", n)
	}
}

// A session keeps working where its move would lose a result or an answer,
// or leave its task with nowhere to start.
func TestASessionsMoveIsRefusedWhereItWouldStrandTheTask(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		prepare func(*testing.T, Service, *HostStatus, Item, Actor)
		host    string
		status  int
		want    string
	}{
		"its merge under way": {func(t *testing.T, s Service, _ *HostStatus, task Item, _ Actor) {
			edit(t, s.Store, func(tx *Tx) {
				tx.PutQueueEntry(QueueEntry{Task: task.ID, Repo: task.Repo, Request: 1, Phase: QueueCheck})
			})
		}, "mac", 409, "is being merged"},
		"its integration under way": {func(t *testing.T, s Service, _ *HostStatus, task Item, _ Actor) {
			editItem(t, s.Store, task.Plan, func(i *Item) { i.Integration = &Integration{Call: &BranchCall{Task: task.ID}} })
		}, "mac", 409, "is being integrated"},
		"its question open": {func(t *testing.T, s Service, _ *HostStatus, task Item, a Actor) {
			call(t, s, a, suggestion(task.ID))
		}, "mac", 409, "waits on the operator's answer; move it once"},
		"its launch in flight": {func(t *testing.T, s Service, _ *HostStatus, task Item, _ Actor) {
			editAttempt(t, s.Store, task.Attempt, func(at *Attempt) { at.State = "dispatching" })
		}, "mac", 409, "still in flight"},
		"no branch": {func(t *testing.T, s Service, _ *HostStatus, task Item, _ Actor) {
			editAttempt(t, s.Store, task.Attempt, func(at *Attempt) { at.Branch = "" })
		}, "mac", 409, "no recorded branch"},
		"a finished task": {func(t *testing.T, s Service, _ *HostStatus, task Item, _ Actor) {
			editItem(t, s.Store, task.ID, func(i *Item) { i.State = "done" })
		}, "mac", 409, "has no work to move"},
		"its plan stopped": {func(t *testing.T, s Service, _ *HostStatus, task Item, _ Actor) {
			call(t, s, op, Request{Op: "stop", ID: task.Plan})
		}, "mac", 409, "nothing would start the task again"},
		"its own host":     {nil, "devbox", 409, "already runs on host devbox"},
		"an unknown host":  {nil, "attic", 400, "not in hosts.toml"},
		"no pass yet":      {fleetIs(func(f *HostStatus) { *f = HostStatus{} }), "mac", 409, "did not read host devbox"},
		"its host unread":  {fleetIs(func(f *HostStatus) { f.Hosts[0].Unreachable = "ssh" }), "mac", 409, "did not read host devbox"},
		"mac unreachable":  {fleetIs(func(f *HostStatus) { f.Hosts[1].Unreachable = "ssh" }), "mac", 409, "it is unreachable"},
		"mac's runs":       {fleetIs(func(f *HostStatus) { f.Hosts[1].RunsError = "denied" }), "mac", 409, "could not be read"},
		"mac paused":       {fleetIs(func(f *HostStatus) { f.Hosts[1].Paused, f.Hosts[1].PauseSubscriptionsOnly = true, true }), "mac", 409, "it is paused"},
		"mac upgrading":    {fleetIs(func(f *HostStatus) { f.Hosts[1].Upgrade = &UpgradeHold{} }), "mac", 409, "an upgrade holds it"},
		"mac unready":      {fleetIs(func(f *HostStatus) { f.Hosts[1].Unready = "no working directory" }), "mac", 409, "no working directory"},
		"a missing need":   {needs("linux", ""), "mac", 409, "lacks what the task requires: linux"},
		"a pinned harness": {needs("", "codex"), "mac", 409, "does not run codex"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, fleet, task, worker := selfMovable(t)
			if tt.prepare != nil {
				tt.prepare(t, s, fleet, task, worker)
			}
			task = itemOf(t, s, task.ID)
			_, err := s.Execute(worker, withKey(moveSelf(task.ID, tt.host)))
			if text := problemText(t, err, tt.status); !strings.Contains(text, tt.want) {
				t.Errorf("refused with %q, want %q", text, tt.want)
			}
			unchanged(t, s, task)
		})
	}
}

func fleetIs(change func(*HostStatus)) func(*testing.T, Service, *HostStatus, Item, Actor) {
	return func(_ *testing.T, _ Service, f *HostStatus, _ Item, _ Actor) { change(f) }
}

// needs has the task's repo require capability, and the task pinned to
// harness.
func needs(capability, harness string) func(*testing.T, Service, *HostStatus, Item, Actor) {
	return func(t *testing.T, s Service, _ *HostStatus, task Item, _ Actor) {
		if capability != "" {
			editItem(t, s.Store, task.Repo, func(i *Item) { i.Requires = []string{capability} })
		}
		editItem(t, s.Store, task.ID, func(i *Item) { i.Harness = harness })
	}
}

// A full host is waited for, and a pause that spares named keys takes a
// session on one.
func TestAHostThatIsOnlyFullOrPausedForOthersStartsASession(t *testing.T) {
	t.Parallel()
	if why := (HostRow{Name: "mac", Slots: 2}).startsNone(false); why != "" {
		t.Errorf("a full host: %q", why)
	}
	paused := HostRow{Name: "mac", Paused: true, PauseSubscriptionsOnly: true}
	if keyed, plain := paused.startsNone(true), paused.startsNone(false); keyed != "" || plain == "" {
		t.Errorf("a pause of subscriptions: keyed %q, plain %q", keyed, plain)
	}
}

// Two hosts never pass a task back and forth: a move back to one that a
// session already moved it off needs the operator's recent word. The
// operator's own move needs none, and takes the session's over.
func TestASessionMovesBackOnlyAfterTheOperatorsWord(t *testing.T) {
	t.Parallel()
	s, _, task, worker := selfMovable(t)
	now := s.now()
	s.Now = func() time.Time { return now }
	first := call(t, s, worker, moveSelf(task.ID, "mac")).Attempt
	start := func(host string) Actor {
		t.Helper()
		out := call(t, s, op, Request{Op: "claim", ID: task.ID, Body: host, State: "claude"})
		launched(t, s, out.Attempt.ID)
		editAttempt(t, s.Store, out.Attempt.ID, func(at *Attempt) { at.Branch = "engine/" + task.ID })
		return Actor{Name: out.Attempt.ID, Role: "worker", Attempt: out.Attempt.ID}
	}
	second := start("mac")
	_, err := s.Execute(second, withKey(moveSelf(task.ID, "devbox")))
	if text := problemText(t, err, 409); !strings.Contains(text, "already moved it off host devbox") {
		t.Fatalf("the move back: %q", text)
	}
	call(t, s, op, Request{Op: "say", ID: task.ID, Body: "Go back to devbox"})
	now = now.Add(askedWithin + time.Minute)
	reject(t, s, second, moveSelf(task.ID, "devbox"), 409)
	call(t, s, op, Request{Op: "say", ID: task.ID, Body: "Go back to devbox"})
	call(t, s, second, moveSelf(task.ID, "devbox"))
	over := call(t, s, op, Request{Op: "task-move", ID: task.ID, Body: "Mac is right", Move: &MoveRequest{Host: "mac"}})
	if over.Attempt.SelfMoved || over.Attempt.MoveHost != "mac" || over.Attempt.ID == first.ID {
		t.Fatalf("the operator's move over the session's: %+v", over.Attempt)
	}
	if u := latestOf(t, s, task.ID, "moved"); !strings.Contains(u.Body, "the operator moved the task") || !strings.HasSuffix(u.Body, ". Why: Mac is right") {
		t.Errorf("its update: %q", u.Body)
	}
}

// The move revokes the credential its retry needs. The retry of a lost
// reply, over HTTP, still gets that reply, and nothing else is let through.
func TestARetriedSelfMoveReturnsItsFirstReply(t *testing.T) {
	t.Parallel()
	s, _, task, _ := selfMovable(t)
	target := newTask(t, s, task.Repo, task.Plan)
	out := call(t, s, op, Request{Op: "claim", ID: target.ID, Body: "devbox", State: "claude"})
	launched(t, s, out.Attempt.ID)
	editAttempt(t, s.Store, out.Attempt.ID, func(at *Attempt) { at.Branch = "engine/" + target.ID })
	server := httptest.NewServer(Handler(s, "operator-secret", nil))
	defer server.Close()
	worker := Client{URL: server.URL, Token: out.Credential}
	r := moveSelf(target.ID, "mac")
	r.Key = "move-1"
	first, err := worker.Call(t.Context(), r)
	if err != nil {
		t.Fatal(err)
	}
	before := len(mustSnapshot(t, s).Updates)
	again, err := worker.Call(t.Context(), r)
	if err != nil || again.Item.Version != first.Item.Version || again.Updates[0].ID != first.Updates[0].ID || again.Next != first.Next || first.Next == "" {
		t.Fatalf("the retry: %+v, %v", again, err)
	}
	if after := len(mustSnapshot(t, s).Updates); after != before {
		t.Errorf("the retry wrote %d updates", after-before)
	}
	elsewhere, fresh := moveSelf(target.ID, "spare"), r
	elsewhere.Key, fresh.Key = r.Key, Secret()
	for name, r := range map[string]Request{"another move under its key": elsewhere, "a new key": fresh, "a read": {Op: "get", ID: target.ID}} {
		_, err := worker.Call(t.Context(), r)
		if text := problemText(t, err, 403); !strings.Contains(text, "no longer active") {
			t.Errorf("%s: %s", name, text)
		}
	}
}
