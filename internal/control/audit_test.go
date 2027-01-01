package control

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
)

// accessLog is what the server's log holds of sessions' activity.
type accessLog struct {
	mu    sync.Mutex
	lines []string
}

func (l *accessLog) logf(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, fmt.Sprintf(format, args...))
}

// taken are the lines since the last call, each checked to be one line.
func (l *accessLog) taken(t *testing.T) (out []accessLine) {
	t.Helper()
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, text := range l.lines {
		body, ok := strings.CutPrefix(text, accessMark+" ")
		var line accessLine
		if !ok || strings.Contains(text, "\n") || json.Unmarshal([]byte(body), &line) != nil {
			t.Fatalf("not a line of the access log: %q", text)
		}
		out = append(out, line)
	}
	l.lines = nil
	return out
}

func auditedWorld(t *testing.T) (*accessWorld, *accessLog) {
	t.Helper()
	w, l := newAccessWorld(t), &accessLog{}
	w.s.Logf = l.logf
	return w, l
}

// one is the only line of what do did.
func (l *accessLog) one(t *testing.T, do func()) accessLine {
	t.Helper()
	l.taken(t)
	do()
	got := l.taken(t)
	if len(got) != 1 {
		t.Fatalf("logged %d lines, want one: %+v", len(got), got)
	}
	return got[0]
}

func TestALineSaysWhoseWorkASessionTouched(t *testing.T) {
	t.Parallel()
	w, l := auditedWorld(t)
	home := map[string]accessLine{}
	for role, a := range map[string]Actor{KindInitiative: w.main, "planning": w.planning, "planner": w.planner, "executor": w.executor} {
		var at Attempt
		inTx(t, w.s, func(tx *Tx) { at = tx.attempt(a.Attempt) })
		home[role] = accessLine{Attempt: a.Attempt, Role: role, Item: at.Item, Repo: w.plan.Repo, Initiative: w.in.ID}
	}
	for role, plan := range map[string]string{"planning": w.idea.ID, "planner": home["planner"].Item, "executor": w.plan.ID} {
		h := home[role]
		h.Plan = plan
		if role == "planning" {
			h.Item = plan
		}
		home[role] = h
	}
	near, strange := accessTarget{"item", w.near.ID, w.sibling.ID, w.in.ID, relationPlan, ""}, accessTarget{"item", w.strange.ID, w.cross.ID, w.other.ID, relationInitiative, ""}
	single, far := accessTarget{"item", w.single.ID, w.alone.ID, "", relationUngrouped, ""}, accessTarget{"item", w.farTask.ID, w.farPlan.ID, "", relationRepository, ""}
	for role, a := range map[string]Actor{KindInitiative: w.main, "planning": w.planning, "planner": w.planner, "executor": w.executor} {
		for _, c := range []struct {
			r      Request
			target accessTarget
			result string
			status int
		}{
			{Request{Op: "get", ID: w.near.ID}, near, accessDone, 0},
			{Request{Op: "get", ID: itemOf(t, w.s, w.strange.ID).Name}, strange, accessDone, 0},
			{Request{Op: "timeline", ID: w.single.ID}, single, accessDone, 0},
			{Request{Op: "get", ID: w.farTask.ID}, far, accessRefused, 403},
			{Request{Op: "delete", ID: w.single.ID, Version: 1}, single, accessRefused, 403},
			{Request{Op: "overturn", ID: w.strange.ID}, strange, accessRefused, 403},
			// Refused before its name is resolved.
			{Request{Op: "restore", ID: itemOf(t, w.s, w.strange.ID).Name}, strange, accessRefused, 403},
			{Request{Op: "restore", ID: strings.ToUpper(w.strange.ID)}, strange, accessRefused, 403},
		} {
			if role == KindInitiative && c.target == near {
				continue // its own
			}
			got := l.one(t, func() {
				if status := refusedWith(t, w.s, a, c.r); status != c.status {
					t.Fatalf("%s by %s: HTTP %d", c.r.Op, role, status)
				}
			})
			want := home[role]
			want.At, want.Op, want.Access, want.Result, want.Status = w.s.now(), c.r.Op, accessByOp[c.r.Op], c.result, c.status
			want.Targets, want.Request = []accessTarget{c.target}, got.Request
			if Encode(got) != Encode(want) || (got.Request != "") != (want.Access != accessRead) {
				t.Errorf("logged\n %s\nwant\n %s", Encode(got), Encode(want))
			}
		}
	}
}

// What stays in the session's group, or finds nothing, leaves no line, nor
// does anyone but a session.
func TestOwnWorkAndEmptyPollsAreNotLogged(t *testing.T) {
	t.Parallel()
	w, l := auditedWorld(t)
	newest := 0
	inTx(t, w.s, func(tx *Tx) { newest = tx.NewestUpdate() })
	for _, r := range []Request{{Op: "get", ID: w.own.ID}, {Op: "get", ID: w.next.ID}, {Op: "plan-view", ID: w.plan.ID}, {Op: "get", ID: w.plan.Repo},
		{Op: "updates", After: newest}, {Op: OpBrief, ID: w.in.ID}, {Op: "list", State: "task", ID: w.plan.ID}, {Op: "merge-queue", ID: w.plan.Repo}, {Op: "say", ID: w.own.ID, Body: "Halfway"}} {
		call(t, w.s, w.executor, r)
	}
	for _, id := range []string{w.near.ID, w.plan.ID, w.idea.ID} {
		call(t, w.s, w.main, Request{Op: "get", ID: id})
	}
	refusedWith(t, w.s, w.executor, Request{Op: "say", ID: w.own.ID}) // a mistake on its own work
	for _, a := range []Actor{op, {Name: "coordinator", Role: "coordinator"}} {
		call(t, w.s, a, Request{Op: "get", ID: w.strange.ID})
		call(t, w.s, a, Request{Op: "updates"})
	}
	if got := l.taken(t); len(got) != 0 {
		t.Errorf("logged %s", Encode(got))
	}
}

// A write is logged once it is committed, a retry as a replay of it, and a
// refusal as one, over the server's own API.
func TestAWriteIsLoggedByWhatItCameTo(t *testing.T) {
	t.Parallel()
	w, l := auditedWorld(t)
	server := httptest.NewServer(Handler(w.s, "operator-secret", t.Logf))
	t.Cleanup(server.Close)
	token := Secret()
	storeWrite(t, w.s, func(tx *Tx) { tx.PutCredential(digest([]byte(token)), w.main) })
	c := Client{URL: server.URL, Token: token}
	said := Request{Op: "say", ID: w.single.ID, Body: "Use the new parser", Key: "one-key"}
	send := func(r Request) func() { return func() { _, _ = c.Call(t.Context(), r) } }

	first := l.one(t, send(said))
	if first.Result != accessCommitted || first.Attempt != w.main.Attempt || first.Request == "" || first.Targets[0].Relation != relationUngrouped {
		t.Fatalf("the write: %+v", first)
	}
	thread := call(t, w.s, op, Request{Op: "updates", ID: w.single.ID}).Updates
	// The line leads to the change it made.
	if last := thread[len(thread)-1]; last.Author != first.Attempt || last.Body != said.Body {
		t.Errorf("the item's last update: %+v", last)
	}
	again := l.one(t, send(said))
	if again.Result != accessReplayed || again.Request != first.Request {
		t.Errorf("the retry: %+v", again)
	}
	other := said
	other.Body = "Something else"
	if got := l.one(t, send(other)); got.Result != accessRefused || got.Status != 409 || got.Request != first.Request {
		t.Errorf("the key used again: %+v", got)
	}
	if got := l.one(t, send(Request{Op: "task-stop", ID: w.single.ID, Body: "x", Key: "k2"})); got.Result != accessRefused || got.Status != 409 {
		t.Errorf("a refused stop: %+v", got)
	}
	if now := call(t, w.s, op, Request{Op: "updates", ID: w.single.ID}).Updates; len(now) != len(thread) {
		t.Errorf("a retry or a refusal wrote %d updates", len(now)-len(thread))
	}
	if held := itemOf(t, w.s, w.single.ID).Held; held {
		t.Error("the refused stop held the task")
	}
}

// A write whose transaction fails is no change, and says so.
func TestAWriteThatRollsBackIsLoggedAsFailed(t *testing.T) {
	t.Parallel()
	w, l := auditedWorld(t)
	storeWrite(t, w.s, func(tx *Tx) {
		tx.exec("CREATE TRIGGER broken BEFORE INSERT ON receipts BEGIN SELECT RAISE(ABORT, 'secret detail'); END")
	})
	r := Request{Op: "say", ID: w.single.ID, Body: "Lost", Key: Secret()}
	got := l.one(t, func() {
		if _, err := w.s.Execute(w.main, r); err == nil {
			t.Fatal("the write succeeded")
		}
	})
	if got.Result != accessFailed || got.Status != 0 || got.Targets[0].ID != w.single.ID || strings.Contains(Encode(got), "secret") {
		t.Errorf("the failure: %+v", got)
	}
	for _, u := range call(t, w.s, op, Request{Op: "updates", ID: w.single.ID}).Updates {
		if u.Body == "Lost" {
			t.Error("the failed write is there")
		}
	}
	storeWrite(t, w.s, func(tx *Tx) { tx.exec("DROP TRIGGER broken") })
	if got := l.one(t, func() { call(t, w.s, w.main, r) }); got.Result != accessCommitted {
		t.Errorf("the retry of a failure: %+v", got)
	}
}

// A move is logged with where the item was and where it is.
func TestAMoveIsLoggedWithBothItsEnds(t *testing.T) {
	t.Parallel()
	w, l := auditedWorld(t)
	r := Request{Op: "edit", ID: w.next.ID, Version: itemOf(t, w.s, w.next.ID).Version, Set: []string{"plan"}, Item: Item{Plan: w.alone.ID}, Key: Secret()}
	was := accessTarget{"item", w.next.ID, w.plan.ID, w.in.ID, relationSame, ""}
	to := accessTarget{"to", w.alone.ID, w.alone.ID, "", relationUngrouped, ""}
	now := accessTarget{"now", w.next.ID, w.alone.ID, "", relationUngrouped, ""}
	stale := r
	stale.Version--
	if got := l.one(t, func() { reject(t, w.s, w.main, stale, 409) }); got.Result != accessRefused || !slices.Equal(got.Targets, []accessTarget{was, to}) {
		t.Errorf("a refused move: %s", Encode(got))
	}
	for _, result := range []string{accessCommitted, accessReplayed} {
		got := l.one(t, func() { call(t, w.s, w.main, r) })
		if targets := []accessTarget{was, to, now}; result == accessCommitted && !slices.Equal(got.Targets, targets) || got.Result != result {
			t.Errorf("a move, %s: %s", result, Encode(got))
		}
	}
	// A plan taken to another initiative is logged with both of them.
	r = linking(w.sibling.ID, InitiativeLink{ID: w.other.ID}, fieldInitiative)
	r.Version = itemOf(t, w.s, w.sibling.ID).Version
	want := []accessTarget{{"item", w.sibling.ID, w.sibling.ID, w.in.ID, relationPlan, ""}, {"to", w.other.ID, "", w.other.ID, relationInitiative, ""}, {"now", w.sibling.ID, w.sibling.ID, w.other.ID, relationInitiative, ""}}
	if got := l.one(t, func() { call(t, w.s, w.executor, r) }); !slices.Equal(got.Targets, want) {
		t.Errorf("a plan's move: %s", Encode(got))
	}
}

// Nothing a request carries, but what the records confirm, reaches the log.
func TestTheAccessLogHoldsNothingPrivate(t *testing.T) {
	t.Parallel()
	w, l := auditedWorld(t)
	server := httptest.NewServer(Handler(w.s, "operator-secret", t.Logf))
	t.Cleanup(server.Close)
	token := "hunter2-credential"
	storeWrite(t, w.s, func(tx *Tx) { tx.PutCredential(digest([]byte(token)), w.executor) })
	c := Client{URL: server.URL, Token: token}
	const secret = "hunter2"
	name := itemOf(t, w.s, w.strange.ID).Name
	for i, r := range []Request{
		{Op: "say", ID: w.strange.ID, Body: secret}, {Op: "say", ID: name, Body: secret, Recipient: secret},
		{Op: "edit", ID: w.strange.ID, Set: []string{"title", "body"}, Item: Item{Title: secret, Body: secret, PR: "https://example.test/" + secret}},
		{Op: "create", Item: Item{Kind: "task", Repo: w.plan.Repo, Plan: w.cross.ID, Title: secret, Word: secret, Body: secret, Depends: []string{secret}, After: []string{secret}}},
		{Op: "pane-input", ID: w.strange.ID, Body: secret}, {Op: secret, ID: w.strange.ID}, {Op: "get", ID: secret}, {Op: "get", ID: name},
		{Op: "updates"}, {Op: OpInitiative, ID: w.other.ID}, {Op: OpSessionOpen, ID: w.other.ID, Session: &SessionSource{Conversation: secret, Dir: "/" + secret, Host: secret}},
		{Op: "review-metrics", Filter: &ReviewFilter{Model: secret, Task: w.strange.ID}},
	} {
		r.Key = fmt.Sprintf("%s-key-%d", secret, i)
		_, _ = c.Call(t.Context(), r)
	}
	l.mu.Lock()
	all := strings.Join(l.lines, "\n")
	l.mu.Unlock()
	for _, text := range []string{secret, name, "https://", "Prove it", "Another"} {
		if strings.Contains(all, text) {
			t.Errorf("the log holds %q: %s", text, all)
		}
	}
	got := l.taken(t)
	if !slices.ContainsFunc(got, func(l accessLine) bool { return l.Op == "unknown" && l.Status != 0 }) || len(got) < 8 {
		t.Errorf("logged %s", Encode(got))
	}
}

// A broad read is one line that counts, and its work and its line are bounded.
func TestABroadReadIsOneBoundedLine(t *testing.T) {
	t.Parallel()
	w, l := auditedWorld(t)
	list := Request{Op: "list", State: "task"}
	got := l.one(t, func() { call(t, w.s, w.executor, list) })
	if want := map[string]int{relationSame: 2, relationPlan: 1, relationInitiative: 1, relationUngrouped: 1}; Encode(got.Found) != Encode(want) || len(got.Targets) != 0 || got.More != 0 {
		t.Errorf("the list: %s, want %v", Encode(got), want)
	}
	if got := l.one(t, func() { call(t, w.s, w.executor, Request{Op: "review-metrics"}) }); !got.Whole {
		t.Errorf("a sum of the repository: %s", Encode(got))
	}
	storeWrite(t, w.s, func(tx *Tx) {
		for i := range accessFound {
			it := w.single
			it.ID, it.Name = fmt.Sprintf("t%d", 1000+i), ""
			tx.PutItem(it)
		}
	})
	got = l.one(t, func() { call(t, w.s, w.executor, list) })
	sum := 0
	for _, n := range got.Found {
		sum += n
	}
	if sum != accessFound || got.More != 5 || len(Encode(got)) > 600 {
		t.Errorf("a longer list: %s", Encode(got))
	}
	var ids []string
	for i := range accessNamed + 7 {
		ids = append(ids, fmt.Sprintf("t%d", 1000+i))
	}
	got = l.one(t, func() { refusedWith(t, w.s, w.executor, Request{Op: "reopen", IDs: ids, Body: "x"}) })
	if len(got.Targets) != accessNamed || got.More != 7 || got.Result != accessRefused {
		t.Errorf("many names: %d targets, %d more, %s", len(got.Targets), got.More, got.Result)
	}
}

// What a read answers with counts wherever the answer holds it, and a reply
// names the item of what it answers.
func TestEveryKindOfAnswerIsCounted(t *testing.T) {
	t.Parallel()
	w, l := auditedWorld(t)
	strange, worker := working(t, w.s, w.strange)
	call(t, w.s, worker, submitted(strange.ID, 1, reviewHead, fenced(VerdictApproved, "[]")))
	said := call(t, w.s, op, Request{Op: "say", ID: strange.ID, Body: "Go on"}).Updates[0]
	merging(t, w.s, newTask(t, w.s, w.plan.Repo, w.cross.ID))
	for _, r := range []Request{{Op: "attempts"}, {Op: "updates"}, {Op: "merge-queue", ID: w.plan.Repo}, {Op: "review-export"}, {Op: "timeline-export"}} {
		if got := l.one(t, func() { call(t, w.s, w.executor, r) }); got.Found[relationInitiative] == 0 || got.Result != accessDone {
			t.Errorf("%s: %s", r.Op, Encode(got))
		}
	}
	got := l.one(t, func() { call(t, w.s, w.executor, Request{Op: "reply", ReplyTo: said.ID, Body: "x"}) })
	if want := (accessTarget{"reply", strange.ID, w.cross.ID, w.other.ID, relationInitiative, ""}); !slices.Contains(got.Targets, want) {
		t.Errorf("the reply: %s", Encode(got))
	}
	// One refused before any transaction still says whose it was.
	if got := l.one(t, func() { refusedWith(t, w.s, w.executor, Request{Op: OpObservationRead}) }); got.Item != w.own.ID || got.Status != 403 {
		t.Errorf("refused at once: %s", Encode(got))
	}
}

// A repair that a follow-up makes, or reports to, is another group's.
func TestAFollowUpIsLoggedWithItsRepair(t *testing.T) {
	t.Parallel()
	w, l := auditedWorld(t)
	allowRepairs(t, w.s, w.own)
	report := func() Request { return reportRepair(itemOf(t, w.s, w.own.ID), false) }
	first := report()
	for _, c := range []struct {
		r                   Request
		result, disposition string
	}{{first, accessCommitted, "created"}, {report(), accessCommitted, "reused"}, {first, accessReplayed, "created"}} {
		var repair Repair
		got := l.one(t, func() { repair = *call(t, w.s, w.executor, c.r).Repair })
		want := accessTarget{"repair", repair.Task, repair.Plan, "", relationUngrouped, ""}
		if got.Result != c.result || repair.Disposition != c.disposition || !slices.Contains(got.Targets, want) {
			t.Errorf("a %s repair: %s", repair.Disposition, Encode(got))
		}
	}
}

// Reading another group's work changes no record of it.
func TestALoggedReadChangesNoRecord(t *testing.T) {
	t.Parallel()
	w, l := auditedWorld(t)
	state := func() string {
		var out []any
		inTx(t, w.s, func(tx *Tx) {
			for _, it := range []Item{w.strange, w.cross, w.other, w.single, w.own} {
				out = append(out, tx.item(it.ID))
			}
			out = append(out, tx.NewestUpdate())
		})
		return Encode(out)
	}
	before := state()
	for _, r := range []Request{{Op: "get", ID: w.strange.ID}, {Op: "updates", ID: w.cross.ID}, {Op: OpInitiative, ID: w.other.ID}, {Op: "timeline", ID: w.single.ID}} {
		l.one(t, func() { call(t, w.s, w.executor, r) })
	}
	l.one(t, func() { reject(t, w.s, w.executor, Request{Op: KindStep, ID: w.strange.ID, Body: "x"}, 403) })
	if after := state(); after != before {
		t.Errorf("the records changed\n%s\n%s", before, after)
	}
}
