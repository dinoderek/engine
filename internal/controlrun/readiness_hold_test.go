package controlrun

import (
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/hosts"
)

func releaseHold(t *testing.T, c *Coordinator, host, run string) {
	t.Helper()
	execute(t, c.Service, control.Request{Op: "upgrade", State: control.UpgradeRelease, ID: host, Upgrade: &control.UpgradeRequest{Run: run}})
}

// A host an upgrade holds is not probed and takes no task. Once its hold is
// lifted, the coordinator asks it, and places only after that answer.
func TestCoordinatorProbesAHeldHostOnlyOnceReleased(t *testing.T) {
	t.Parallel()
	c, h, _, _, _ := readySetup(t)
	if err := c.Service.HoldForUpgrade("run-a", strings.Repeat("2", 40), []string{"devbox"}); err != nil {
		t.Fatal(err)
	}
	settled(t, c)
	settled(t, c)
	if len(h.asked) != 0 || len(h.launches) != 0 {
		t.Fatalf("a held host was asked %+v and took %v", h.asked, h.launches)
	}
	releaseHold(t, c, "devbox", "run-a")
	h.gate = make(chan struct{})
	pass(t, c)
	pass(t, c)
	if len(h.launches) != 0 {
		t.Fatalf("a released host took work before its fresh probe answered: %v", h.launches)
	}
	close(h.gate)
	c.Ready.Settle()
	if len(h.asked) != 1 {
		t.Fatalf("asked %+v; want one ask", h.asked)
	}
	pass(t, c)
	if len(h.launches) != 1 {
		t.Errorf("a released, ready host took nothing: %v", h.launches)
	}
}

// A ready answer from before an upgrade's hold, still held by a coordinator
// that did not restart, does not place work once the hold is lifted: the
// host waits for its fresh probe.
func TestAnAnswerFromBeforeAHoldDoesNotPlaceAfterItsRelease(t *testing.T) {
	t.Parallel()
	c, h, _, task, _ := readySetup(t)
	h.status.FreeSlots = 0
	settled(t, c)
	if len(h.asked) != 1 || len(h.launches) != 0 {
		t.Fatalf("asked %+v, launched %v", h.asked, h.launches)
	}
	if err := c.Service.HoldForUpgrade("run-a", strings.Repeat("2", 40), []string{"devbox"}); err != nil {
		t.Fatal(err)
	}
	pass(t, c)
	releaseHold(t, c, "devbox", "run-a")
	h.status.FreeSlots = 2
	h.gate = make(chan struct{})
	pass(t, c)
	if len(h.launches) != 0 {
		t.Fatalf("an answer from before the hold placed %s: %v", task.ID, h.launches)
	}
	close(h.gate)
	c.Ready.Settle()
	pass(t, c)
	if len(h.asked) != 2 || !h.asked[1].Fresh || len(h.launches) != 1 {
		t.Errorf("asked %+v, launched %v", h.asked, h.launches)
	}
}

// An answer to an ask a newer generation superseded is dropped, whenever
// it arrives: in flight while the generation moves on, or late. The host's
// report shows an answer of an earlier generation as not probed yet.
func TestReadinessDropsAnAnswerOfAnEarlierGeneration(t *testing.T) {
	t.Parallel()
	c, h, repo, _, _ := readySetup(t)
	r := c.Ready
	cfg := &hosts.Config{Hosts: map[string]hosts.Host{"devbox": {Name: "devbox"}}}
	repos := []control.Item{repo}
	h.gate = make(chan struct{})
	r.Ask(cfg, repos, map[string]control.HostRecord{})
	r.Ask(cfg, repos, map[string]control.HostRecord{"devbox": {ReadyGen: 1}})
	close(h.gate)
	r.Settle()
	fresh := 0
	for _, a := range h.asked {
		if a.Fresh {
			fresh++
		}
	}
	if len(h.asked) != 2 || fresh != 1 {
		t.Fatalf("asked %+v; want the in-flight ask and one fresh one", h.asked)
	}
	if got := r.For("devbox")[repo.ID]; !got.Known || got.Unready != "" || got.Gen != 1 {
		t.Fatalf("readiness %+v; want ready under generation 1", got)
	}
	h.probe.Checks = []hostops.ReadyCheck{{Name: hostops.GHCheck, Output: "stale"}}
	r.reads.Add(1)
	r.read(cfg.Hosts["devbox"], readyAt{"devbox", repo.ID}, hostops.ReadyRequest{Repo: repo.Slug}, 0)
	if got := r.For("devbox")[repo.ID]; got.Unready != "" || got.Gen != 1 {
		t.Errorf("a late answer of generation 0 replaced the current one: %+v", got)
	}
	r.Ask(cfg, repos, map[string]control.HostRecord{"devbox": {ReadyGen: 2, Upgrade: &control.UpgradeHold{Run: "run-b"}}})
	r.Settle()
	if rows := r.Report("devbox"); len(rows) != 1 || rows[0].State != "unknown" || len(h.asked) != 3 {
		t.Errorf("report %+v after %d asks; want the held host's answer pending and no ask", rows, len(h.asked))
	}
}

// A coordinator that starts on hosts an upgrade once held and released
// asks without --fresh: the host's cache answers only for its own engine
// build, so a restart alone probes nothing again.
func TestARestartAfterAnUpgradeAsksWithoutFresh(t *testing.T) {
	t.Parallel()
	c, h, repo, _, _ := readySetup(t)
	cfg := &hosts.Config{Hosts: map[string]hosts.Host{"devbox": {Name: "devbox"}}}
	c.Ready.Ask(cfg, []control.Item{repo}, map[string]control.HostRecord{"devbox": {ReadyGen: 4}})
	c.Ready.Settle()
	if len(h.asked) != 1 || h.asked[0].Fresh {
		t.Fatalf("asked %+v; want one ask from the host's cache", h.asked)
	}
	if got := c.Ready.For("devbox")[repo.ID]; !got.Known || got.Gen != 4 {
		t.Errorf("readiness %+v; want known under generation 4", got)
	}
}
