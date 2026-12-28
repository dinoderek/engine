package cli

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
)

// A session's execution credential reaches neither the coordinator's
// recovery incident operations nor the operator's commands, over the
// control API the CLI uses; the coordinator, in process, records them.
func TestAWorkerCredentialCannotRecordIncidentsOrRunOperatorCommands(t *testing.T) {
	t.Parallel()
	s := newControlStack(t, "devbox")
	sd := &seeder{t: t, s: s, op: s.operator(), w: &world{attempts: map[string]control.Attempt{}, windows: map[string]string{}}, workers: map[string]control.Client{}}
	repo := sd.repo("Alpha", "owner/alpha")
	plan := sd.plan(repo, "Recovery", "## Outcome\n\nRecovers.\n")
	task := sd.task(plan, "Incidents", "## Outcome\n\nIncidents.\n")
	sd.call(sd.op, control.Request{Op: "approve", ID: plan.ID, Version: plan.Version})
	sd.state(sd.op, plan.ID, "planned")
	sd.call(sd.op, control.Request{Op: "run", ID: plan.ID})
	sd.run(task, "devbox", "@4")
	worker := sd.workers[task.ID]
	open := control.IncidentRequest{IncidentKey: control.IncidentKey{Class: "session", Cause: "idle", Target: task.ID, Generation: "g1"}}
	for _, name := range control.IncidentOps {
		for who, c := range map[string]control.Client{"worker": worker, "operator": sd.op} {
			_, err := c.Call(context.Background(), control.Request{Op: name, ID: "i1", Incident: &open})
			var p *control.Problem
			if !errors.As(err, &p) || p.Status != 403 {
				t.Errorf("%s by the %s: %v, want 403", name, who, err)
			}
		}
	}
	got, err := s.service.Execute(control.Actor{Name: "coordinator", Role: "coordinator"}, control.Request{Op: "incident-open", Key: "open/1", Incident: &open})
	if err != nil || got.Incident.Target != task.ID {
		t.Fatalf("the coordinator's open: %+v, %v", got.Incident, err)
	}
	tokenFile := filepath.Join(t.TempDir(), "server-token")
	writeFile(t, tokenFile, worker.Token+"\n")
	vars := map[string]string{"ENGINE_SERVER_URL": s.url(), "ENGINE_SERVER_TOKEN_FILE": tokenFile}
	for _, args := range [][]string{{"task", "stop", task.ID}, {"host", "pause", "devbox"}, {"task", "move", task.ID, "--host", "mac", "--yes"}, {"plan", "stop", plan.ID}} {
		var out bytes.Buffer
		code := Run(args, Env{In: strings.NewReader(""), Out: &out, Err: &out, Home: t.TempDir(), Getenv: func(k string) string { return vars[k] }})
		if code == 0 || !strings.Contains(out.String(), "operator") {
			t.Errorf("engine %s with a worker credential: exit %d: %s", strings.Join(args, " "), code, out.String())
		}
	}
	if st := sd.call(sd.op, control.Request{Op: "get", ID: task.ID}).Item; st.State != "running" || st.Held {
		t.Errorf("a refused worker command changed the task: %+v", st)
	}
}
