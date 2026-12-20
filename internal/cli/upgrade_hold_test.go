package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
)

// heldStack is a control server holding host for an upgrade to commit, and
// env pointed at it with the operator's credential.
func heldStack(t *testing.T, env *Env, host, commit string) *controlStack {
	t.Helper()
	stack := newControlStack(t)
	if err := stack.service.HoldForUpgrade("run-a", commit, []string{host}); err != nil {
		t.Fatal(err)
	}
	token := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(token, []byte(stack.token), 0o600); err != nil {
		t.Fatal(err)
	}
	env.Getenv = func(k string) string {
		return map[string]string{"ENGINE_SERVER_URL": stack.url(), "ENGINE_SERVER_TOKEN_FILE": token}[k]
	}
	return stack
}

// The release the setup step asks for reaches the server: a release by
// another commit lifts nothing; one by the hold's commit, as an explicit
// setup on that engine names it, lifts it.
func TestSetupsReleaseLiftsTheMatchingHoldOnTheServer(t *testing.T) {
	t.Parallel()
	env, _, _ := setupEnv(t)
	commit := "abc1234" + strings.Repeat("0", 33)
	stack := heldStack(t, &env, "mac", commit)
	release := releaseHold(context.Background(), env)
	if lifted, err := release("mac", "", "d8c1744aa2b3"); err != nil || lifted || stack.hostRecord("mac").Upgrade == nil {
		t.Fatalf("another commit's release: %v, %v", lifted, err)
	}
	if lifted, err := release("mac", "", "abc123400000"); err != nil || !lifted || stack.hostRecord("mac").Upgrade != nil {
		t.Fatalf("the commit's release: %v, %v", lifted, err)
	}
	env.Getenv = func(string) string { return "" }
	if _, err := releaseHold(context.Background(), env)("mac", "run-a", ""); err == nil {
		t.Error("a release with no server credential succeeded")
	}
}

// engine setup --upgrade, as engine upgrade runs it, leaves the readiness
// sweep to the coordinator and keeps the hold while an item is open; the
// operator's engine setup keeps its sweep.
func TestSetupCommandLineDefersReadinessOnlyForAnUpgrade(t *testing.T) {
	t.Parallel()
	env, out, _ := setupEnv(t)
	stack := heldStack(t, &env, "mac", "abc1234"+strings.Repeat("0", 33))
	if code := Run([]string{"setup", "--upgrade", "run-a"}, env); code != 1 {
		t.Fatalf("exit %d with the preflight open:\n%s", code, out)
	}
	wantIn(t, out.String(), "9. readiness: ok (left to the coordinator, which probes each active repo again, past the old engine's results, once the upgrade's hold is lifted",
		"11. upgrade hold: ok (kept while the items above are open)")
	if stack.hostRecord("mac").Upgrade == nil {
		t.Error("the hold was lifted with the preflight open")
	}
	out.Reset()
	Run([]string{"setup"}, env)
	wantIn(t, out.String(), "9. readiness: OPEN (not run while items above are open)", "11. upgrade hold: ok (kept while the items above are open)")
}

func (s *controlStack) hostRecord(name string) control.HostRecord {
	s.t.Helper()
	var rec control.HostRecord
	if err := s.service.Store.Read(context.Background(), func(tx *control.Tx) error { rec = tx.Host(name); return nil }); err != nil {
		s.t.Fatal(err)
	}
	return rec
}
