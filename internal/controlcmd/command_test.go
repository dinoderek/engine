package controlcmd

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
)

func environment(t *testing.T) (Env, control.Service) {
	t.Helper()
	return environmentWith(t, nil)
}

// environmentWith is environment, its server reading the fleet from hosts.
func environmentWith(t *testing.T, hosts func() control.HostStatus) (Env, control.Service) {
	t.Helper()
	return environmentOf(t, control.Service{Hosts: hosts})
}

// environmentOf is environment, its server being svc on a store of its own.
func environmentOf(t *testing.T, svc control.Service) (Env, control.Service) {
	t.Helper()
	st, err := control.Open(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	svc.Store = st
	token := control.Secret()
	server := httptest.NewServer(control.Handler(svc, token, t.Logf))
	t.Cleanup(server.Close)
	return Env{In: strings.NewReader(""), Out: &bytes.Buffer{}, Err: &bytes.Buffer{}, Home: t.TempDir(), Getenv: func(string) string { return "" }, Client: &control.Client{URL: server.URL, Token: token}}, svc
}

func command(t *testing.T, e Env, args ...string) control.Response {
	t.Helper()
	e.Out.(*bytes.Buffer).Reset()
	e.Err.(*bytes.Buffer).Reset()
	if code := Main(args, e); code != 0 {
		t.Fatalf("%v: %d: %s", args, code, e.Err)
	}
	var out control.Response
	if err := json.Unmarshal(e.Out.(*bytes.Buffer).Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestCLIPlanTasksAndOperatorMessages(t *testing.T) {
	e, _ := environment(t)
	repo := command(t, e, "repo", "add", "--title", "Demo", "--slug", "owner/demo", "--remote", "ssh://example.test/demo", "--requires", "ios").Item
	if repo = command(t, e, "repo", "edit", repo.ID, "--version", "1", "--requires", "ios,docker").Item; !reflect.DeepEqual(repo.Requires, []string{"ios", "docker"}) {
		t.Fatalf("repo edit requires: %v", repo.Requires)
	}
	plan := command(t, e, "plan", "create", "--word", "demo", "--repo", repo.ID, "--title", "Feature", "--body", "Requirements").Item
	task := command(t, e, "task", "create", "--word", "demo", "--repo", repo.ID, "--plan", plan.ID, "--title", "Task", "--body", "## Outcome\nWorks\n## Tests\nProve it").Item
	command(t, e, "plan", "approve", plan.ID, "--version", "1")
	first := command(t, e, "run", plan.ID, "--request-key", "start")
	retry := command(t, e, "run", plan.ID, "--request-key", "start")
	if first.Item.Version != retry.Item.Version {
		t.Fatal("CLI intent retry changed version")
	}
	command(t, e, "plan", "stop", plan.ID)
	if command(t, e, "task", "show", task.ID).Item.Title != "Task" {
		t.Fatal("show")
	}
	if r, _, err := operation([]string{"plan", "cancel", plan.ID}); err != nil || r.Op != "cancel" {
		t.Fatalf("plan cancel: %+v %v", r, err)
	}
	if r, _, err := operation([]string{"task", "cancel", task.ID}); err != nil || r.Op != "task-cancel" {
		t.Fatalf("task cancel: %v", err)
	}
	if len(command(t, e, "task", "list", plan.ID).Items) != 1 {
		t.Fatal("list")
	}
	msg := command(t, e, "tell", task.ID, "Please inspect this", "--operator").Updates[0]
	command(t, e, "reply", itoa(msg.ID), "Investigating")
	if len(command(t, e, "inbox", "--operator").Updates) != 0 {
		t.Fatal("inbox")
	}
	if len(command(t, e, "updates", task.ID, "--after", itoa(msg.ID)).Updates) != 1 {
		t.Fatal("cursor")
	}
	command(t, e, "attempt", "list", task.ID)
	question := command(t, e, "ask", plan.ID, "May", "tasks", "change", "the", "API?").Updates[0]
	if code := Main([]string{"resolve", itoa(question.ID), "Approved", "--plan", plan.ID}, e); code != 1 || !strings.Contains(e.Err.(*bytes.Buffer).String(), "takes no plan") {
		t.Fatalf("resolve --plan exited %d: %s", code, e.Err)
	}
	resolved := command(t, e, "resolve", itoa(question.ID), "Approved", "for", "the", "plan").Updates
	if len(resolved) != 1 || resolved[0].Kind != "resolved" || resolved[0].Item != plan.ID || resolved[0].Body != "Approved for the plan" {
		t.Fatalf("resolve = %+v, want the plan's resolution", resolved)
	}
}

func itoa(n int) string { return fmt.Sprint(n) }

// Every task belongs to a plan, and only a plan is approved.
func TestCLITasksBelongToAPlan(t *testing.T) {
	e, _ := environment(t)
	repo := command(t, e, "repo", "add", "--title", "Demo", "--slug", "x/y", "--remote", "remote").Item
	if code := Main([]string{"task", "create", "--word", "demo", "--repo", repo.ID, "--title", "Alone"}, e); code != 1 || !strings.Contains(e.Err.(*bytes.Buffer).String(), "a task requires its plan") {
		t.Fatalf("a task without a plan exited %d: %s", code, e.Err)
	}
	if _, err := Parse([]string{"task", "approve", "t2", "--version", "1"}, e); err == nil || !strings.Contains(err.Error(), "requires a plan") {
		t.Fatalf("task approve parsed: %v", err)
	}
	if _, err := Parse([]string{"plan", "resume", "p2"}, e); err == nil || !strings.Contains(err.Error(), "requires a task") {
		t.Fatalf("plan resume parsed: %v", err)
	}
	if items := command(t, e, "task", "list").Items; len(items) != 0 {
		t.Fatalf("a rejected task was stored: %+v", items)
	}
}

func TestCLIMergeReadyRequestsTheCoordinatorsMerge(t *testing.T) {
	e, svc := environment(t)
	repo := command(t, e, "repo", "add", "--title", "Demo", "--slug", "x/y", "--remote", "remote").Item
	plan := command(t, e, "plan", "create", "--word", "demo", "--repo", repo.ID, "--title", "Feature").Item
	command(t, e, "plan", "approve", plan.ID, "--version", "1")
	command(t, e, "run", plan.ID)
	task := command(t, e, "task", "create", "--word", "demo", "--repo", repo.ID, "--plan", plan.ID, "--title", "Build").Item
	at, err := svc.Dispatch(*task, "devbox", "claude", "", "dispatch")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	e.Getenv = func(k string) string {
		return map[string]string{"ENGINE_RUN_DIR": dir, "ENGINE_ATTEMPT_ID": at.Attempt.ID}[k]
	}
	e.Client.Token = at.Credential
	head := strings.Repeat("a", 40)
	pr := fmt.Sprintf("https://github.com/x/y/pull/%d", 7)
	command(t, e, "task", "state", task.ID, "--version", itoa(at.Item.Version), "--state", "in-review", "--pr", pr)
	args := []string{"task", "merge-ready", task.ID, "--pr", pr, "--head", head, "--method", "squash", "--verdict", "APPROVED"}
	out := command(t, e, args...)
	if u := out.Updates[0]; u.Kind != "merge-request" || u.Merge == nil || *u.Merge != (control.MergeRequest{PR: pr, Head: head, Method: "squash", Verdict: "APPROVED"}) {
		t.Fatalf("update %+v", u)
	}
	queue := command(t, e, "merge-queue", repo.ID).Queue
	if len(queue) != 1 || queue[0].Task != task.ID || queue[0].Head != head || queue[0].Phase != control.QueueWaiting {
		t.Fatalf("merge-queue %+v", queue)
	}
	if shown := command(t, e, "task", "show", task.ID).Queue; len(shown) != 1 || shown[0].Seq != out.Updates[0].ID {
		t.Fatalf("task show queue %+v", shown)
	}
	for _, removed := range [][]string{{"lock", "acquire"}, {"merge-queue"}} {
		if _, err := Parse(removed, e); err == nil {
			t.Fatalf("%v parsed", removed)
		}
	}
	if code := Main(append(args[:len(args)-1], "CHANGES_REQUESTED"), e); code != 1 {
		t.Fatal("an unapproved merge was requested")
	}
	if _, err := Parse([]string{"plan", "merge-ready", "p1"}, e); err == nil {
		t.Fatal("a plan merge was parsed")
	}
}

func TestCLIParsingFilesAndFailures(t *testing.T) {
	e, _ := environment(t)
	e.In = strings.NewReader("card from stdin")
	r, err := Parse([]string{"task", "create", "--word", "demo", "--repo", "r1", "--title", "Task", "--body-file", "-", "--depends", "t2,t3", "--requires", "linux,docker"}, e)
	if err != nil || r.Item.Body != "card from stdin" || len(r.Item.Depends) != 2 || len(r.Item.Requires) != 2 {
		t.Fatal(r, err)
	}
	e.In = strings.NewReader("message")
	r, err = Parse([]string{"tell", "t3", "-"}, e)
	if err != nil || r.Body != "message" {
		t.Fatal(r, err)
	}
	for _, args := range [][]string{
		{"unknown"}, {"task"}, {"attempt", "bad"}, {"task", "bad"}, {"task", "show"},
		{"reply", "bad", "text"}, {"reply"}, {"task", "show", "t1", "unexpected"},
		{"task", "create", "--bad"}, {"task", "create", "--body-file", "/missing"},
	} {
		if _, err = Parse(args, e); err == nil {
			t.Fatal(args)
		}
	}
	if code := Main(nil, e); code != 2 {
		t.Fatal(code)
	}
	if code := Main([]string{"nonsense"}, e); code != 2 {
		t.Fatal(code)
	}
	if code := Main([]string{"task", "show", "missing"}, e); code != 1 {
		t.Fatal(code)
	}
	e.Client = nil
	if code := Main([]string{"inbox"}, e); code != 1 {
		t.Fatal(code)
	}
}

func TestServeCancellationAndCredentialValidation(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	started := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- Serve(ctx, ln, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "ok") }), func(ctx context.Context) { close(started); <-ctx.Done() })
	}()
	<-started
	cancel()
	if err = <-done; err != nil {
		t.Fatal(err)
	}
	e, _ := environment(t)
	if code := Main([]string{"serve", "--foreground", "--token-file", "/missing", "--db", filepath.Join(t.TempDir(), "db")}, e); code != 1 {
		t.Fatal(code)
	}
	if code := Main([]string{"serve", "--bad"}, e); code != 2 {
		t.Fatal(code)
	}
}

func TestParseMergeExtend(t *testing.T) {
	e := Env{Getenv: func(string) string { return "" }}
	r, err := Parse([]string{"task", "merge-extend", "t7", "--body", "waiting for gates"}, e)
	if err != nil || r.Op != "merge-extend" || r.ID != "t7" || r.Body != "waiting for gates" || r.Key == "" {
		t.Fatal(r, err)
	}
	if _, err := Parse([]string{"plan", "merge-extend", "p1"}, e); err == nil {
		t.Fatal("accepted a plan")
	}
}

func TestParseMergeApprovalAndItsOffer(t *testing.T) {
	e := Env{Getenv: func(string) string { return "" }}
	r, err := Parse([]string{"task", "merge-approve", "t7", "--head", "abc", "--body", "tested for 94 minutes"}, e)
	if err != nil || r.Op != "merge-approve" || r.ID != "t7" || r.MergeHead != "abc" || r.Body != "tested for 94 minutes" || r.Merge != nil {
		t.Fatal(r, err)
	}
	r, err = Parse([]string{"ask", "t7", "Merge it?", "--choice", "Refresh first", "--merge-head", "abc", "--recommend", "1"}, e)
	if err != nil || r.MergeHead != "abc" || len(r.Choices) != 1 || *r.Recommended != 1 {
		t.Fatal(r, err)
	}
	for _, args := range [][]string{{"plan", "merge-approve", "p1", "--head", "abc"}, {"tell", "t7", "Merge it", "--merge-head", "abc"}} {
		if _, err := Parse(args, e); err == nil {
			t.Errorf("accepted %v", args)
		}
	}
}
