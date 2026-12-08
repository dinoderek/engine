package hostops

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/session"
)

func TestStatusAdvertisesOnlyLocalKeyReadiness(t *testing.T) {
	h := newHome(t, "mac")
	key := keyedHome(t, h)
	d := Deps{Home: h.dir, Tmux: (&tmuxFake{}).tmux()}
	st, err := ReadStatus(d)
	if err != nil {
		t.Fatal(err)
	}
	assertKeyStatus(t, st, h.dir, true, "")
	if err := os.Remove(filepath.Join(key, "auth.json")); err != nil {
		t.Fatal(err)
	}
	st, err = ReadStatus(d)
	if err != nil {
		t.Fatal(err)
	}
	assertKeyStatus(t, st, h.dir, false, "local key login is missing")
}

func assertKeyStatus(t *testing.T, st Status, home string, ready bool, reason string) {
	t.Helper()
	wire, err := json.Marshal(st.APIKeys)
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{home, fixtureKey, "boxkey", "auth.json"} {
		if strings.Contains(string(wire), bad) {
			t.Fatalf("status advertises %q: %s", bad, wire)
		}
	}
	for _, k := range st.APIKeys {
		if k.Name == "k" && k.Harness == "codex" && k.Ready == ready && strings.Contains(k.Reason, reason) {
			return
		}
	}
	t.Fatalf("key status %s, want ready %t and reason %q", wire, ready, reason)
}

func TestControlSpawnSanitizesReadinessLostAfterStatus(t *testing.T) {
	h := newHome(t, "mac")
	key := keyedHome(t, h)
	cloneGit := filepath.Join(h.dir, session.ControlReposDir, "o", "r", ".git")
	if err := os.MkdirAll(cloneGit, 0o700); err != nil {
		t.Fatal(err)
	}
	tmux := &tmuxFake{}
	d := spawnDeps(t, h, (&gitFake{}).run, tmux, nil)
	st, err := ReadStatus(d)
	if err != nil {
		t.Fatal(err)
	}
	assertKeyStatus(t, st, h.dir, true, "")
	if err := os.Chmod(filepath.Join(key, "auth.json"), 0o644); err != nil {
		t.Fatal(err)
	}
	r := ControlRequest{Spawn: keyedRequest("k"), URL: "http://control.test", Credential: "worker-fixture", Attempt: "a9", Remote: "https://github.com/o/r.git"}
	_, err = ControlSpawn(d, r)
	var refusal *RefusedError
	const want = `host mac cannot run a session on api key "k": the local key login or its directories failed`
	if !errors.As(err, &refusal) || !refusal.Config() || !strings.Contains(refusal.Reason, want) {
		t.Fatalf("control spawn refusal = %v, want config refusal %q", err, want)
	}
	for _, private := range []string{h.dir, "auth.json", fixtureKey} {
		if strings.Contains(refusal.Reason, private) {
			t.Fatalf("control spawn refusal exposed %q", private)
		}
	}
	if tmux.command != "" {
		t.Fatal("control spawn opened a window after readiness was lost")
	}
}
