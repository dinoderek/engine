package control

import (
	"reflect"
	"testing"
	"time"
)

// A session shows the gates its own run reported, dated by its host, and a
// host that is not read lately makes a running one old evidence. Hosts that
// cannot report say so, and no read or record comes of any of it.
func TestTheFleetQueueShowsTheGatesHostsReport(t *testing.T) {
	t.Parallel()
	w := newQueueWorld(t)
	start := w.now.Add(-14 * time.Minute)
	running := QueueTesting{State: TestRunning, Stage: "full", Lanes: []string{"lint", "unit"}, Source: "dev", Started: start, LastSeen: w.now.Add(-time.Minute)}
	ended := QueueTesting{State: TestFailed, Stage: "gate", Source: "capture", Started: start, Ended: start.Add(time.Minute), LastSeen: start.Add(time.Minute)}
	w.pass = StatusPass{Fleet: HostStatus{At: w.now, Hosts: []HostRow{{Name: "mac"}, {Name: "old"}, {Name: "new"}}},
		Seen: map[string]HostSeen{
			"mac": {At: w.now, Reports: true, Tests: map[string][]QueueTesting{"run-10": {running, ended}, "run-9": {running}}},
			"old": {At: w.now},
		}}
	w.edit(func(tx *Tx) {
		for id, host := range map[string]string{"t10": "mac", "t11": "mac", "t12": "old", "t13": "gone"} {
			at := onSlot(tx, id, host, "running", w.now)
			at.RunID = "run-" + id[1:]
			tx.PutAttempt(at)
		}
	})
	tests := func(q FleetQueue, id string) []QueueTesting {
		t.Helper()
		return find(t, q.Sessions, id, func(s QueueSession) bool { return s.ID == id }).Tests
	}
	host := func(q FleetQueue, name string) QueueHost {
		t.Helper()
		return find(t, q.Hosts, name, func(h QueueHost) bool { return h.Name == name })
	}
	running.Elapsed, ended.Elapsed = 13*60, 60
	q := w.read("")
	if got := tests(q, "t10"); !reflect.DeepEqual(got, []QueueTesting{running, ended}) {
		t.Fatalf("t10 runs %+v", got)
	}
	for _, id := range []string{"t11", "t12", "t13"} { // another run's gate is not theirs
		if got := tests(q, id); got != nil {
			t.Errorf("%s runs %+v", id, got)
		}
	}
	if q.Tests != TestsPartial {
		t.Errorf("the fleet's tests are %s", q.Tests)
	}
	for name, want := range map[string]string{"mac": TestsReported, "old": TestsUnsupported, "new": QueueUnavailable, "gone": QueueUnavailable} {
		if got := host(q, name).Tests; got != want {
			t.Errorf("%s's tests are %s, want %s", name, got, want)
		}
	}
	if q = w.read("mac"); q.Tests != TestsReported {
		t.Errorf("mac alone is %s", q.Tests)
	}
	if q = w.read("old"); q.Tests != QueueUnavailable {
		t.Errorf("old alone is %s", q.Tests)
	}

	stale := running
	stale.State = TestStale
	for name, change := range map[string]func(){
		"unreachable": func() { w.pass.Fleet.Hosts[0].Unreachable = "ssh: timed out" },
		"old pass":    func() { w.pass.Fleet.Hosts[0].Unreachable, w.now = "", w.now.Add(PassFresh+time.Second) },
	} {
		change()
		if got := tests(w.read(""), "t10"); !reflect.DeepEqual(got, []QueueTesting{stale, ended}) {
			t.Errorf("%s: t10 runs %+v", name, got)
		}
	}
	if w.pass.Seen["mac"].Tests["run-10"][0].State != TestRunning {
		t.Error("a read changed what the pass saw")
	}
}
