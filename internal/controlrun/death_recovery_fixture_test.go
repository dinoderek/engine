package controlrun

import (
	"encoding/json"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/recovery"
	"github.com/dinoderek/engine/internal/remote"
)

// answer is one diagnosis's answer: action on the bundle's first target of
// kind, looking again in minutes.
type answer struct {
	action  recovery.Action
	kind    recovery.TargetKind
	minutes int
}

// script answers each diagnosis with its class's answer in targets, else
// its incident target's, else the next of answers, the last again once they run out,
// and keeps the bundles it read.
type script struct {
	mu      sync.Mutex
	answers []answer
	targets map[string]answer
	bundles []recovery.Bundle
}

func (s *script) answer(b recovery.Bundle) (hostops.Diagnosis, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.targets[b.Incident.Target]
	if c, byClass := s.targets[string(b.Class)]; byClass {
		a, ok = c, true
	}
	if !ok {
		a = s.answers[min(len(s.bundles), len(s.answers)-1)]
	}
	s.bundles = append(s.bundles, b)
	kind := a.kind
	if kind == "" {
		kind = recovery.ItemTarget
	}
	i := slices.IndexFunc(b.Targets, func(t recovery.Target) bool { return t.Kind == kind })
	if i < 0 {
		return hostops.Diagnosis{}, fmt.Errorf("no %s target in %v", kind, b.Targets)
	}
	out, _ := json.Marshal(map[string]any{"action": a.action, "target": b.Targets[i].Ref, "probe": "",
		"evidence": []string{b.Incident.Ref}, "reason": "the session died", "success_signal": "it runs again",
		"next_check_minutes": a.minutes})
	return hostops.Diagnosis{Harness: "claude", Answer: string(out)}, nil
}

// read is the bundles answered so far.
func (s *script) read() []recovery.Bundle {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.bundles)
}

// deathRig is a coordinator with the death class registered, the policy in
// mode, a fake clock, a running task on devbox that claimed its work when
// claimed is set, and diagnoses answered by the script.
type deathRig struct {
	*recoveryRig
	s      *script
	others []control.Item
}

func newDeathRig(t *testing.T, mode recovery.Mode, claimed bool, answers ...answer) *deathRig {
	t.Helper()
	return newDeathRigOf(t, mode, claimed, 0, answers...)
}

// newDeathRigOf is newDeathRig with others more tasks of the plan running
// on devbox, claimed alike (deathRig.others).
func newDeathRigOf(t *testing.T, mode recovery.Mode, claimed bool, others int, answers ...answer) *deathRig {
	t.Helper()
	c, h, repo, plan, task := setupAt(t, t.TempDir()+"/db")
	// The fake host never gives a slot back: one more per task for its next dispatch.
	h.status.FreeSlots, h.status.FreeHeavySlots = 2*(1+others), 2*(1+others)
	var more []control.Item
	for range others {
		more = append(more, execute(t, c.Service, control.Request{Op: "create", Item: control.Item{Kind: "task", Title: "Other", Repo: repo.ID, Plan: plan.ID, Body: task.Body}}))
	}
	if others > 0 {
		// The plan's lint wants one task that depends on the rest.
		deps := []string{task.ID}
		for _, it := range more {
			deps = append(deps, it.ID)
		}
		execute(t, c.Service, control.Request{Op: "create", Item: control.Item{Kind: "task", Title: "Acceptance", Repo: repo.ID, Plan: plan.ID, Body: task.Body, Depends: deps}})
	}
	for range 3 {
		pass(t, c)
	}
	if claimed {
		for _, it := range append([]control.Item{task}, more...) {
			claim(t, c, it)
		}
		pass(t, c)
	}
	s := &script{answers: answers}
	r := &deathRig{recoveryRig: &recoveryRig{c: c, h: &diagHost{host: h, answer: s.answer}, task: task, plan: plan, now: c.Service.Now()}, s: s, others: more}
	c.Service.Now = func() time.Time { return r.now }
	c.Client = func(hosts.Host) remote.Client { return r.h }
	c.Recovery = []RecoveryClass{DeathRecovery()}
	c.Service.Hosts = readHosts(c, "devbox")
	r.policy(recovery.Settings{Mode: mode})
	return r
}

// addHost adds a host named name, which diagnoses as devbox does, with a
// free slot and memory bytes available.
func (r *deathRig) addHost(name string, memory int64) *host {
	h := &host{status: hostops.Status{FreeSlots: 1, FreeHeavySlots: 1, TmuxKnown: true, TmuxStart: 1000, MemoryAvailable: memory},
		launches: map[string]hostops.ControlRequest{}}
	r.c.Config.Hosts[name] = hosts.Host{Name: name, Harnesses: []string{"claude"}, MaxSessions: 2}
	clients := map[string]remote.Client{name: &diagHost{host: h, answer: r.s.answer}}
	prev := r.c.Client
	r.c.Client = func(hh hosts.Host) remote.Client {
		if cl, ok := clients[hh.Name]; ok {
			return cl
		}
		return prev(hh)
	}
	names := []string{"devbox"}
	for n := range r.c.Config.Hosts {
		if n != "devbox" {
			names = append(names, n)
		}
	}
	slices.Sort(names[1:])
	r.c.Service.Hosts = readHosts(r.c, names...)
	return h
}

// die kills the task's window on devbox, its pane log ending in tail, and
// runs the pass that records the death.
func (r *deathRig) die(t *testing.T, task control.Item, tail string) control.Attempt {
	t.Helper()
	at := killWindow(t, r.c, r.h.host, task, tail)
	r.pass(t)
	return r.attempt(t, at.ID)
}

// attempt is attempt id as the records hold it.
func (r *deathRig) attempt(t *testing.T, id string) control.Attempt {
	t.Helper()
	st, err := snapshotOf(r.c.Service.Store)
	if err != nil {
		t.Fatal(err)
	}
	return st.Attempts[id]
}

// item is item id as the records hold it.
func (r *deathRig) item(t *testing.T, id string) control.Item {
	t.Helper()
	st, err := snapshotOf(r.c.Service.Store)
	if err != nil {
		t.Fatal(err)
	}
	return st.Items[id]
}

// currentOf is item id's current attempt.
func (r *deathRig) currentOf(t *testing.T, id string) control.Attempt {
	t.Helper()
	return r.attempt(t, r.item(t, id).Attempt)
}

// budget is the death class's budget of subject.
func (r *deathRig) budget(t *testing.T, subject string) control.RecoveryBudget {
	t.Helper()
	var b control.RecoveryBudget
	if err := read(r.c.Service.Store, func(tx *control.Tx) error { b = tx.RecoveryBudget(string(recovery.Death), subject); return nil }); err != nil {
		t.Fatal(err)
	}
	return b
}

// hostopsOOM is a host's reading of an OOM kill, with its peak.
var hostopsOOM = hostops.RunOOM{Result: hostops.ResultOOMKill, MemoryPeak: 3 << 30}
