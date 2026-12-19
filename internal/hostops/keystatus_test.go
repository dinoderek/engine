package hostops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/harness/codex"
	"github.com/dinoderek/engine/internal/session"
)

func TestStatusAdvertisesOnlyLocalKeyReadiness(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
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

func TestHostStatusShowsKeyedTurnRejectionWithoutProviderText(t *testing.T) {
	t.Parallel()
	h := newHome(t, "mac")
	keyedHome(t, h)
	at := fixedNow()
	dir := writeRun(t, h, session.Record{RunID: "r-1-a", Name: "r-1", Harness: Codex, Spawned: at, APIKeyName: "k"})
	st := session.HarnessState{State: session.StateWaiting, SessionID: "thread-a", TurnID: "turn-a", At: at}
	if err := session.WriteHarnessState(dir, st); err != nil {
		t.Fatal(err)
	}
	const private = "private provider response with fixture secret"
	pane := filepath.Join(dir, "pane.log")
	write(t, pane, private+"\n", 0o600)
	if err := os.Chtimes(pane, at, at); err != nil {
		t.Fatal(err)
	}
	turn := fmt.Sprintf(`{"data":[{"id":"turn-a","status":"failed","startedAt":%d,"completedAt":%d,
		"error":{"codexErrorInfo":{"httpConnectionFailed":{"httpStatusCode":401}},"message":%q}}]}`, at.Unix(), at.Unix()+1, private)
	opts := codex.Options{
		Quota: func(context.Context, string, string) (json.RawMessage, error) { return nil, nil },
		Turns: func(context.Context, string, string, []string) (map[string]json.RawMessage, error) {
			return map[string]json.RawMessage{"thread-a": json.RawMessage(turn)}, nil
		},
	}
	for _, windows := range [][]string{{"@1 %1 0 r-1"}, {"@1 %1 1 r-1"}, nil} {
		tm := &tmuxFake{windows: windows, screens: map[string]string{"@1": private}}
		d := withCodex(Deps{Tmux: tm.tmux(), Home: h.dir, Now: fixedNow}, opts)
		got, err := ReadStatus(d)
		if err != nil || len(got.Windows) != len(windows) || len(got.Runs) != 1 {
			t.Fatalf("host status has %d windows and %d runs: %v", len(got.Windows), len(got.Runs), err)
		}
		if run := got.Runs[0]; run.KeyAuth != session.KeyAuthRejected || run.PaneTail != "" {
			t.Fatalf("keyed run %+v", run)
		}
		for _, w := range got.Windows {
			if w.APIKeyName != "k" || w.KeyAuth != session.KeyAuthRejected || w.Screen != "" {
				t.Fatalf("keyed window %+v", w)
			}
		}
	}
}

func TestStatusDoesNotForwardKeyedScreensBeforeTurnClassification(t *testing.T) {
	t.Parallel()
	h := newHome(t, "mac")
	at := fixedNow()
	writeRun(t, h, session.Record{RunID: "r-1-a", Name: "r-1", Harness: Codex, Spawned: at, APIKeyName: "k"})
	tm := &tmuxFake{windows: []string{"@1 %1 0 r-1"}, screens: map[string]string{"@1": "provider message while retrying"}}
	got, err := ReadStatus(Deps{Tmux: tm.tmux(), Home: h.dir, Now: fixedNow})
	if err != nil || len(got.Windows) != 1 || got.Windows[0].Screen != "" || got.Windows[0].KeyAuth != "" {
		t.Fatalf("keyed status before a turn completed: %+v, %v", got.Windows, err)
	}
}

func TestGoneKeyedRunAdvertisesItsStoredQuotaFailure(t *testing.T) {
	t.Parallel()
	h := newHome(t, "mac")
	keyedHome(t, h)
	at := fixedNow()
	dir := writeRun(t, h, session.Record{RunID: "r-1-a", Name: "r-1", Harness: Codex, Spawned: at, APIKeyName: "k"})
	st := session.HarnessState{State: session.StateEnded, SessionID: "thread-a", TurnID: "turn-a", At: at}
	if err := session.WriteHarnessState(dir, st); err != nil {
		t.Fatal(err)
	}
	turn := fmt.Sprintf(`{"data":[{"id":"turn-a","status":"failed","startedAt":%d,"completedAt":%d,
		"error":{"codexErrorInfo":"usageLimitExceeded"}}]}`, at.Unix(), at.Unix()+1)
	opts := codex.Options{
		Quota: func(context.Context, string, string) (json.RawMessage, error) { return nil, nil },
		Turns: func(context.Context, string, string, []string) (map[string]json.RawMessage, error) {
			return map[string]json.RawMessage{"thread-a": json.RawMessage(turn)}, nil
		},
	}
	d := withCodex(Deps{Tmux: (&tmuxFake{}).tmux(), Home: h.dir, Now: fixedNow}, opts)
	got, err := ReadStatus(d)
	if err != nil || len(got.Runs) != 1 || got.Runs[0].Limit == nil || got.Runs[0].KeyAuth != "" {
		t.Fatalf("gone keyed run status %+v: %v", got.Runs, err)
	}
}
