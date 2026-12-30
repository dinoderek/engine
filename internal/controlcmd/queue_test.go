package controlcmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/queueview"
)

// queueFixture has two hosts, one of them unreachable, two repositories, a
// loan, every kind of turn and merge row, and ready and blocked tasks.
func queueFixture() control.FleetQueue {
	now := time.Date(2026, 12, 24, 19, 15, 0, 0, time.UTC)
	at := func(d time.Duration) time.Time { return now.Add(-d) }
	left := func(n int64) *int64 { return &n }
	ref := func(id, repo, host string) control.QueueRef {
		return control.QueueRef{ID: id, Name: "demo-" + id, Title: "Task " + id, Plan: "p2", Repo: repo, Host: host}
	}
	pr, head := fmt.Sprintf("https://github.com/o/one/pull/%d", queuePR), strings.Repeat("a", 40)
	return control.FleetQueue{At: now, Tests: control.QueueUnavailable, Pass: control.QueuePass{State: control.QueueFresh, Ran: at(12 * time.Second), Read: at(12 * time.Second)},
		Harnesses: []control.HarnessUse{{Harness: "demo", Running: 3, Cap: 4, Held: 1}, {Harness: "other", Cap: 2}},
		Hosts: []control.QueueHost{
			{Name: "devbox", State: control.QueueUnreachable, Read: at(time.Hour), Capacity: &control.HostCapacity{Slots: 3, Running: 1, Free: 2, HeavySlots: 1, HeavyBusy: 1}, Constraints: []string{"unreachable: ssh: timed out"}},
			{Name: "mac", State: control.QueueFresh, Read: at(12 * time.Second), Capacity: &control.HostCapacity{Slots: 4, Running: 1, Reserved: 1, Lent: 1, Free: 1, Parked: 2}, Constraints: []string{"held for an upgrade"}},
			{Name: "new", State: control.QueueUnread, Constraints: []string{}},
		},
		Sessions: []control.QueueSession{
			{QueueRef: ref("p2", "o/one", "mac"), Attempt: "a1", Role: "planner", Harness: "demo", State: "approved", Started: at(time.Hour), Slot: control.SlotHeld, Observed: "working"},
			{QueueRef: ref("t3", "o/one", "mac"), Attempt: "a2", Role: "executor", Harness: "demo", State: "in-review", Started: at(2 * time.Hour), Slot: control.SlotParked, Observed: "idle",
				Wait: "ci", Loan: &control.QueueLoan{State: control.LoanLent, With: "t4"}, Checks: &control.QueueChecks{PR: pr, Head: head, State: "running", Checked: at(20 * time.Second)}},
			{QueueRef: ref("t4", "o/two", "mac"), Attempt: "a3", Role: "executor", Harness: "demo", State: "running", Started: at(10 * time.Minute), Slot: control.SlotBorrowed, Observed: "working",
				Loan: &control.QueueLoan{State: control.LoanBorrowing, With: "t3"}, Test: &control.QueueTesting{Stage: "full", Source: "gate", Started: at(5 * time.Minute), LastSeen: at(3 * time.Second)},
				Causes: []control.QueueCause{{Text: "Which way?", Operator: true, Since: at(time.Minute), Next: "engine answer 7"}}},
		},
		Turns: []control.QueueTurn{
			{QueueRef: ref("t3", "o/one", "mac"), State: control.TurnPaused, Remaining: left(2820), Paused: at(2 * time.Minute), Why: "its clock is stopped"},
			{QueueRef: ref("t5", "o/one", "mac"), Place: 1, State: control.TurnWaiting, Asked: at(30 * time.Minute), Why: "behind demo-t3"},
		},
		Merges: []control.QueueWork{
			{QueueRef: ref("t6", "o/one", "mac"), PR: pr, Head: head, Place: 1, State: control.WorkCalling, Call: &control.QueueCall{Host: "mac", Started: at(8 * time.Second)}, Since: at(time.Minute)},
			{QueueRef: ref("t7", "o/one", "mac"), PR: pr, Head: head, Place: 2, State: control.WorkChecking, Checked: at(time.Minute), Since: at(5 * time.Minute), Unsettled: true, Why: "its checks had not finished"},
			{QueueRef: ref("t8", "o/one", ""), PR: pr, Head: head, Place: 3, State: control.WorkRefreshing, Deadline: now.Add(time.Hour)},
			{QueueRef: ref("t9", "o/one", "mac"), PR: pr, Head: head, State: control.WorkDetached, Call: &control.QueueCall{Host: "mac", Started: at(time.Second)}},
		},
		Integrations: []control.QueueWork{{QueueRef: ref("t10", "o/two", "mac"), Head: head, Place: 1, State: control.WorkHeld, Why: "its plan's integration branch is missing"}},
		Ready: []control.QueueReady{
			{QueueRef: ref("t11", "o/one", ""), State: "todo", Assessed: true, Why: "no free slot", Hosts: []control.HostReason{{Host: "devbox", Reason: "lacks docker"}, {Host: "mac", Compatible: true, Reason: "no free slot"}}},
			{QueueRef: ref("t12", "o/one", ""), State: "todo", Why: "no placement has looked at it", Hosts: []control.HostReason{}},
		},
		Blocked: []control.QueueBlocked{{QueueRef: ref("t13", "o/one", ""), State: "todo", Causes: []control.QueueCause{{Text: "waiting on demo-t12"}}}},
		More:    map[string]int{"blocked": 3}}
}

// queuePR is the fixture's pull request, which the golden page calls N.
const queuePR = 48

func TestQueueText(t *testing.T) {
	t.Parallel()
	want, err := os.ReadFile("testdata/queue.golden")
	page := queueview.Text(queueFixture(), time.UTC)
	if got := strings.ReplaceAll(page, fmt.Sprintf("PR %d", queuePR), "PR N"); err != nil || got != string(want) {
		t.Errorf("%v\n%s", err, got)
	}
	q := queueFixture()
	q.Pass.State = control.QueueStale
	if got := queueview.Text(q, time.UTC); !strings.Contains(got, "STALE: hosts read under 1 min ago, coordinator last ran 24 Dec 19:14:48") {
		t.Errorf("stale: %s", got)
	}
	q = queueFixture()
	q.Hosts[1].Capacity.Unsplit = true
	if got := queueview.Text(q, time.UTC); !strings.Contains(got, "3/4 busy (by what is unknown)") {
		t.Errorf("unsplit: %s", got)
	}
	empty := queueview.Text(control.FleetQueue{Pass: control.QueuePass{State: control.QueueIdle}}, time.UTC)
	if !strings.Contains(empty, "nothing is coordinated · hosts not read since the server started") || strings.Count(empty, "None") != 2 {
		t.Errorf("empty: %s", empty)
	}
}

// queueServer answers fleet-queue reads with queueFixture, after the given
// statuses, and keeps the hosts asked for.
func queueServer(t *testing.T, statuses ...int) (Env, *[]string) {
	t.Helper()
	var asked []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req control.Request
		_ = json.NewDecoder(r.Body).Decode(&req)
		asked = append(asked, req.Op+" "+req.ID)
		status := 200
		if len(statuses) > 0 {
			status, statuses = statuses[0], statuses[1:]
		}
		if status != 200 {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"error":"no such thing"}`))
			return
		}
		q := queueFixture()
		_ = json.NewEncoder(w).Encode(control.Response{FleetQueue: &q})
	}))
	t.Cleanup(server.Close)
	return Env{In: strings.NewReader(""), Out: &bytes.Buffer{}, Err: &bytes.Buffer{}, Home: t.TempDir(), Getenv: func(string) string { return "" },
		Client: &control.Client{URL: server.URL, Token: control.Secret()}}, &asked
}

func printed(e Env) (out, errs string) {
	return e.Out.(*bytes.Buffer).String(), e.Err.(*bytes.Buffer).String()
}

func TestQueueCommand(t *testing.T) {
	t.Parallel()
	e, asked := queueServer(t)
	code := Main([]string{"queue", "--host", "mac", "--json"}, e)
	out, errs := printed(e)
	var got control.FleetQueue
	if err := json.Unmarshal([]byte(out), &got); code != 0 || err != nil || !reflect.DeepEqual(got, queueFixture()) || (*asked)[0] != "fleet-queue mac" {
		t.Fatalf("exit %d, %v, asked %v, %s", code, err, *asked, errs)
	}
	e, _ = queueServer(t)
	if code = Main([]string{"queue"}, e); code != 0 || !strings.HasPrefix(e.Out.(*bytes.Buffer).String(), "Queue · ") {
		t.Fatalf("exit %d, %s", code, e.Out)
	}
	e, _ = queueServer(t, 404)
	code = Main([]string{"queue", "--host", "nowhere"}, e)
	if out, errs = printed(e); code != 1 || out != "" || !strings.Contains(errs, "no such thing") {
		t.Fatalf("an unknown host: exit %d, %q, %q", code, out, errs)
	}
	for _, args := range [][]string{{"queue", "extra"}, {"queue", "--host"}, {"queue", "--host", ""}, {"queue", "--every", "1s"}} {
		e, asked = queueServer(t)
		if code = Main(args, e); code != 2 || len(*asked) != 0 || !strings.Contains(e.Err.(*bytes.Buffer).String(), "usage: engine queue") {
			t.Errorf("%v: exit %d, %s", args, code, e.Err)
		}
	}
	e, _ = queueServer(t)
	if code = Main([]string{"queue", "--help"}, e); code != 0 || !strings.Contains(e.Out.(*bytes.Buffer).String(), "--watch") {
		t.Errorf("--help: exit %d, %s", code, e.Out)
	}
}

// watching runs a watch that is interrupted at its nth wait.
func watching(t *testing.T, e Env, n int, args ...string) (code int, waits []time.Duration) {
	t.Helper()
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	e.Context, e.Retry = ctx, &Retry{Now: func() time.Time { return now }, Sleep: func(ctx context.Context, d time.Duration) error {
		if waits = append(waits, d); len(waits) == n {
			stop()
		}
		return ctx.Err()
	}}
	return Main(append([]string{"queue", "--watch"}, args...), e), waits
}

// A watch waits between snapshots, prints one JSON object a line, and its
// interruption is a clean end.
func TestQueueWatch(t *testing.T) {
	t.Parallel()
	e, asked := queueServer(t)
	code, waits := watching(t, e, 3, "--json")
	out, errs := printed(e)
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if code != 0 || errs != "" || len(lines) != 3 || len(*asked) != 3 || !reflect.DeepEqual(waits, []time.Duration{watchEvery, watchEvery, watchEvery}) {
		t.Fatalf("exit %d, %d lines, waits %v, %s", code, len(lines), waits, errs)
	}
	for _, line := range lines {
		var q control.FleetQueue
		if err := json.Unmarshal([]byte(line), &q); err != nil || !reflect.DeepEqual(q, queueFixture()) {
			t.Fatalf("%v in %s", err, line)
		}
	}
	e, _ = queueServer(t)
	if code, _ = watching(t, e, 2); code != 0 || strings.Count(e.Out.(*bytes.Buffer).String(), "Queue · ") != 2 {
		t.Fatalf("text: exit %d, %s", code, e.Out)
	}
}

func TestQueueWatchFailures(t *testing.T) {
	t.Parallel()
	e, _ := queueServer(t, 200, 503, 503, 503, 503) // each call tries twice
	code, waits := watching(t, e, 4, "--json")
	out, errs := printed(e)
	if code != 0 || len(waits) != 4 || strings.Count(out, "\n") != 2 || strings.Count(errs, "last snapshot stands") != 1 {
		t.Fatalf("a server that comes back: exit %d, waits %v, %d lines, %s", code, waits, strings.Count(out, "\n"), errs)
	}
	for name, c := range map[string]struct {
		statuses []int
		waits    int
	}{"at first": {[]int{403}, 0}, "down at first": {[]int{503, 503}, 0}, "later": {[]int{200, 404}, 1}} {
		e, _ = queueServer(t, c.statuses...)
		if code, waits = watching(t, e, 9); code != 1 || len(waits) != c.waits {
			t.Errorf("%s: exit %d after %d waits", name, code, len(waits))
		}
	}
	e, _ = queueServer(t)

	e.Out = brokenWriter{}
	if code, _ = watching(t, e, 9); code != 1 {
		t.Errorf("a closed output: exit %d", code)
	}
}

type brokenWriter struct{}

func (brokenWriter) Write([]byte) (int, error) { return 0, errors.New("closed") }
