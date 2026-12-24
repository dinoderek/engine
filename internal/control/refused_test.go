package control

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

// dispatching is an approved task with a reserved execution that has not
// launched, as the coordinator holds it while its host refuses.
func dispatching(t *testing.T, s Service) (Item, Attempt) {
	t.Helper()
	item, at, _ := dispatchingWith(t, s)
	return item, at
}

// dispatchingWith is dispatching, with the execution's credential.
func dispatchingWith(t *testing.T, s Service) (Item, Attempt, string) {
	t.Helper()
	repo, plan := repoPlan(t, s)
	task := newTask(t, s, repo.ID, plan.ID)
	approve(t, s, plan)
	_, out := dispatch(t, s, task)
	return *out.Item, *out.Attempt, out.Credential
}

func refuse(t *testing.T, s Service, r Refusal) Attempt {
	t.Helper()
	at, err := s.Refused(r)
	if err != nil {
		t.Fatal(err)
	}
	return at
}

// Every refusal, of any cause, is recorded on the attempt: the first one's
// time, the count and the latest reason and cause. A transient one leaves the
// attempt dispatching and posts nothing.
func TestARefusalRecordsItsFirstTimeCountAndLatestReason(t *testing.T) {
	t.Parallel()
	s := service(t)
	task, at := dispatching(t, s)
	first := s.now()
	refuse(t, s, Refusal{Attempt: at.ID, Version: task.Version, Reason: "a window is open", Cause: "transient"})
	s.Now = func() time.Time { return first.Add(time.Minute) }
	got := refuse(t, s, Refusal{Attempt: at.ID, Version: task.Version, Reason: "the branch is taken", Cause: "transient"})
	if got.State != "dispatching" || !got.RefusedSince.Equal(first) || got.Refusals != 2 || got.Refusal != "the branch is taken" || got.RefusalCause != "transient" {
		t.Fatalf("recorded %+v", got)
	}
	st, err := s.Store.snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if stored := st.Attempts[at.ID]; !reflect.DeepEqual(stored, got) {
		t.Errorf("stored %+v, returned %+v", stored, got)
	}
	if u := st.Updates[len(st.Updates)-1]; u.Kind != "dispatch" {
		t.Errorf("a transient refusal posted %s %q", u.Kind, u.Body)
	}
}

// A refusal of the host's own setup ends a task's attempt refused, returns
// the task to todo and posts one update, in one write; the attempt keeps its
// host and harness, which placement then avoids.
func TestAConfigRefusalEndsTheAttemptAndReturnsTheTaskToTodo(t *testing.T) {
	t.Parallel()
	s := service(t)
	task, at, credential := dispatchingWith(t, s)
	before, err := s.Store.snapshot()
	if err != nil {
		t.Fatal(err)
	}
	got := refuse(t, s, Refusal{Attempt: at.ID, Version: task.Version, Reason: "host devbox does not run claude", Cause: "config", End: true})
	st, err := s.Store.snapshot()
	if err != nil {
		t.Fatal(err)
	}
	stored := st.Attempts[at.ID]
	if stored.State != "ended" || stored.Reason != EndRefused || !stored.Ended.Equal(s.now()) || stored.Refusals != 1 ||
		stored.Host != "devbox" || stored.Harness != "claude" || !reflect.DeepEqual(stored, got) {
		t.Fatalf("stored %+v, returned %+v", stored, got)
	}
	if item := st.Items[task.ID]; item.State != "todo" || item.Version != task.Version+1 || item.Attempt != at.ID {
		t.Errorf("task %+v", item)
	}
	added := st.Updates[len(before.Updates):]
	want := "refused: devbox cannot launch claude: host devbox does not run claude. Ended the dispatch; the task goes to the next eligible host and harness."
	if len(added) != 1 || added[0].Kind != "say" || added[0].Recipient != "operator" || added[0].Body != want || added[0].Item != task.ID {
		t.Errorf("updates %+v", added)
	}
	if !Vanished(st.tx(), st.Items[task.ID]) {
		t.Error("the refused task is not dispatched again")
	}
	if _, err := s.Authenticate(credential, "operator-secret"); err == nil {
		t.Error("the refused execution's credential still works")
	}
}

// A refusal recorded against a moved version, or against an attempt that is
// no longer its task's dispatching one, writes nothing.
func TestARefusalOnAStaleDispatchWritesNothing(t *testing.T) {
	t.Parallel()
	s := service(t)
	task, at := dispatching(t, s)
	before, err := s.Store.snapshot()
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range []Refusal{
		{Attempt: at.ID, Version: task.Version - 1, Reason: "missing", Cause: "config", End: true},
		{Attempt: at.ID, Version: task.Version - 1, Reason: "busy", Cause: "transient"},
	} {
		if _, err := s.Refused(r); err == nil || !strings.Contains(err.Error(), "version is") {
			t.Errorf("%+v: %v", r, err)
		}
	}
	launched(t, s, at.ID)
	if _, err := s.Refused(Refusal{Attempt: at.ID, Version: task.Version, Reason: "missing", Cause: "config", End: true}); err == nil {
		t.Error("a launched attempt took a refusal")
	}
	after, err := s.Store.snapshot()
	if err != nil {
		t.Fatal(err)
	}
	stored := after.Attempts[at.ID]
	stored.State, stored.Window = before.Attempts[at.ID].State, ""
	if !reflect.DeepEqual(stored, before.Attempts[at.ID]) || !reflect.DeepEqual(after.Items, before.Items) || len(after.Updates) != len(before.Updates)+1 {
		t.Errorf("a stale refusal wrote: %+v", after.Attempts[at.ID])
	}
}

// A refused end opened no window: the task's next attempt dying unclaimed is
// its first early death, not its second, and no claimed death is counted.
func TestARefusedEndIsNeitherADeathNorAStrike(t *testing.T) {
	t.Parallel()
	s := service(t)
	task, at := dispatching(t, s)
	refused := refuse(t, s, Refusal{Attempt: at.ID, Version: task.Version, Reason: "missing binary", Cause: "config", End: true})
	if !uncounted(refused) || refused.Early || refused.Crashed {
		t.Fatalf("refused attempt %+v counts", refused)
	}
	st, err := s.Store.snapshot()
	if err != nil {
		t.Fatal(err)
	}
	_, out := dispatch(t, s, st.Items[task.ID])
	launched(t, s, out.Attempt.ID)
	ended, err := s.EndDead(out.Attempt.ID, "gone", "")
	if err != nil {
		t.Fatal(err)
	}
	if ended.Reason != EndEarlyDeath {
		t.Errorf("the next attempt's unclaimed death ended %s, want its first strike", ended.Reason)
	}
}

// A planner's launch is retried on the plan's harness, whatever the cause:
// its refusal is recorded and nothing ends.
func TestAPlannersConfigRefusalIsOnlyRecorded(t *testing.T) {
	t.Parallel()
	s := service(t)
	_, plan := repoPlan(t, s)
	plan = approve(t, s, plan)
	_, out := dispatch(t, s, plan)
	got := refuse(t, s, Refusal{Attempt: out.Attempt.ID, Version: out.Item.Version, Reason: "missing", Cause: "config", End: true})
	st, err := s.Store.snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if got.State != "dispatching" || got.Refusals != 1 || st.Items[plan.ID].Version != out.Item.Version {
		t.Errorf("planner attempt %+v, plan %+v", got, st.Items[plan.ID])
	}
}

// The dispatch update names the attempt first, then the host, the harness
// and the rule that picked it. Only a claim takes a rule, and only a known
// one.
func TestTheDispatchUpdateNamesHostHarnessAndRule(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, plan := repoPlan(t, s)
	task := newTask(t, s, repo.ID, plan.ID)
	approve(t, s, plan)
	reject(t, s, op, Request{Op: "claim", ID: task.ID, Body: "devbox", State: "claude", Rule: "luck"}, 400)
	reject(t, s, op, Request{Op: "say", ID: task.ID, Body: "hello", Rule: RuleCard}, 400)
	out := call(t, s, op, Request{Op: "claim", ID: task.ID, Body: "devbox", State: "claude", Rule: RuleRatio})
	st, err := s.Store.snapshot()
	if err != nil {
		t.Fatal(err)
	}
	u := st.Updates[len(st.Updates)-1]
	if want := out.Attempt.ID + " on devbox, claude (ratio)"; u.Kind != "dispatch" || u.Body != want {
		t.Errorf("dispatch update %s %q, want %q", u.Kind, u.Body, want)
	}
	if got := dispatchText(Attempt{ID: "a9", Host: "mac", Harness: "codex"}, ""); got != "a9 on mac, codex" {
		t.Errorf("without a rule: %q", got)
	}
}

// told is the bodies of what item's thread tells the operator.
func told(t *testing.T, s Service, item string) []string {
	t.Helper()
	out := call(t, s, op, Request{Op: "updates", ID: item})
	var bodies []string
	for _, u := range out.Updates {
		if u.Recipient == "operator" {
			bodies = append(bodies, u.Body)
		}
	}
	return bodies
}

// A config refusal's update is addressed to the operator the first time a
// host, harness and reason refuse the task; a repeat of the same refusal on
// a later attempt is recorded but not sent again, and a new reason is.
func TestAConfigRefusalTellsTheOperatorOncePerPairAndReason(t *testing.T) {
	t.Parallel()
	s := service(t)
	task, at := dispatching(t, s)
	refuse(t, s, Refusal{Attempt: at.ID, Version: task.Version, Reason: "host devbox does not run claude", Cause: "config", End: true})
	if got := told(t, s, task.ID); len(got) != 1 || !strings.Contains(got[0], "devbox cannot launch claude: host devbox does not run claude") {
		t.Fatalf("told %q", got)
	}
	for i, reason := range []string{"host devbox does not run claude", "no adapter for claude"} {
		st, err := s.Store.snapshot()
		if err != nil {
			t.Fatal(err)
		}
		_, out := dispatch(t, s, st.Items[task.ID])
		refuse(t, s, Refusal{Attempt: out.Attempt.ID, Version: out.Item.Version, Reason: reason, Cause: "config", End: true})
		if got := told(t, s, task.ID); len(got) != i+1 {
			t.Errorf("refusal %q: told %q", reason, got)
		}
	}
}

// A refused resume of a task in the merge queue keeps it in review, and its
// place; it is dispatched again.
func TestAConfigRefusalOfAQueuedResumeKeepsItInReview(t *testing.T) {
	t.Parallel()
	s := service(t)
	task, worker, at := running(t, s)
	call(t, s, worker, Request{Op: "state", ID: task.ID, Version: 2, State: "in-review", Item: Item{PR: good().PR}})
	call(t, s, worker, ready(task.ID, good()))
	if _, err := s.EndDead(at.ID, "gone", ""); err != nil {
		t.Fatal(err)
	}
	st, err := s.Store.snapshot()
	if err != nil {
		t.Fatal(err)
	}
	_, out := dispatch(t, s, st.Items[task.ID])
	refuse(t, s, Refusal{Attempt: out.Attempt.ID, Version: out.Item.Version, Reason: "missing", Cause: "config", End: true})
	st, err = s.Store.snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if item := st.Items[task.ID]; item.State != "in-review" || !Vanished(st.tx(), item) {
		t.Errorf("task %+v", item)
	}
	if q := call(t, s, op, Request{Op: "merge-queue", ID: task.Repo}).Queue; len(q) != 1 {
		t.Errorf("queue %+v", q)
	}
}
