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
