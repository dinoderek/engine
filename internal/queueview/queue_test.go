package queueview

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

// fixture has two hosts, one of them unreachable, two repositories, a loan,
// every kind of turn and merge row, and ready and blocked tasks. The command
// and Telegram test against it too. The files call its pull request N.
func fixture(t *testing.T) (q control.FleetQueue) {
	t.Helper()
	raw, err := os.ReadFile("testdata/queue.json")
	if err == nil {
		err = json.Unmarshal(bytes.ReplaceAll(raw, []byte("/pull/N"), fmt.Appendf(nil, "/pull/%d", pr)), &q)
	}
	if err != nil {
		t.Fatal(err)
	}
	return q
}

const pr = 48

func TestText(t *testing.T) {
	t.Parallel()
	want, err := os.ReadFile("testdata/queue.golden")
	if got := strings.ReplaceAll(Text(fixture(t), time.UTC), fmt.Sprintf("PR %d", pr), "PR N"); err != nil || got != string(want) {
		t.Errorf("%v\n%s", err, got)
	}
	q := fixture(t)
	q.Pass.State = control.QueueStale
	if got := Text(q, time.UTC); !strings.Contains(got, "STALE: hosts read under 1 min ago, coordinator last ran 24 Dec 19:14:48") {
		t.Errorf("stale: %s", got)
	}
	q = fixture(t)
	q.Hosts[1].Capacity.Unsplit = true
	if got := Text(q, time.UTC); !strings.Contains(got, "3/4 busy (by what is unknown)") {
		t.Errorf("unsplit: %s", got)
	}
	empty := Text(control.FleetQueue{Pass: control.QueuePass{State: control.QueueIdle}}, time.UTC)
	if !strings.Contains(empty, "nothing is coordinated · hosts not read since the server started") || strings.Count(empty, "None") != 2 {
		t.Errorf("empty: %s", empty)
	}
}

// A block that starts a page still says whose it is, and when that host's
// rows are old evidence.
func TestBlocksNameTheirGroup(t *testing.T) {
	t.Parallel()
	q := fixture(t)
	q.Hosts[1].State = control.QueueStale
	found := map[string]string{}
	for _, b := range Blocks(q, time.UTC) {
		for _, row := range []string{"unreachable: ssh", "demo-t4  borrowed", "1. demo-t5 waiting", "demo-t8 at", "demo-t11  Task", "demo-t13  Task"} {
			if strings.Contains(b.Text, row) {
				found[row] = b.Context
			}
		}
	}
	for row, want := range map[string]string{
		"unreachable: ssh": "DEVBOX · unreachable", "demo-t4  borrowed": "MAC · stale", "1. demo-t5 waiting": "MAC · stale · o/one",
		"demo-t8 at": "NO HOST · o/one", "demo-t11  Task": "READY", "demo-t13  Task": "BLOCKED",
	} {
		if found[row] != want {
			t.Errorf("%q is under %q, not %q", row, found[row], want)
		}
	}
}

// A local gate's words say whether it is still seen, and its time stands still
// once it is not. A GitHub check line never shares them.
func TestLocalTestsAndChecksReadApart(t *testing.T) {
	t.Parallel()
	q := fixture(t)
	seen := q.At.Add(-5 * time.Minute)
	gate := control.QueueTesting{Stage: "focused", Source: "capture", Started: seen.Add(-time.Hour), LastSeen: seen, Elapsed: 3600}
	for state, want := range map[string]string{
		control.TestRunning: "Local test: focused gate running for 1 h · seen 5 min ago\n",
		control.TestStale:   "Local test: focused gate was running for 1 h · last seen 5 min ago, as its host was last read then\n",
		control.TestLost:    "Local test: focused gate lost after 1 h · last seen 5 min ago, and may have ended\n",
		control.TestPassed:  "Local test: focused gate passed after 1 h · ended 5 min ago\n",
		control.TestStopped: "Local test: focused gate stopped after 1 h · ended 5 min ago\n",
	} {
		gate.State = state
		q.Sessions[0].Tests = []control.QueueTesting{gate}
		if got := Text(q, time.UTC); !strings.Contains(got, want) {
			t.Errorf("%s: no %q in\n%s", state, want, got)
		}
	}
	q.Sessions[0].Tests = nil
	q.Sessions[0].Checks = &control.QueueChecks{PR: fmt.Sprintf("https://github.com/o/one/pull/%d", pr), Head: "bbbbbbbbbb", State: "unconfirmed"}
	q.Tests = control.QueueUnavailable
	got := Text(q, time.UTC)
	for _, want := range []string{fmt.Sprintf("GitHub checks: unconfirmed on PR %d at bbbbbbbb\n", pr), "Local tests: unavailable, as no host reports them\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in\n%s", want, got)
		}
	}
}
