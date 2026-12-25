package controlrun

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/reconcile"
)

// A request the merge queue gives up on for what only the operator can fix
// leaves its task stuck until it asks again or its session ends. One its
// executor deals with does not.
func TestAMergeOnlyTheOperatorCanUnblockIsStuck(t *testing.T) {
	t.Parallel()
	gh := func(hostops.MergeRequest) (hostops.Merged, error) {
		return hostops.Merged{}, errors.New("gh: not logged in")
	}
	for name, tc := range map[string]struct {
		reply func(hostops.MergeRequest) (hostops.Merged, error)
		gone  bool
		want  string
		next  string
	}{
		"its host is gone from hosts.toml": {gone: true, want: "not in hosts.toml", next: "engine setup"},
		"gh keeps failing":                 {reply: gh, want: "failed 3 times on host devbox", next: "engine setup --host devbox"},
		"its PR is closed":                 {reply: reply(hostops.CodeClosed, "the PR is closed")},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c, _, task, worker := requested(t, tc.reply)
			host := c.Config.Hosts["devbox"]
			if tc.gone {
				delete(c.Config.Hosts, "devbox")
			}
			for range reconcile.GhFailures {
				pass(t, c)
				later(c, reconcile.CheckEvery)
			}
			if _, queued := entry(t, c, task.ID); queued {
				t.Fatal("the request is still queued")
			}
			if tc.want == "" {
				wantStuck(t, c, "its executor's to fix")
				return
			}
			got := stuckNow(t, c)
			if len(got) != 1 || got[0].ID != task.ID+"/blocked" || !strings.Contains(got[0].Text, tc.want) || got[0].Next != tc.next {
				t.Fatalf("stuck %+v, want %q", got, tc.want)
			}
			c.Config.Hosts["devbox"] = host
			request(t, c, worker, task.ID, reviewedHead)
			wantStuck(t, c, "once it asks again")
		})
	}
}

// The entry is of the session that asked: once the operator moves the task,
// or stops and resumes it, the next session asks for itself.
func TestAGivenUpMergeEndsWithItsSession(t *testing.T) {
	t.Parallel()
	for name, again := range map[string][]control.Request{
		"moved":               {{Op: "task-move", Move: &control.MoveRequest{Host: "devbox", Confirm: true}}},
		"stopped and resumed": {{Op: "task-stop"}, {Op: "task-resume"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c, _, task, _ := requested(t, nil)
			host := c.Config.Hosts["devbox"]
			delete(c.Config.Hosts, "devbox")
			pass(t, c)
			wantStuck(t, c, "its host is gone", task.ID+"/blocked")
			c.Config.Hosts["devbox"] = host
			for _, r := range again {
				r.ID = task.ID
				execute(t, c.Service, r)
				pass(t, c)
			}
			wantStuck(t, c, name)
		})
	}
}

// So does an integration given up on, until it is requested again.
func TestAnIntegrationOnlyTheOperatorCanUnblockIsStuck(t *testing.T) {
	t.Parallel()
	for name, fail := range map[string]func(*testing.T, *delivery){
		"its host is gone from hosts.toml": func(t *testing.T, d *delivery) {
			cfg := *d.c.Config
			cfg.Hosts = map[string]hosts.Host{}
			if err := d.c.integration(d.plan.ID, &cfg, d.c.Host); err != nil {
				t.Fatal(err)
			}
		},
		"its calls keep failing": func(t *testing.T, d *delivery) {
			d.g.failing = true
			for range reconcile.GhFailures + 1 {
				pass(t, d.c)
			}
			d.g.failing = false
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			d := newDelivery(t, false)
			d.started()
			worker := d.worker(d.one)
			d.request(worker, d.one, "one.txt", "one\n")
			fail(t, d)
			wantStuck(t, d.c, name, d.one.ID+"/blocked")
			if u, _ := lastUpdate(t, d.c, d.one.ID, control.KindIntegrateRefused); !strings.Contains(u.Body, "The operator is told to fix it") {
				t.Errorf("its executor is told %q", u.Body)
			}
			d.request(worker, d.one, "again.txt", "again\n")
			wantStuck(t, d.c, "once it asks again")
		})
	}
}

// A restart forgets how long a kept release has failed, not that it is stuck.
func TestARestartKeepsAFailingReleasesEntry(t *testing.T) {
	t.Parallel()
	d, _ := requestedFinal(t)
	d.h.releaseErr = errors.New("tmux: server exited")
	for range int(reconcile.ReleaseFailWait/time.Minute) + 3 {
		later(d.c, time.Minute)
		pass(t, d.c)
	}
	before := stuckNow(t, d.c)
	if len(before) != 3 {
		t.Fatalf("stuck %+v, want the three kept releases", before)
	}
	d.c.state().failures = nil
	for range int(reconcile.ReleaseFailWait/time.Minute) + 3 {
		later(d.c, time.Minute)
		pass(t, d.c)
		after := stuckNow(t, d.c)
		if len(after) != 3 || !after[0].Since.Equal(before[0].Since) {
			t.Fatalf("after a restart: %+v, want %+v", after, before)
		}
	}
	d.h.releaseErr = nil
	pass(t, d.c)
	wantStuck(t, d.c, "once released")
}
