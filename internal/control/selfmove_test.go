package control

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"net/http/httptest"
	"slices"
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
	if at.State != "ended" || at.Reason != EndMoved || at.MoveHost != "mac" || at.MoveHarness != "" || at.MovedBlind || !at.SelfMoved() {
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
		"its own host":    {nil, "devbox", 409, "already runs on host devbox"},
		"an unknown host": {nil, "attic", 400, "not in hosts.toml"},
		"no pass yet":     {fleetIs(func(f *HostStatus) { *f = HostStatus{} }), "mac", 409, "did not read host devbox"},
		"its host unread": {fleetIs(func(f *HostStatus) { f.Hosts[0].Unreachable = "ssh" }), "mac", 409, "did not read host devbox"},
		"mac unreachable": {fleetIs(func(f *HostStatus) { f.Hosts[1].Unreachable = "ssh" }), "mac", 409, "its host was not read"},
		"mac's runs":      {fleetIs(func(f *HostStatus) { f.Hosts[1].RunsError = "denied" }), "mac", 409, "its host was not read"},
		"mac paused since the pass": {func(t *testing.T, s Service, _ *HostStatus, _ Item, _ Actor) {
			call(t, s, op, Request{Op: "host-pause", ID: "mac"})
		}, "mac", 409, "its host is paused"},
		"mac unready": {fleetIs(func(f *HostStatus) { f.Hosts[1].Unready = "no working directory" }), "mac", 409, "not ready"},
		"mac unready for the repo": {fleetIs(func(f *HostStatus) {
			f.Hosts[1].Readiness = []HostReadiness{{Repo: "owner/demo", State: "unready", Detail: "gh is signed out"}}
		}), "mac", 409, "not ready for owner/demo: gh is signed out"},
		"mac upgrading": {func(t *testing.T, s Service, _ *HostStatus, _ Item, _ Actor) {
			edit(t, s.Store, func(tx *Tx) { tx.PutHost("mac", HostRecord{Upgrade: &UpgradeHold{Run: "u1"}}) })
		}, "mac", 409, "its host is paused"},
		"no harness on mac": {fleetIs(func(f *HostStatus) { f.Hosts[1].Harnesses = nil }), "mac", 409, "it runs no harness"},
		"no working harness on mac": {fleetIs(func(f *HostStatus) {
			f.Hosts[1].LaunchFaults = map[string]string{"claude": "exec format error"}
		}), "mac", 409, "it cannot launch claude: exec format error"},
		"a key put on the card since": {func(t *testing.T, s Service, _ *HostStatus, task Item, _ Actor) {
			editItem(t, s.Store, task.ID, func(i *Item) { i.APIKeyName, i.Harness = "k", "claude" })
		}, "mac", 409, "cannot move api key"},
		"signed out on mac": {fleetIs(func(f *HostStatus) { f.Hosts[1].SignedOut = []string{"claude"} }), "mac", 409, "claude is signed out there"},
		"a missing need":    {needs("linux", ""), "mac", 409, "lacks what the task requires: linux"},
		"a pinned harness":  {needs("", "codex"), "mac", 409, "does not run codex"},
		"a failed task": {func(t *testing.T, s Service, _ *HostStatus, task Item, _ Actor) {
			editItem(t, s.Store, task.ID, func(i *Item) { i.State = "failed" })
		}, "mac", 409, "has no work to move"},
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

// A host is refused for what bars this task, not for what a pass knows
// nothing of yet, another repo's failed check, another harness signed out or
// having no free slot now.
func TestAFullHostOrOneUnfitForOthersTakesTheTask(t *testing.T) {
	t.Parallel()
	s, fleet, task, worker := selfMovable(t)
	mac := &fleet.Hosts[1]
	mac.Slots, mac.FreeSlots = 2, 0
	mac.Harnesses, mac.SignedOut = []string{"codex", "claude"}, []string{"codex"}
	mac.Readiness = []HostReadiness{{Repo: "owner/other", State: "unready"}, {Repo: "owner/demo", State: "unknown"}}
	call(t, s, worker, moveSelf(task.ID, "mac"))
}

// A task on a named key moves itself only where that key is ready, a pause
// that spares named keys or its harness being signed out there aside.
func TestASessionOnANamedKeyMovesWhereItsKeyIsReady(t *testing.T) {
	t.Parallel()
	s, started := runningKeyed(t)
	key := APIKeyStatus{Name: "k", Harness: "codex"}
	mac := HostRow{Name: "spare", Harnesses: []string{"codex"}, SignedOut: []string{"codex"}, APIKeys: []APIKeyStatus{key}}
	s.Hosts = func() HostStatus { return HostStatus{At: s.now(), Hosts: []HostRow{{Name: "devbox"}, mac}} }
	runPlan(t, s, started.Item.Plan)
	editAttempt(t, s.Store, started.Attempt.ID, func(at *Attempt) { at.Branch = "engine/x" })
	worker := Actor{Name: started.Attempt.ID, Role: "worker", Attempt: started.Attempt.ID}
	_, err := s.Execute(worker, withKey(moveSelf(started.Item.ID, "spare")))
	if text := problemText(t, err, 409); !strings.Contains(text, "unready") {
		t.Fatalf("an unready key: %q", text)
	}
	mac.APIKeys[0].Ready = true
	edit(t, s.Store, func(tx *Tx) {
		h := tx.Host("spare")
		h.Paused, h.PauseSubscriptionsOnly = true, true
		tx.PutHost("spare", h)
	})
	call(t, s, worker, moveSelf(started.Item.ID, "spare"))
}

// shuttle is a task whose sessions move it between devbox and mac, on a
// clock that each step advances.
type shuttle struct {
	t    *testing.T
	s    Service
	task Item
	now  time.Time
}

func newShuttle(t *testing.T) (*shuttle, Actor) {
	t.Helper()
	s, _, task, worker := selfMovable(t)
	h := &shuttle{t: t, s: s, task: task, now: s.now()}
	h.s.Now = func() time.Time { h.now = h.now.Add(time.Second); return h.now }
	return h, worker
}

func (h *shuttle) start(host string) Actor {
	h.t.Helper()
	out := call(h.t, h.s, op, Request{Op: "claim", ID: h.task.ID, Body: host, State: "claude"})
	launched(h.t, h.s, out.Attempt.ID)
	editAttempt(h.t, h.s.Store, out.Attempt.ID, func(at *Attempt) { at.Branch, at.RunID = "engine/"+h.task.ID, "run-"+at.ID })
	return Actor{Name: out.Attempt.ID, Role: "worker", Attempt: out.Attempt.ID}
}

func (h *shuttle) says(text string) {
	h.t.Helper()
	call(h.t, h.s, op, Request{Op: "say", ID: h.task.ID, Body: text})
}

func (h *shuttle) refused(a Actor, host, want string) {
	h.t.Helper()
	_, err := h.s.Execute(a, withKey(moveSelf(h.task.ID, host)))
	if text := problemText(h.t, err, 409); !strings.Contains(text, want) || !strings.Contains(text, "ask the operator") {
		h.t.Fatalf("the move to %s: %q, want %q", host, text, want)
	}
}

// Two hosts never pass a task back and forth: a move back to one it
// ran on needs the operator's word, given after it left and lately. The word that asked for the first move does not count.
func TestASessionMovesBackOnlyAfterTheOperatorsLaterWord(t *testing.T) {
	t.Parallel()
	h, first := newShuttle(t)
	h.says("Move to the Mac")
	call(t, h.s, first, moveSelf(h.task.ID, "mac"))
	second := h.start("mac")
	const back = "ran on host devbox before"
	h.refused(second, "devbox", back)
	h.says("Go back to devbox")
	h.now = h.now.Add(askedWithin)
	h.refused(second, "devbox", back)
	h.says("Go back to devbox")
	call(t, h.s, second, moveSelf(h.task.ID, "devbox"))
	h.refused(h.start("devbox"), "mac", "ran on host mac before")
}

// A move back is barred however the task came back: moved by recovery, or
// placed again after a death or a loss that no move records.
func TestASessionMovesBackOnNoOtherReturnLeg(t *testing.T) {
	t.Parallel()
	for name, end := range map[string]func(h *shuttle, on Attempt){
		"recovery's move": func(h *shuttle, on Attempt) {
			call(h.t, h.s, coordinator, Request{Op: "recovery-move", ID: h.task.ID, Key: Secret(), Transition: &Transition{Attempt: on.ID, Run: on.RunID}})
		},
		"a death": func(h *shuttle, on Attempt) {
			editAttempt(h.t, h.s.Store, on.ID, func(at *Attempt) { at.State, at.Reason, at.Ended = "ended", EndVanished, h.s.now() })
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h, first := newShuttle(t)
			call(t, h.s, first, moveSelf(h.task.ID, "mac"))
			on := h.start("mac").Attempt
			h.says("Do try the Mac") // before it left: no word on going back
			end(h, mustSnapshot(t, h.s).Attempts[on])
			third := h.start("devbox")
			h.refused(third, "mac", "ran on host mac before")
			h.says("Try the Mac again")
			call(t, h.s, third, moveSelf(h.task.ID, "mac"))
		})
	}
}

// A dispatch that opened no window on a host is no run there.
func TestASessionMovesWhereItsTaskNeverStarted(t *testing.T) {
	t.Parallel()
	h, first := newShuttle(t)
	call(t, h.s, first, moveSelf(h.task.ID, "mac"))
	on := h.start("mac").Attempt
	editAttempt(t, h.s.Store, on, func(at *Attempt) {
		at.State, at.Reason, at.Ended, at.Window = "ended", EndVanished, h.s.now(), ""
	})
	call(t, h.s, h.start("devbox"), moveSelf(h.task.ID, "mac"))
}

// The operator's move off a host, naming another or none, still counts once a
// session, on their word, moved the task on to a third: that word does not
// also send it back. So does one recorded before its time was.
func TestASessionDoesNotReturnWhereTheOperatorMovedTheTaskFrom(t *testing.T) {
	t.Parallel()
	for name, r := range map[string]Request{
		"to a host":     {Op: "task-move", Move: &MoveRequest{Host: "mac"}},
		"to any other":  {Op: "task-move", Move: &MoveRequest{}},
		"with its host": {Op: "host-move", ID: "devbox", Move: &MoveRequest{}},
		"before times":  {Op: "task-move", Body: "old", Move: &MoveRequest{Host: "mac"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h, first := newShuttle(t)
			fleet := h.s.Hosts()
			fleet.Hosts = append(slices.Clone(fleet.Hosts), HostRow{Name: "third", Harnesses: []string{"claude"}})
			h.s.Hosts = func() HostStatus { return fleet }
			if r.ID == "" {
				r.ID = h.task.ID
			}
			call(t, h.s, op, r)
			if r.Body == "old" {
				editAttempt(t, h.s.Store, first.Attempt, func(at *Attempt) { at.OperatorMove = time.Time{} })
			}
			edit(t, h.s.Store, func(tx *Tx) { tx.PutHost("devbox", HostRecord{}) }) // moving a host's tasks pauses it
			second := h.start("mac")
			h.refused(second, "devbox", "the operator moved "+h.task.ID)
			h.refused(second, "third", "the operator moved "+h.task.ID)
			h.says("The third host will do")
			call(t, h.s, second, moveSelf(h.task.ID, "third"))
			h.refused(h.start("third"), "devbox", "ran on host devbox before")
		})
	}
}

// Text typed in the session's pane is the operator's word only when its
// prompt hook vouched for it: the session's credential can post any other.
func TestOnlyVouchedPaneTextLetsASessionMoveBack(t *testing.T) {
	t.Parallel()
	h, first := newShuttle(t)
	call(t, h.s, first, moveSelf(h.task.ID, "mac"))
	second := h.start("mac")
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	editAttempt(t, h.s.Store, second.Attempt, func(at *Attempt) { at.PaneKey = hex.EncodeToString(pub) })
	call(t, h.s, second, Request{Op: "pane-input", Key: Secret(), Body: "Go back to devbox"})
	call(t, h.s, second, vouched(priv, second.Attempt, "/compact", time.Time{}))
	h.refused(second, "devbox", "ran on host devbox before")
	call(t, h.s, second, vouched(priv, second.Attempt, "Go back to devbox", time.Time{}))
	call(t, h.s, second, moveSelf(h.task.ID, "devbox"))
}

// A session never undoes the operator's own move unasked, whether it came
// before the session's move was dispatched or after.
func TestASessionDoesNotUndoTheOperatorsMove(t *testing.T) {
	t.Parallel()
	for name, dispatched := range map[string]bool{"before its dispatch": false, "after it": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h, worker := newShuttle(t)
			h.says("Move to the Mac")
			call(t, h.s, worker, moveSelf(h.task.ID, "mac"))
			if dispatched {
				h.start("mac")
			}
			over := call(t, h.s, op, Request{Op: "task-move", ID: h.task.ID, Body: "Stay on devbox", Move: &MoveRequest{Host: "devbox"}})
			if over.Attempt.SelfMoved() || over.Attempt.MoveHost != "devbox" {
				t.Fatalf("the operator's move over the session's: %+v", over.Attempt)
			}
			if u := over.Updates[0]; !strings.Contains(u.Body, "the operator moved the task") || !strings.HasSuffix(u.Body, ". Why: Stay on devbox") {
				t.Errorf("its update: %q", u.Body)
			}
			again := h.start("devbox")
			h.refused(again, "mac", "the operator moved "+h.task.ID)
			h.says("The Mac is fine after all")
			call(t, h.s, again, moveSelf(h.task.ID, "mac"))
		})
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
	// The operator's undo does not take the lost reply away.
	call(t, s, op, Request{Op: "task-move", ID: target.ID, Move: &MoveRequest{Host: "devbox"}})
	if again, err = worker.Call(t.Context(), r); err != nil || again.Next != first.Next {
		t.Fatalf("the retry after an undo: %+v, %v", again, err)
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
