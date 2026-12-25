package controlrun

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/session"
)

// slotHistory is host's stored slot records as text, oldest first.
func slotHistory(t *testing.T, c *Coordinator, host string) []string {
	t.Helper()
	var out []string
	if err := c.Service.Store.Read(context.Background(), func(tx *control.Tx) error {
		for _, u := range tx.SlotUses(host, time.Time{}, fixtureTime().Add(1000*time.Hour)) {
			line := fmt.Sprintf("%d/%d", u.Busy, u.Slots)
			if u.Idle != nil {
				line += " " + strings.TrimSpace(u.Idle.Code+" "+u.Idle.Detail)
			}
			out = append(out, line)
		}
		return tx.Err()
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

// Passes keep each change of a host's slots, whichever plan's turn it came
// in, and nothing while nothing changes; a host is unread once nothing is
// coordinated.
func TestPassesKeepASlotRecordForEachChange(t *testing.T) {
	t.Parallel()
	c, h, _, plan, _ := setup(t)
	now := fixtureTime()
	c.Service.Now = func() time.Time { return now }
	step := func() {
		t.Helper()
		now = now.Add(time.Second)
		pass(t, c)
	}
	h.status.Slots = 2
	for range 5 {
		step()
	}
	want := []string{"0/2 nothing-ready", "1/2 nothing-ready"}
	if got := slotHistory(t, c, "devbox"); !slices.Equal(got, want) {
		t.Fatalf("history %q, want %q", got, want)
	}
	h.outage = true
	step()
	step()
	h.outage = false
	step()
	execute(t, c.Service, control.Request{Op: "stop", ID: plan.ID})
	step()
	step()
	got := slotHistory(t, c, "devbox")[len(want):]
	if len(got) != 3 || !strings.HasPrefix(got[0], "0/2 unreachable") || got[1] != "1/2 nothing-ready" || got[2] != "0/2 nothing-ready nothing is coordinated" {
		t.Errorf("then %q", got)
	}
}

// An unkeyed task that needs a heavy slot shows its wait while an ordinary
// slot is free, and the free slot's record says the same.
func TestAHeavyTaskWaitingBesideAFreeSlotIsExplained(t *testing.T) {
	t.Parallel()
	c, h, _, _, task := setup(t)
	c.Board = &HostBoard{}
	c.Service.PlacementWait = c.Board.PlacementWait
	c.Config.HeavyCapabilities = []string{"docker"}
	host := c.Config.Hosts["devbox"]
	host.Capabilities = []string{"docker"}
	c.Config.Hosts["devbox"] = host
	if err := write(c.Service.Store, func(tx *control.Tx) error {
		i, _ := tx.Item(task.ID)
		i.Requires = []string{"docker"}
		tx.PutItem(i)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	h.status.Slots, h.status.FreeSlots, h.status.HeavySlots, h.status.FreeHeavySlots = 2, 1, 1, 0
	h.status.Windows = []hostops.Window{{Name: "other", ID: "@9", Alive: true, State: session.StateWorking}}
	h.status.Runs = []hostops.Run{{Name: "other", Record: session.Record{Name: "other", RunID: "other", Harness: "claude", Heavy: true}}}
	pass(t, c)
	pass(t, c)
	if len(h.launches) != 0 {
		t.Fatal("the task started without a heavy slot")
	}
	r := readStatusReport(t, c)
	if len(r.Next) != 1 || r.Next[0].Usable != 0 || r.Next[0].ID != task.ID || !strings.Contains(r.Next[0].Reason, "heavy") || len(r.Hosts) != 1 || r.Hosts[0].FreeSlots != 1 || r.Hosts[0].FreeHeavySlots != 0 || r.Hosts[0].Sessions["claude"] != 1 {
		t.Fatalf("status: %+v", r)
	}
	if got := execute(t, c.Service, control.Request{Op: "get", ID: task.ID}).Status; !strings.HasPrefix(got, "no free heavy slot on devbox") {
		t.Errorf("the task's status is %q", got)
	}
	if got := slotHistory(t, c, "devbox"); len(got) == 0 || got[len(got)-1] != "1/2 no-heavy-slot "+task.ID+": it needs a heavy slot" {
		t.Errorf("history %q", got)
	}
}

func TestStatusTracksBrokenHarnessWithoutWaits(t *testing.T) {
	t.Parallel()
	c, h, _, _, _ := setup(t)
	c.Board = &HostBoard{}
	h.status.Slots = 2
	pass(t, c)
	pass(t, c)
	h.status.Unlaunchable = map[string]string{"claude": "binary missing"}
	pass(t, c)
	r := readStatusReport(t, c)
	if len(r.Next) != 0 || len(r.Hosts) != 1 || !r.Hosts[0].Broken || r.Hosts[0].Unlaunchable["claude"] != "binary missing" || r.Hosts[0].FreeSlots != 1 {
		t.Fatalf("broken host: %+v", r)
	}
	h.status.Unlaunchable = nil
	pass(t, c)
	if row := readStatusReport(t, c).Hosts[0]; row.Broken || len(row.Unlaunchable) != 0 {
		t.Fatal(row)
	}
}
