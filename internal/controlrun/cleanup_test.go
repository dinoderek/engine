package controlrun

import (
	"errors"
	"fmt"
	"testing"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/remote"
	"github.com/dinoderek/engine/internal/session"
)

// flaky is a host whose next fails releases fail.
type flaky struct {
	*host
	fails int
}

func (f *flaky) Release(name string, keep hostops.Outcome, head string) (hostops.Released, error) {
	if f.fails > 0 {
		f.fails--
		return hostops.Released{}, errors.New("tmux is busy")
	}
	return f.host.Release(name, keep, head)
}

// Once its plan is done, every waiting session is released in the pass,
// but coordination never stops while a window it failed to release is
// open: a later pass releases it, then stops.
func TestADoneRootNeverStopsAfterAFailedRelease(t *testing.T) {
	t.Parallel()
	c, h, repo, plan, task := setup(t)
	second := execute(t, c.Service, control.Request{Op: "create", Item: control.Item{Kind: "task", Title: "Acceptance", Repo: repo.ID, Plan: plan.ID, Body: task.Body, Depends: []string{task.ID}}})
	pass(t, c)
	pass(t, c)
	name := fmt.Sprintf("demo-%d", control.Number(second.ID))
	mutate(t, c.Service.Store, func(tx *control.Tx) error {
		current, _ := tx.Item(task.ID)
		first, _ := tx.Attempt(current.Attempt)
		other := first
		other.ID, other.Item, other.Window, other.RunID = "a900", second.ID, "@2", "demo-a900"
		tx.PutAttempt(other)
		for id, at := range map[string]string{task.ID: first.ID, second.ID: other.ID, plan.ID: ""} {
			item, _ := tx.Item(id)
			item.State, item.Version = "done", item.Version+1
			if at != "" {
				item.Attempt = at
			}
			tx.PutItem(item)
		}
		return nil
	})
	h.status.Windows[0].State = session.StateWaiting
	h.status.Windows = append(h.status.Windows, hostops.Window{Name: name, ID: "@2", Alive: true, State: session.StateWaiting})
	f := &flaky{host: h, fails: 1}
	c.Client = func(hosts.Host) remote.Client { return f }
	pass(t, c)
	st, _ := snapshotOf(c.Service.Store)
	if !st.Items[plan.ID].Coordinating || len(h.status.Windows) != 1 || st.Attempts["a900"].State != "ended" {
		t.Fatalf("coordinating %v, windows %v, second attempt %s", st.Items[plan.ID].Coordinating, h.status.Windows, st.Attempts["a900"].State)
	}
	pass(t, c)
	st, _ = snapshotOf(c.Service.Store)
	if st.Items[plan.ID].Coordinating || len(h.status.Windows) != 0 {
		t.Fatalf("coordinating %v, windows %v after the retry", st.Items[plan.ID].Coordinating, h.status.Windows)
	}
}
