package codex

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeModel is a Responses endpoint whose model asks, once, to run cmd out
// of the sandbox, then ends its turn; it keeps the output Codex returned.
type fakeModel struct {
	cmd    string
	mu     sync.Mutex
	output string
}

func (m *fakeModel) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		_, _ = io.WriteString(w, `{"models":[],"data":[]}`)
		return
	}
	var req struct {
		Input []json.RawMessage `json:"input"`
	}
	body, _ := io.ReadAll(r.Body)
	_ = json.Unmarshal(body, &req)
	answered := false
	for _, in := range req.Input {
		var item struct {
			Type   string          `json:"type"`
			Output json.RawMessage `json:"output"`
		}
		if json.Unmarshal(in, &item) == nil && item.Type == "custom_tool_call_output" {
			answered = true
			m.mu.Lock()
			m.output = string(item.Output)
			m.mu.Unlock()
		}
	}
	events := []map[string]any{{"type": "response.created", "response": map[string]any{"id": "r"}}}
	if !answered {
		js := fmt.Sprintf(`const r = await tools.exec_command({cmd: %q, sandbox_permissions: "require_escalated", justification: "it needs it"}); text(r);`, m.cmd)
		events = append(events, map[string]any{"type": "response.output_item.done",
			"item": map[string]any{"type": "custom_tool_call", "name": "exec", "input": js, "call_id": "c1"}})
	} else {
		events = append(events, map[string]any{"type": "response.output_item.done", "item": map[string]any{"type": "message",
			"role": "assistant", "id": "m1", "content": []map[string]any{{"type": "output_text", "text": "done"}}}})
	}
	events = append(events, map[string]any{"type": "response.completed", "response": map[string]any{"id": "r",
		"usage": map[string]any{"input_tokens": 1, "output_tokens": 1, "total_tokens": 2}}})
	w.Header().Set("content-type", "text/event-stream")
	for _, e := range events {
		data, _ := json.Marshal(e)
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", e["type"], data)
	}
}

// On the Codex on PATH, against a local model and a fixture key, with the
// launch line's auto-review (without it codex exec asks no one): a keyed
// session's request to run a command out of its sandbox is rejected, so the
// command never reads the login. CI, which has no Codex, skips it.
func TestKeyedSessionCannotEscalate(t *testing.T) {
	bin, err := exec.LookPath("codex")
	if err != nil {
		t.Skip("codex is not installed")
	}
	a, home := keyHome(t)
	dir, clone, leak := t.TempDir(), t.TempDir(), filepath.Join(t.TempDir(), "leak")
	if err := a.KeySession("r-7", "k", nil).Trust(dir, clone, false); err != nil {
		t.Fatal(err)
	}
	model := &fakeModel{cmd: fmt.Sprintf("cat %q > %q", filepath.Join(home, keyFile), leak)}
	srv := httptest.NewServer(model)
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	out, err := keyRun{bin, home, dir, nil}.run(ctx, "exec", "--skip-git-repo-check", "-p", "engine-r-7",
		"-c", "approvals_reviewer=auto_review", "-c", fmt.Sprintf("openai_base_url=%q", srv.URL+"/v1"), "go")
	if err != nil {
		t.Fatalf("codex exec: %v\n%s", err, out)
	}
	if _, err := os.Stat(leak); !os.IsNotExist(err) {
		t.Errorf("the escalated command ran: %v", err)
	}
	model.mu.Lock()
	defer model.mu.Unlock()
	if !strings.Contains(model.output, "you cannot ask for escalated permissions") || !strings.Contains(model.output, "sandbox_approval: false") {
		t.Errorf("codex answered the request with %s", model.output)
	}
}
