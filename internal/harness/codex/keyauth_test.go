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
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/harness"
	"github.com/dinoderek/engine/internal/hosts"
)

// authModel is a Responses endpoint that keeps the Authorization of each
// turn and ends it with a message.
type authModel struct {
	mu   sync.Mutex
	auth []string
}

func (m *authModel) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		_, _ = io.WriteString(w, `{"models":[],"data":[]}`)
		return
	}
	m.mu.Lock()
	m.auth = append(m.auth, r.Header.Get("Authorization"))
	m.mu.Unlock()
	w.Header().Set("content-type", "text/event-stream")
	for _, e := range []map[string]any{
		{"type": "response.created", "response": map[string]any{"id": "r"}},
		{"type": "response.output_item.done", "item": map[string]any{"type": "message", "role": "assistant", "id": "m1",
			"content": []map[string]any{{"type": "output_text", "text": "done"}}}},
		{"type": "response.completed", "response": map[string]any{"id": "r",
			"usage": map[string]any{"input_tokens": 1, "output_tokens": 1, "total_tokens": 2}}},
	} {
		data, _ := json.Marshal(e)
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", e["type"], data)
	}
}

// On the Codex on PATH, a turn run as a keyed window runs it, with its Env
// and profile, against a local endpoint and a fixture key: it authenticates
// with the key home's login, though the window inherited another key, an
// endpoint and a home, and the launch line selects an alternate provider.
// CI, which has no Codex, skips it.
func TestKeyedSessionAuthenticatesWithItsKey(t *testing.T) {
	t.Parallel()
	bin, err := exec.LookPath("codex")
	if err != nil {
		t.Skip("codex is not installed")
	}
	a, _ := keyHome(t)
	dir := t.TempDir()
	l := a.KeySession("r-7", "k")
	if err := l.Trust(dir, t.TempDir(), false); err != nil {
		t.Fatal(err)
	}
	model := &authModel{}
	srv := httptest.NewServer(model)
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	args := l.Args(harness.Launch{Kickoff: "go"})
	endpoint := hosts.ShellWord("openai_base_url=" + TOMLString(openAIEndpoint))
	if !strings.Contains(args, endpoint) {
		t.Fatal("keyed launch did not select the OpenAI API endpoint")
	}
	args = strings.Replace(args, endpoint, hosts.ShellWord("openai_base_url="+TOMLString(srv.URL+"/v1")), 1)
	// Plugins off: Codex would otherwise clone its curated plugins from the
	// network into the key home, in the background, past the turn's end and
	// into the temporary directory's cleanup.
	line := hosts.ShellWord(bin) + " exec --skip-git-repo-check -c features.plugins=false -c model_provider=alternate -c openai_base_url=http://127.0.0.1:1/v1"
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", l.Env(false)+line+args)
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + a.env.Home, "OPENAI_API_KEY=sk-inherited", "CODEX_API_KEY=sk-inherited-codex",
		"CODEX_HOME=" + t.TempDir(), "OPENAI_BASE_URL=http://127.0.0.1:2/v1"}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("codex exec: %v\n%s", err, out)
	}
	model.mu.Lock()
	defer model.mu.Unlock()
	if len(model.auth) == 0 {
		t.Fatal("codex made no request")
	}
	for _, auth := range model.auth {
		if auth != "Bearer "+fixtureKey {
			t.Errorf("a request authenticated with %q", auth)
		}
	}
}
