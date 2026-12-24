package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/upgrade"
)

// markServer records every request, answering status until it answers a
// request with no changes, which it accepts.
func markServer(t *testing.T, status int) (Env, *[]control.Request) {
	t.Helper()
	var got []control.Request
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req control.Request
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		got = append(got, req)
		if status != http.StatusOK && req.Upgrade != nil {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"error":"refused"}`))
			return
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(server.Close)
	token := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(token, []byte(control.Secret()), 0o600); err != nil {
		t.Fatal(err)
	}
	return Env{Home: t.TempDir(), Getenv: func(k string) string {
		return map[string]string{"ENGINE_SERVER_URL": server.URL, "ENGINE_SERVER_TOKEN_FILE": token}[k]
	}}, &got
}

// The upgrade's marks carry what it changes; a server that refuses that, as
// one that knows only the marks, still takes the bare mark.
func TestTheUpgradesMarksCarryItsChanges(t *testing.T) {
	t.Parallel()
	c := upgrade.Changes{Before: strings.Repeat("a", 40), After: strings.Repeat("b", 40), Titles: []string{"A change"}, Total: 3}
	want := &control.UpgradeRequest{Before: c.Before, Commit: c.After, Titles: c.Titles, Changes: 3}
	env, got := markServer(t, http.StatusOK)
	if err := markUpgrade(context.Background(), env, false, c); err != nil {
		t.Fatal(err)
	}
	if len(*got) != 1 || (*got)[0].State != control.UpgradeStart || !reflect.DeepEqual((*got)[0].Upgrade, want) {
		t.Errorf("sent %+v", *got)
	}
	env, got = markServer(t, http.StatusBadRequest)
	if err := markUpgrade(context.Background(), env, true, c); err != nil {
		t.Fatal(err)
	}
	if len(*got) != 2 || (*got)[1].State != control.UpgradeEnd || (*got)[1].Upgrade != nil {
		t.Errorf("sent %+v", *got)
	}
	env, got = markServer(t, http.StatusForbidden)
	if err := markUpgrade(context.Background(), env, true, c); err == nil || len(*got) != 1 {
		t.Errorf("a refusal of the mark itself: %v after %d calls", err, len(*got))
	}
}

// The command line of a step: its refusals exit 1, a missing item exits 2.
func TestStepCommandLine(t *testing.T) {
	t.Parallel()
	env, got := markServer(t, http.StatusOK)
	var out, errOut bytes.Buffer
	env.Out, env.Err = &out, &errOut
	if code := Run([]string{"step", "t1", "Building"}, env); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	if r := (*got)[0]; r.Op != control.KindStep || r.ID != "t1" || r.Body != "Building" {
		t.Errorf("sent %+v", r)
	}
	if code := Run([]string{"step"}, env); code != 2 || len(*got) != 1 {
		t.Errorf("a step on nothing: exit %d after %d calls", code, len(*got))
	}
}
