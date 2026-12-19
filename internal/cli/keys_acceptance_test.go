package cli

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/controlcmd"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/session"
)

func TestNamedKeyEnrollmentAndRotationAcrossFleet(t *testing.T) {
	t.Parallel()
	f := newKeyedFleet(t)
	f.checkKeyDeclaration()
	for _, host := range []string{"devbox", "mac"} {
		f.provision(host, firstFleetKey, "enrolled", 0)
		wantIn(t, f.keyStatusText(host), fleetKeyName+" (codex): ready")
		f.provision(host, rotatedFleetKey, "rotated", 0)
		wantIn(t, f.keyStatusText(host), fleetKeyName+" (codex): ready")
		h := f.hosts[host]
		login := keyLoginPath(h)
		before := readFixtureFile(t, login)
		if !strings.Contains(before, rotatedFleetKey) || strings.Contains(before, firstFleetKey) {
			t.Fatalf("rotation on %s did not replace the login", host)
		}
		writeFile(t, filepath.Join(h.home, "bin", "fail-login"), "")
		f.provision(host, rejectedFleetKey, "the login already there is unchanged", 1)
		if readFixtureFile(t, login) != before {
			t.Fatalf("failed rotation on %s changed the login", host)
		}
		lines := f.keyStatusText(host)
		wantIn(t, lines, fleetKeyName+" (codex): ready")
		f.checkHostFiles(h)
	}
}

func (f *keyedFleet) keyStatusText(host string) string {
	f.t.Helper()
	code, out, errOut := f.hosts[host].engine(nil, "", "key", "status")
	noFleetKey(f.t, "key status reply", out+errOut)
	if code != 0 {
		f.t.Fatalf("key status on %s: exit %d: %s%s", host, code, out, errOut)
	}
	return out
}

func TestNamedKeySmokeReportsRevocationWithoutAWindow(t *testing.T) {
	t.Parallel()
	f := newKeyedFleet(t)
	f.provision("devbox", firstFleetKey, "enrolled", 0)
	wantIn(t, f.keyStatusText("devbox"), fleetKeyName+" (codex): ready")
	h := f.hosts["devbox"]
	code, out, errOut := h.engine(nil, "", "key", "smoke", fleetKeyName)
	noFleetKey(t, "smoke reply", out+errOut)
	if code != 1 {
		t.Fatalf("revoked key smoke returned %d, want 1", code)
	}
	wantIn(t, out+errOut, fleetKeyName, "the API refused the key", "revoked")
	if len(h.tmux.calls) != 0 {
		t.Fatal("a key smoke used tmux")
	}
	f.checkHostFiles(h)
}

func TestNamedKeyAndNormalLoginLaunchInTheSamePass(t *testing.T) {
	t.Parallel()
	f := newKeyedFleet(t)
	f.provision("devbox", rotatedFleetKey, "enrolled", 0)
	f.provision("mac", rotatedFleetKey, "enrolled", 0)
	f.pass() // settle repo readiness on the fake fleet before opening real task windows
	var tmuxArgs syncBuffer
	for _, h := range f.hosts {
		realFleetTmux(t, h, &tmuxArgs)
	}
	keyed := f.createTask("Use the declared key", fleetKeyName)
	normal := f.createTask("Use the normal login", "")
	f.task("Accept", keyed.ID, normal.ID)
	f.pass() // both tasks must launch now

	if f.get(keyed.ID).Attempt == "" || f.get(normal.ID).Attempt == "" {
		t.Fatalf("same-pass dispatch: keyed %q, unkeyed %q\n%s\n%s",
			f.get(keyed.ID).Status, f.get(normal.ID).Status, f.mustOperator("host", "status", "--all"), f.logs.String())
	}
	ks, us := f.session(keyed), f.session(normal)
	keyedAt, normalAt := f.current(keyed), f.current(normal)
	if keyedAt.Host != "devbox" || keyedAt.APIKeyName != fleetKeyName || keyedAt.State != "running" ||
		normalAt.Host != "aaa" || normalAt.APIKeyName != "" || normalAt.State != "running" {
		t.Fatalf("same-pass attempts: keyed %+v, unkeyed %+v", keyedAt, normalAt)
	}
	checkFixtureLaunch(t, ks, filepath.Dir(keyLoginPath(ks.h)), "api")
	checkFixtureLaunch(t, us, filepath.Join(us.h.home, ".codex"), "subscription")
	eventually(t, "the fixture provider diagnostic in the keyed pane", func() bool {
		pane, err := ks.h.sessionTmux().Capture(keyedAt.Window, hostops.ScreenLines)
		return err == nil && strings.Contains(pane, rotatedFleetKey)
	})
	f.checkProviderRejection(ks, keyed, keyedAt)
	f.checkCollected(ks, fleetKeyName)
	f.checkCollected(us, "")
	for _, h := range f.hosts {
		f.checkHostFiles(h)
	}
	noFleetKey(t, "tmux arguments", tmuxArgs.String())
	f.checkTraffic()
}

func checkFixtureLaunch(t *testing.T, s *opsSession, home, route string) {
	t.Helper()
	path := filepath.Join(s.dir, "launch.ready")
	eventually(t, "Codex to finish checking its login", func() bool {
		data, _ := os.ReadFile(path)
		return string(data) == home+"\n"+route+"\n"
	})
	args := readFixtureFile(t, filepath.Join(s.dir, "launch.argv"))
	env := readFixtureFile(t, filepath.Join(s.dir, "launch.env"))
	noFleetKey(t, "Codex process arguments", args)
	noFleetKey(t, "Codex process environment", env)
	if route == "api" {
		wantIn(t, args, "\ncli_auth_credentials_store=\"file\"\n", "\nforced_login_method=\"api\"\n",
			"\nmodel_provider=\"openai\"\n", "\nopenai_base_url=\"https://api.openai.com/v1\"\n")
		wantIn(t, env, "CODEX_HOME="+home+"\n")
		if strings.Contains(env, "OPENAI_") {
			t.Error("the keyed pane inherited an OpenAI environment override")
		}
	} else if strings.Contains(args, "forced_login_method") || strings.Contains(env, "CODEX_HOME=") {
		t.Error("the normal login got a keyed launch override")
	}
}

func (f *keyedFleet) checkProviderRejection(s *opsSession, task control.Item, at control.Attempt) {
	f.t.Helper()
	f.clock.add(time.Second)
	now := f.clock.now()
	if err := session.WriteHarnessState(s.dir, session.HarnessState{
		State: session.StateWaiting, SessionID: "fixture-thread", TurnID: "fixture-turn", At: now,
	}); err != nil {
		f.t.Fatal(err)
	}
	reply := fmt.Sprintf(`{"id":2,"result":{"data":[{"id":"fixture-turn","startedAt":%d,"completedAt":%d,"status":"failed","error":{"codexErrorInfo":{"responseStreamConnectionFailed":{"httpStatusCode":401}},"message":"Revoked key %s"}}]}}`,
		now.Unix(), now.Unix(), rotatedFleetKey)
	writeFile(f.t, filepath.Join(filepath.Dir(keyLoginPath(s.h)), "fixture-turn.json"), reply+"\n")
	f.pass()
	show := f.mustOperator("task", "show", task.ID)
	attempts := f.mustOperator("attempt", "list", task.ID)
	status := f.mustOperator("host", "status", "--all")
	noFleetKey(f.t, "task, attempt and host status replies", show+attempts+status)
	wantIn(f.t, show, fleetKeyName, "API rejected the credential", at.Host)
	wantIn(f.t, attempts, fleetKeyName, at.Host, `"api_key_rejected": true`)
	wantRow(f.t, status, at.Host, s.name, "API rejected the key", "codex (api key "+fleetKeyName+")", task.ID+" ("+at.ID+")")
	if got := f.attempts(task.ID); len(got) != 1 || got[0].ID != at.ID || !got[0].APIKeyRejected {
		f.t.Fatalf("provider rejection did not stay on its original attempt: %+v", got)
	}
}

func (f *keyedFleet) checkCollected(s *opsSession, key string) {
	f.t.Helper()
	code, out, errOut := s.h.engine(nil, "", "host", "collect", "--run-id", s.runID, "--json")
	noFleetKey(f.t, "collect reply", out+errOut)
	var got hostops.Collected
	if err := json.Unmarshal([]byte(out), &got); code != 0 || err != nil || got.RunDir != s.dir {
		f.t.Fatalf("collect exited %d, decode error %v, run directory %q", code, err, got.RunDir)
	}
	var record session.Record
	if err := json.Unmarshal(got.Run, &record); err != nil || record.APIKeyName != key || record.RunID != s.runID {
		f.t.Fatalf("collected record: %+v, %v", record, err)
	}
	if len(got.Files) == 0 {
		f.t.Fatal("collect returned no artifacts")
	}
	for _, name := range got.Files {
		path := filepath.Join(got.RunDir, name)
		noFleetKey(f.t, "collected artifact "+path, readFixtureFile(f.t, path))
	}
}

func (f *keyedFleet) checkHostFiles(h *opsHost) {
	f.t.Helper()
	login := keyLoginPath(h)
	if err := filepath.WalkDir(h.home, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || !entry.Type().IsRegular() || path == login || path == filepath.Join(filepath.Dir(login), "fixture-turn.json") {
			return err
		}
		noFleetKey(f.t, path, readFixtureFile(f.t, path))
		return nil
	}); err != nil {
		f.t.Fatal(err)
	}
	// Include the raw store explicitly so a missing database cannot make
	// the launch check pass without inspecting persisted server records.
	if h.name == f.names[0] {
		path := filepath.Join(h.home, controlcmd.ServerDBPath)
		noFleetKey(f.t, "server database", readFixtureFile(f.t, path))
	}
}
