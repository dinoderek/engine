package cli

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
)

// TestPlanShowGivesTheModeAndGateContractBeforeApproval runs the delivery
// commands through cli.Run against a real server, and reads the plan back
// before it is approved.
func TestPlanShowGivesTheModeAndGateContractBeforeApproval(t *testing.T) {
	t.Parallel()
	st, err := control.Open(filepath.Join(t.TempDir(), "control.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	token := control.Secret()
	server := httptest.NewServer(control.Handler(control.Service{Store: st}, token, t.Logf))
	t.Cleanup(server.Close)
	path := filepath.Join(t.TempDir(), "token")
	if err = os.WriteFile(path, []byte(token), 0o600); err != nil {
		t.Fatal(err)
	}
	run := func(want int, args ...string) map[string]any {
		t.Helper()
		var out, errOut bytes.Buffer
		env := Env{Out: &out, Err: &errOut, Home: t.TempDir(), Getenv: func(k string) string {
			return map[string]string{"ENGINE_SERVER_URL": server.URL, "ENGINE_SERVER_TOKEN_FILE": path}[k]
		}}
		if code := Run(args, env); code != want {
			t.Fatalf("%v: exit %d, want %d: %s", args, code, want, &errOut)
		}
		var got map[string]any
		_ = json.Unmarshal(out.Bytes(), &got)
		return got
	}
	run(0, "repo", "add", "--title", "Demo", "--slug", "owner/demo", "--remote", "remote")
	run(1, "repo", "delivery", "r1", "--version", "7", "--delivery", "plan")
	run(2, "repo", "gates", "r1", "--version", "1", "--focused", "make x")
	run(0, "repo", "gates", "r1", "--version", "1", "--focused", "make test-impacted", "--full", "make test", "--check", "ci/tier1")
	run(1, "plan", "create", "--word", "demo", "--repo", "r1", "--title", "Feature", "--delivery", "branch")
	run(0, "plan", "create", "--word", "demo", "--repo", "r1", "--title", "Feature", "--delivery", "plan")
	plan := run(0, "plan", "show", "DEMO-DEMO-P2")["item"].(map[string]any)
	gates := map[string]any{"focused": "make test-impacted", "full": "make test", "checks": []any{"ci/tier1"}}
	branch, _ := plan["integration"].(map[string]any)["branch"].(string)
	if plan["state"] != "prepare" || plan["delivery"] != "plan" || !reflect.DeepEqual(plan["gates"], gates) || !strings.HasPrefix(branch, "engine-delivery/p2-") {
		t.Fatalf("plan show before approval: %v", plan)
	}
}

func TestNamedServerRouting(t *testing.T) {
	t.Parallel()
	for _, verb := range []string{"run", "tell", "attach", "lint"} {
		for _, ref := range []string{"P234", "eng-fix-t15", "ENG-P3"} {
			if !serverCommand([]string{verb, ref}) {
				t.Errorf("%s %s routed outside server", verb, ref)
			}
		}
	}
	if !serverCommand([]string{"do"}) {
		t.Error("do routed outside server")
	}
}
