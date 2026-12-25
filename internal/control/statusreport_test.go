package control

import (
	"fmt"
	"testing"
	"time"
)

func TestStatusFromRecordsAndLastPass(t *testing.T) {
	t.Parallel()
	s := service(t)
	req := Request{Op: OpStatus}
	read := func() *StatusReport { return call(t, s, op, req).Status }
	if r := read(); !r.HostsAt.IsZero() || len(r.Hosts)+len(r.Next)+r.Sessions != 0 {
		t.Fatal(r)
	}
	w := newAggregateWorld(t)
	reject(t, w.s, w.worker, req, 403)
	now := s.now()
	pass := StatusPass{Fleet: HostStatus{At: now}}
	s.StatusPass = func() StatusPass { return pass }
	if r := read(); r.HostsAt.IsZero() || len(r.Hosts) != 0 {
		t.Fatal(r)
	}
	pass.Fleet.Hosts = []HostRow{{Name: "mac", Paused: true}, {Name: "down", Unreachable: "offline"}, {Name: "broken", Unready: "missing directory"}}
	edit(t, s.Store, func(tx *Tx) {
		tx.PutItem(Item{ID: "r1", Kind: "repo", Slug: "owner/demo"})
		tx.PutItem(Item{ID: "p2", Kind: "plan", Repo: "r1", State: "planned", Coordinating: true, Delivery: DeliveryPlan})
		tx.PutItem(Item{ID: "p3", Kind: "plan", Repo: "r1", State: "planned", Coordinating: true, OneShot: true})
		tx.PutItem(Item{ID: "t4", Kind: "task", Plan: "p2", Repo: "r1", State: "done", Integrated: &TaskIntegration{}})
		for i, plan := range []string{"p2", "p3"} {
			id, at := fmt.Sprintf("t%d", 5+i), fmt.Sprintf("a%d", 1+i)
			tx.PutItem(Item{ID: id, Plan: plan, Kind: "task", Repo: "r1", State: "running", Attempt: at})
			tx.PutAttempt(Attempt{ID: at, Item: id, Host: "mac", Harness: "demo", State: "running", Started: now.Add(-4 * time.Hour)})
		}
		tx.PutUpdate(Update{ID: 1, Item: "t5", Kind: KindStep, At: now.Add(-3 * time.Hour), Body: "Still building"})
		tx.PutUpdate(Update{ID: 2, Host: "mac", Kind: "say", At: now, Body: "Paused for maintenance"})
		tx.PutUpdate(Update{ID: 3, Item: "t6", Kind: KindStep, At: now.Add(-5 * time.Hour), Body: "Earlier attempt"})
		for i := range 13 {
			id := fmt.Sprintf("t%d", 10+i)
			tx.PutItem(Item{ID: id, Plan: "p2", Kind: "task", Repo: "r1", State: "todo", Version: 1, Held: i == 0})
			pass.Waits = append(pass.Waits, StatusWait{ID: id, Version: 1, Reason: "busy"})
		}
	})
	r := read()
	if len(r.Hosts) != 3 || !r.Hosts[0].Paused || r.Hosts[1].Unreachable == "" || r.Hosts[2].Unready == "" || len(r.Hosts[0].Log) != 1 {
		t.Fatal(r.Hosts)
	}
	if len(r.Running) != 2 || r.Sessions != 2 || !r.Running[1].OneShot || r.Running[1].ID != "t6" || r.Running[1].Sessions[0].Step != nil {
		t.Fatal(r.Running)
	}
	p := r.Running[0]
	if p.Done != 1 || p.Integrated != 1 || p.Sessions[0].Harness != "demo" || p.Sessions[0].Step == nil || p.Sessions[0].Step.Summary != "Still building" {
		t.Fatal(p)
	}
	if len(r.Next) != 10 || r.More != 2 || r.Next[0].ID != "t11" {
		t.Fatal(r.Next)
	}
}

func checkStatusRead(t *testing.T, s Service, ops map[string]bool) {
	t.Helper()
	r := call(t, s, op, Request{Op: OpStatus}).Status
	if r == nil || !r.HostsAt.IsZero() || len(r.Next) != 0 {
		t.Fatalf("status before a pass: %+v", r)
	}
	ops[OpStatus] = true
}

func TestHeavySlotsRequireOrdinaryCapacity(t *testing.T) {
	t.Parallel()
	s := service(t)
	for _, busy := range []int{2, 3} {
		s.StatusPass = func() StatusPass {
			return StatusPass{Fleet: HostStatus{Hosts: []HostRow{{Name: "mac", Slots: 3, HeavySlots: 2}}}, Uses: []SlotUse{{Host: "mac", Slots: 3, Busy: busy, HeavySlots: 2}}}
		}
		h := call(t, s, op, Request{Op: OpStatus}).Status.Hosts[0]
		if h.HeavyBusy != 0 || h.FreeHeavySlots != 3-busy {
			t.Fatal(h)
		}
	}
}
