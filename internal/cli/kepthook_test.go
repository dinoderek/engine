package cli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/harness"
	"github.com/dinoderek/engine/internal/harness/harnesstest"
	"github.com/dinoderek/engine/internal/session"
)

// keptHooks is the run directory of a kept session on the conversation c1,
// whose server records the operator's text it is sent; hook runs an engine
// hook in the window's environment.
type keptHooks struct {
	dir    string
	mu     sync.Mutex
	posted []string
}

func newKeptHooks(t *testing.T) *keptHooks {
	t.Helper()
	k := &keptHooks{dir: t.TempDir()}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req control.Request
		_ = json.NewDecoder(r.Body).Decode(&req)
		k.mu.Lock()
		defer k.mu.Unlock()
		if req.Pane == nil || req.Pane.Signature == "" {
			t.Errorf("unsigned: %+v", req)
		}
		k.posted = append(k.posted, req.Body)
		_ = json.NewEncoder(w).Encode(control.Response{Updates: []control.Update{{ID: 7}}})
	}))
	t.Cleanup(srv.Close)
	conn, _ := json.Marshal(struct{ URL, Attempt string }{srv.URL, "a7"})
	for name, data := range map[string]string{"server-session.json": string(conn), "server-token": strings.Repeat("c", 64) + "\n"} {
		if err := os.WriteFile(filepath.Join(k.dir, name), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := session.NewPaneKey(k.dir); err != nil {
		t.Fatal(err)
	}
	if err := session.OpenConversation(k.dir, "fake", "c1"); err != nil {
		t.Fatal(err)
	}
	return k
}

func (k *keptHooks) hook(t *testing.T, entry, harnessName, event string) {
	t.Helper()
	f, other := &harnesstest.Fake{Called: "fake", Named: true}, &harnesstest.Fake{Called: "other"}
	var errs bytes.Buffer
	env := Env{In: strings.NewReader(event), Out: &errs, Err: &errs, Home: t.TempDir(), Now: func() time.Time { return stateAt }, Harnesses: harness.NewAdapters(f, other),
		Getenv: func(name string) string { return map[string]string{session.RunDirVar: k.dir}[name] }}
	if code := Run([]string{"hook", entry, "--harness", harnessName}, env); code != 0 {
		t.Errorf("%s %s: exit %d, %s", entry, event, code, errs.String())
	}
}

func (k *keptHooks) main(t *testing.T) string {
	t.Helper()
	c, _, err := session.ReadConversation(k.dir)
	if err != nil {
		t.Fatal(err)
	}
	return c.Main()
}

func prompt(id, text string) string {
	return `{"kind":"prompt-submitted","name":"P","session_id":"` + id + `","prompt":"` + text + `"}`
}

// The operator's clear moves the window to the conversation that follows,
// whose typed text still reaches the server. A child process has the same
// environment, and moves, says and tells nothing.
func TestTheHooksFollowTheMainConversation(t *testing.T) {
	t.Parallel()
	k := newKeptHooks(t)
	start, end := `{"kind":"session-started","session_id":"`, `{"kind":"session-ended","session_id":"`
	k.hook(t, "conversation", "fake", start+`c1"}`)
	k.hook(t, "prompt", "fake", prompt("c1", "before"))
	k.hook(t, "state", "fake", prompt("c1", "before"))

	k.hook(t, "conversation", "fake", start+`child"}`)
	k.hook(t, "prompt", "fake", prompt("child", "a child's"))
	k.hook(t, "state", "fake", `{"kind":"turn-stopped","name":"Halt","session_id":"child"}`)
	k.hook(t, "conversation", "fake", end+`child"}`)
	k.hook(t, "conversation", "other", end+`c1","cleared":true}`)
	if st, ok := session.ReadHarnessState(k.dir); k.main(t) != "c1" || !ok || st.SessionID != "c1" || st.State != session.StateWorking {
		t.Errorf("after a child: conversation %s, state %+v", k.main(t), st)
	}

	k.hook(t, "conversation", "fake", end+`c1","cleared":true}`)
	k.hook(t, "conversation", "fake", start+`c2","cleared":true}`)
	k.hook(t, "prompt", "fake", prompt("c2", "after"))
	k.hook(t, "state", "fake", `{"kind":"turn-stopped","name":"Halt","session_id":"c2"}`)
	k.hook(t, "prompt", "fake", prompt("child", "another child's"))
	if st, _ := session.ReadHarnessState(k.dir); k.main(t) != "c2" || st.SessionID != "c2" {
		t.Errorf("after a clear: conversation %s, state %+v", k.main(t), st)
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if got := strings.Join(k.posted, "|"); got != "before|after" {
		t.Errorf("the server got %q", got)
	}
}

func TestTheConversationHookRecordsACompaction(t *testing.T) {
	t.Parallel()
	k := newKeptHooks(t)
	for _, step := range []struct {
		event      string
		compacting bool
	}{
		{`{"kind":"compaction-started","session_id":"child"}`, false},
		{`{"kind":"compaction-started","session_id":"c1"}`, true},
		{`{"kind":"compaction-ended","session_id":"c1"}`, false},
	} {
		k.hook(t, "conversation", "fake", step.event)
		if c, _, _ := session.ReadConversation(k.dir); c.Compacting() != step.compacting {
			t.Errorf("%s: %+v", step.event, c)
		}
	}
	// A task's run names no conversation: the hook leaves it as it is.
	task := &keptHooks{dir: t.TempDir()}
	task.hook(t, "conversation", "fake", `{"kind":"session-started","session_id":"c1"}`)
	if left, _ := os.ReadDir(task.dir); len(left) != 0 {
		t.Errorf("the hook wrote %v in a task's run", left)
	}
}
