package controlcmd

import (
	"bytes"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
)

func TestTaskStopAndResumeParseAsTaskOps(t *testing.T) {
	e := Env{In: strings.NewReader(""), Getenv: func(string) string { return "" }}
	for args, want := range map[string]string{"task stop t4": "task-stop", "task resume t4": "task-resume", "plan stop p2": "stop"} {
		r, err := Parse(strings.Fields(args), e)
		if err != nil || r.Op != want || r.ID != strings.Fields(args)[2] {
			t.Errorf("%s: %+v, %v", args, r, err)
		}
	}
	for _, args := range []string{"task stop", "task resume t4 extra", "repo stop r1", "plan resume p2"} {
		if _, err := Parse(strings.Fields(args), e); err == nil {
			t.Errorf("%s parsed", args)
		}
	}
	for _, line := range []string{"engine task stop <task-id> [--why <text>] ", "engine plan stop <plan-id> [--why <text>] ", "engine task resume <task-id>\n"} {
		if !strings.Contains(Usage, line) {
			t.Errorf("the usage does not show %q", line)
		}
	}
}

func TestAStopsReasonIsItsBody(t *testing.T) {
	e := Env{In: strings.NewReader("From stdin.\n"), Getenv: func(string) string { return "" }}
	for _, args := range [][]string{{"task", "stop", "t4", "--why", " Pause it "}, {"plan", "stop", "p2", "--why", "Pause it"}} {
		if r, err := Parse(args, e); err != nil || r.Body != "Pause it" || r.Lead != "" || r.Detail != "" {
			t.Errorf("%v: %+v, %v", args, r, err)
		}
	}
	if r, err := Parse([]string{"task", "stop", "t4", "--why-file", "-"}, e); err != nil || r.Body != "From stdin." {
		t.Errorf("a reason from standard input: %+v, %v", r, err)
	}
	if _, err := Parse([]string{"task", "resume", "t4", "--why", "x"}, e); err == nil {
		t.Error("task resume took a reason")
	}
}

func TestASessionStopsItsTaskWithAReasonAndNeverResumesIt(t *testing.T) {
	e, svc := environment(t)
	repo := command(t, e, "repo", "add", "--title", "Demo", "--slug", "owner/demo", "--remote", "ssh://example.test/demo").Item
	plan := command(t, e, "plan", "create", "--word", "demo", "--repo", repo.ID, "--title", "Feature", "--body", "Requirements").Item
	task := command(t, e, "task", "create", "--word", "demo", "--repo", repo.ID, "--plan", plan.ID, "--title", "Task", "--body", "## Outcome\nWorks\n").Item
	command(t, e, "plan", "approve", plan.ID, "--version", "1")
	// An idle task has no execution to stop.
	if code := Main([]string{"task", "stop", task.ID}, e); code != 1 || !strings.Contains(e.Err.(*bytes.Buffer).String(), "no running execution to stop") {
		t.Fatalf("stopping an idle task exited %d: %s", code, e.Err)
	}
	operator := control.Actor{Name: "operator", Role: "operator"}
	out, err := svc.Execute(operator, control.Request{Op: "claim", ID: task.ID, Body: "devbox", State: "claude", Key: "dispatch"})
	if err != nil {
		t.Fatal(err)
	}
	if err = svc.SetAttempt(out.Attempt.ID, "running", "@1"); err != nil {
		t.Fatal(err)
	}
	worker := e
	worker.Client = &control.Client{URL: e.Client.URL, Token: out.Credential}
	worker.Out, worker.Err = &bytes.Buffer{}, &bytes.Buffer{}
	for verb, want := range map[string]string{"stop": "say why with --why", "resume": "requires the operator"} {
		if code := Main([]string{"task", verb, task.ID}, worker); code != 1 || !strings.Contains(worker.Err.(*bytes.Buffer).String(), want) {
			t.Errorf("a worker's task %s exited %d: %s", verb, code, worker.Err)
		}
	}
	stopped := command(t, worker, "task", "stop", task.ID, "--why", "Paused")
	if stopped.Item.ID != task.ID || stopped.Item.State != "todo" || !stopped.Item.Held || stopped.Attempt.Reason != control.EndStopped {
		t.Fatalf("stop printed %+v, attempt %+v", stopped.Item, stopped.Attempt)
	}
	if !strings.Contains(stopped.Next, "End your turn") {
		t.Errorf("the reply does not say what to do next: %q", stopped.Next)
	}
	if got := command(t, e, "task", "show", task.ID).Item; !got.Held {
		t.Fatalf("show lost the hold: %+v", got)
	}
	resumed := command(t, e, "task", "resume", task.ID)
	if resumed.Item.Held || resumed.Item.State != "todo" {
		t.Fatalf("resume printed %+v", resumed.Item)
	}
	if code := Main([]string{"task", "resume", task.ID}, e); code != 1 || !strings.Contains(e.Err.(*bytes.Buffer).String(), "is not held") {
		t.Fatalf("resuming a task that is not held exited %d: %s", code, e.Err)
	}
}
