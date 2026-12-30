package cli

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
)

// The queue reaches the server's command layer for the operator, and is
// refused to a session.
func TestQueueCLI(t *testing.T) {
	t.Parallel()
	s := newControlStack(t)
	const worker = "a-worker-credential-of-32-characters"
	if err := s.service.Store.Write(t.Context(), func(tx *control.Tx) error {
		tx.PutItem(control.Item{ID: "t1", Kind: "task", State: "running", Attempt: "a1"})
		tx.PutAttempt(control.Attempt{ID: "a1", Item: "t1", State: "running"})
		tx.PutCredential(fmt.Sprintf("%x", sha256.Sum256([]byte(worker))), control.Actor{Name: "a1", Role: "worker", Attempt: "a1"})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	run := func(credential string, args ...string) (int, string, string) {
		home := t.TempDir()
		token := filepath.Join(home, "token")
		if err := os.WriteFile(token, []byte(credential), 0o600); err != nil {
			t.Fatal(err)
		}
		vars := map[string]string{"ENGINE_SERVER_URL": s.url(), "ENGINE_SERVER_TOKEN_FILE": token}
		var out, errs bytes.Buffer
		code := Run(append([]string{"queue"}, args...), Env{Out: &out, Err: &errs, Home: home, Getenv: func(k string) string { return vars[k] }})
		return code, out.String(), errs.String()
	}
	code, out, errs := run(s.token, "--json")
	var got control.FleetQueue
	if err := json.Unmarshal([]byte(out), &got); code != 0 || err != nil || len(got.Sessions) != 1 || got.Sessions[0].ID != "t1" {
		t.Fatalf("exit %d, %v, %s%s", code, err, out, errs)
	}
	for _, args := range [][]string{nil, {"--watch"}} {
		if code, out, errs = run(worker, args...); code != 1 || out != "" || !strings.Contains(errs, "operator") {
			t.Errorf("a session, %v: exit %d, %q, %q", args, code, out, errs)
		}
	}
}
