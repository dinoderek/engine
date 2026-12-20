package control

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

// keyCheck accepts keys k and k2 for harness codex, and refuses the rest as
// the fleet config would.
func keyCheck(name, harness string) error {
	if name != "k" && name != "k2" {
		return fmt.Errorf("api key %q is not declared", name)
	}
	if harness != "codex" {
		return fmt.Errorf("api key %q is not declared for harness %q", name, harness)
	}
	return nil
}

func keyedTask(repo, plan, key string) Item {
	return Item{Kind: "task", Repo: repo, Plan: plan, Title: "Build", Body: "## Outcome\nWorks", Harness: "codex", APIKeyName: key}
}

// refused is the problem s gives r, which must be one.
func refused(t *testing.T, s Service, r Request) *Problem {
	t.Helper()
	r.Key = Secret()
	_, err := s.Execute(op, r)
	var p *Problem
	if !errors.As(err, &p) {
		t.Fatalf("%s: got %v, want a problem", r.Op, err)
	}
	return p
}

func allAttempts(t *testing.T, st *Store) []Attempt {
	t.Helper()
	var out []Attempt
	if err := st.Read(context.Background(), func(tx *Tx) error {
		out = fetchAll[Attempt](tx, "SELECT data FROM attempts")
		return tx.err
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestRecordsFromBeforeTheFieldReadWithoutAnAPIKey(t *testing.T) {
	t.Parallel()
	st := openAt(t, fixtureDB(t))
	s := Service{Store: st, Now: fixtureNow, CheckAPIKey: keyCheck}
	tasks := call(t, s, op, Request{Op: "list", State: "task"}).Items
	attempts := allAttempts(t, st)
	if len(tasks) == 0 || len(attempts) == 0 {
		t.Fatalf("the fixture has %d tasks and %d attempts", len(tasks), len(attempts))
	}
	for _, item := range tasks {
		if item.APIKeyName != "" {
			t.Errorf("%s reads api key %q", item.ID, item.APIKeyName)
		}
	}
	for _, at := range attempts {
		if at.APIKeyName != "" {
			t.Errorf("%s reads api key %q", at.ID, at.APIKeyName)
		}
	}
}

func TestATaskSetsChangesAndClearsItsAPIKey(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "control.db")
	s := Service{Store: openAt(t, path), CheckAPIKey: keyCheck}
	repo, plan := repoPlan(t, s)
	task := *call(t, s, op, Request{Op: "create", PinReason: "Operator selected the test harness", Item: keyedTask(repo.ID, plan.ID, "k")}).Item
	if task.APIKeyName != "k" {
		t.Fatalf("created %+v", task)
	}
	edit := keyedTask("", "", "k2")
	reject(t, s, op, Request{Op: "edit", ID: task.ID, Version: task.Version + 1, Item: edit}, 409)
	task = *call(t, s, op, Request{Op: "edit", ID: task.ID, Version: task.Version, Item: edit}).Item
	if task.APIKeyName != "k2" || task.Version != 2 {
		t.Fatalf("changed %+v", task)
	}
	if err := s.Store.Close(); err != nil {
		t.Fatal(err)
	}
	s.Store = openAt(t, path)
	if got := call(t, s, op, Request{Op: "get", ID: task.ID}).Item; got.APIKeyName != "k2" {
		t.Fatalf("reopened %+v", got)
	}
	task = *call(t, s, op, Request{Op: "edit", ID: task.ID, Version: task.Version, Item: keyedTask("", "", "")}).Item
	if task.APIKeyName != "" || task.Harness != "codex" {
		t.Fatalf("cleared %+v", task)
	}
	unkeyed := *call(t, s, op, Request{Op: "edit", ID: task.ID, Version: task.Version, PinReason: "Return to automatic placement", Item: Item{Title: "Plain"}}).Item
	if unkeyed.APIKeyName != "" || unkeyed.Harness != "" {
		t.Fatalf("unkeyed edit %+v", unkeyed)
	}
}

func TestAnAPIKeySelectionIsRefusedWithItsReason(t *testing.T) {
	t.Parallel()
	s := service(t)
	s.CheckAPIKey = keyCheck
	repo, plan := repoPlan(t, s)
	cases := []struct {
		item Item
		want string
	}{
		{keyedTask(repo.ID, plan.ID, "other"), `api key "other" is not declared`},
		{Item{Kind: "task", Repo: repo.ID, Plan: plan.ID, Title: "Build", APIKeyName: "k"}, `api key "k" is not declared for harness ""`},
		{Item{Kind: "task", Repo: repo.ID, Plan: plan.ID, Title: "Build", Harness: "claude", APIKeyName: "k"}, `for harness "claude"`},
		{Item{Kind: "plan", Repo: repo.ID, Title: "Plan", Harness: "codex", APIKeyName: "k"}, "only a task selects an api key"},
	}
	for _, c := range cases {
		p := refused(t, s, Request{Op: "create", Item: c.item})
		if p.Status != 400 || !strings.Contains(p.Message, c.want) {
			t.Errorf("%+v: %d %s, want 400 %q", c.item, p.Status, p.Message, c.want)
		}
	}
	task := newTask(t, s, repo.ID, plan.ID)
	if p := refused(t, s, Request{Op: "edit", ID: task.ID, Version: task.Version, Item: keyedTask("", "", "other")}); p.Status != 400 {
		t.Errorf("edit: %v", p)
	}
	s.CheckAPIKey = func(string, string) error { return &Problem{Status: 503, Message: "config unreadable"} }
	if p := refused(t, s, Request{Op: "create", Item: keyedTask(repo.ID, plan.ID, "k")}); p.Status != 503 {
		t.Errorf("a problem's status: %v", p)
	}
	s.CheckAPIKey = nil
	if p := refused(t, s, Request{Op: "create", Item: keyedTask(repo.ID, plan.ID, "k")}); p.Status != 400 || !strings.Contains(p.Message, "reads no api key declarations") {
		t.Errorf("no check: %v", p)
	}
	if got := call(t, s, op, Request{Op: "create", PinReason: "Operator selected the test harness", Item: keyedTask(repo.ID, plan.ID, "")}).Item; got.APIKeyName != "" {
		t.Errorf("an unkeyed task needs no check: %+v", got)
	}
}

func TestAnAttemptKeepsItsAPIKeySnapshot(t *testing.T) {
	t.Parallel()
	s := service(t)
	s.CheckAPIKey = keyCheck
	repo, plan := repoPlan(t, s)
	task := *call(t, s, op, Request{Op: "create", PinReason: "Operator selected the test harness", Item: keyedTask(repo.ID, plan.ID, "k")}).Item
	approve(t, s, plan)
	out := call(t, s, op, Request{Op: "claim", ID: task.ID, Body: "devbox", State: "codex"})
	first := *out.Attempt
	if first.APIKeyName != "k" {
		t.Fatalf("dispatched %+v", first)
	}
	task = *out.Item
	for _, key := range []string{"k2", "", "k"} {
		reject(t, s, op, Request{Op: "edit", ID: task.ID, Version: task.Version, Item: keyedTask("", "", key)}, 409)
	}
	if err := s.SetAttempt(first.ID, "ended", ""); err != nil {
		t.Fatal(err)
	}
	task = *call(t, s, op, Request{Op: "edit", ID: task.ID, Version: task.Version, Item: keyedTask("", "", "k2")}).Item
	out = call(t, s, op, Request{Op: "claim", ID: task.ID, Body: "devbox", State: "codex"})
	attempts := call(t, s, op, Request{Op: "attempts", ID: task.ID}).Attempts
	if len(attempts) != 2 || attempts[0].APIKeyName != "k" || attempts[1].APIKeyName != "k2" || out.Attempt.APIKeyName != "k2" {
		t.Fatalf("attempts %+v", attempts)
	}
}

// post sends body to h's /v1/command as the operator, and returns the status
// and the reply.
func post(t *testing.T, h http.Handler, token, body string) (int, string) {
	t.Helper()
	req := httptest.NewRequest("POST", "/v1/command", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr.Code, rr.Body.String()
}

func TestTheV1APICarriesTheAPIKeyName(t *testing.T) {
	t.Parallel()
	s := service(t)
	s.CheckAPIKey = keyCheck
	repo, plan := repoPlan(t, s)
	token := Secret()
	h := Handler(s, token, t.Logf)
	item := `"item":{"kind":"task","repo":"` + repo.ID + `","plan":"` + plan.ID + `","title":"Build","harness":"codex","api_key_name":`
	code, reply := post(t, h, token, `{"op":"create","key":"missing-reason",`+item+`"k"}}`)
	if code != 400 || !strings.Contains(reply, "--pin-reason") {
		t.Fatalf("a keyed task without a pin decision: %d %s", code, reply)
	}
	code, reply = post(t, h, token, `{"op":"create","key":"c1","pin_reason":"Operator selected the test harness",`+item+`"k"}}`)
	if code != 200 || !strings.Contains(reply, `"api_key_name":"k"`) {
		t.Fatalf("create: %d %s", code, reply)
	}
	var created Response
	if err := json.Unmarshal([]byte(reply), &created); err != nil {
		t.Fatal(err)
	}
	id := created.Item.ID
	code, reply = post(t, h, token, `{"op":"get","id":"`+id+`"}`)
	if code != 200 || !strings.Contains(reply, `"api_key_name":"k"`) {
		t.Fatalf("read: %d %s", code, reply)
	}
	code, reply = post(t, h, token, `{"op":"edit","key":"e1","id":"`+id+`","version":1,"item":{"title":"Build","harness":"codex","api_key_name":"k2"}}`)
	if code != 200 || !strings.Contains(reply, `"api_key_name":"k2"`) {
		t.Fatalf("edit: %d %s", code, reply)
	}
	code, reply = post(t, h, token, `{"op":"create","key":"c2",`+item+`"nope"}}`)
	if code != 400 || !strings.Contains(reply, `api key \"nope\" is not declared`) {
		t.Fatalf("an undeclared key: %d %s", code, reply)
	}
	code, reply = post(t, h, token, `{"op":"get","id":"`+repo.ID+`"}`)
	if code != 200 || strings.Contains(reply, "api_key_name") {
		t.Fatalf("an unkeyed read: %d %s", code, reply)
	}
}
