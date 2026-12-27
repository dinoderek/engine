package hostops

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/session"
	"github.com/dinoderek/engine/internal/version"
)

// call runs engine host with args and stdin, and decodes its one JSON
// object.
func call(t *testing.T, d Deps, stdin string, args ...string) (int, map[string]any, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code := Main(args, d, strings.NewReader(stdin), &out, &errOut)
	if code == 2 {
		return code, nil, errOut.String()
	}
	if strings.Count(out.String(), "\n") != 1 {
		t.Fatalf("want one line of JSON, got %q", out.String())
	}
	var reply map[string]any
	if err := json.Unmarshal(out.Bytes(), &reply); err != nil {
		t.Fatalf("%q: %v", out.String(), err)
	}
	return code, reply, errOut.String()
}

func TestEveryReplyCarriesTheEnvelope(t *testing.T) {
	t.Parallel()
	h := newHome(t, "mac")
	writeRun(t, h, session.Record{RunID: "r-7-a", Name: "r-7", Spawned: fixedNow()})
	d := Deps{Tmux: (&tmuxFake{}).tmux(), Home: h.dir, Exec: agentsFake("[]", nil), Run: (&gitFake{}).run}
	engine := strings.TrimPrefix(version.Current().String(), "engine ")
	for _, args := range [][]string{
		{"status", "--json"},
		{"collect", "--run-id", "r-7-a", "--json"},
		{"release", "--json", "--name", "r-7", "--failed"},
		{"sync-repo", "--repo", "o", "--json"}, // a failure is a reply too
		{"sync-repo", "--repo", "o/r", "--json"},
	} {
		_, reply, _ := call(t, d, "", args...)
		if reply["protocol"] != float64(Protocol) || reply["engine"] != engine || reply["host"] != "mac" {
			t.Errorf("%v: envelope %v", args, reply)
		}
	}
	_, reply, _ := call(t, d, "", "status", "--json")
	for _, key := range []string{"slots", "free_slots", "windows", "runs"} {
		if _, ok := reply[key]; !ok {
			t.Errorf("status lacks %s: %v", key, reply)
		}
	}
	code, reply, _ := call(t, d, "", "sync-repo", "--repo", "o/r", "--json")
	if clone := filepath.Join(h.dir, ".local/share/engine/repos/o/r"); code != 0 || reply["clone"] != clone || reply["default_branch"] != "main" {
		t.Errorf("sync-repo: exit %d, reply %v", code, reply)
	}
}

func TestFailuresAreReplies(t *testing.T) {
	t.Parallel()
	h := newHome(t, "mac")
	d := Deps{Tmux: (&tmuxFake{}).tmux(), Home: h.dir, Run: noGit(t)}
	cases := []struct {
		args    []string
		refused bool
		want    string
	}{
		{[]string{"sync-repo", "--json", "--repo", "o"}, true, `want owner/repo, got "o"`},
		{[]string{"reboot", "--json"}, true, `unknown op "reboot"`},
		{[]string{"status", "--json", "--verbose"}, true, "engine host status: flag provided but not defined: -verbose"},
		{[]string{"spawn", "--json", "--task", "x"}, true, `invalid value "x" for flag -task`},
		{[]string{"collect", "--json", "--run-id", "a", "b"}, true, "engine host collect: unexpected b"},
		{[]string{"collect", "--json", "--run-id", "none"}, true, "no run none on this host"},
		{[]string{"release", "--json", "--name", "r-7"}, false, "tmux died"},
	}
	for _, c := range cases {
		if c.args[0] == "release" {
			d.Tmux = (&tmuxFake{fail: errFake, windows: []string{}}).tmux()
		}
		code, reply, _ := call(t, d, "", c.args...)
		msg, _ := reply["error"].(string)
		if code != 1 || reply["refused"] != c.refused || !strings.Contains(msg, c.want) || reply["protocol"] != float64(Protocol) {
			t.Errorf("%v: exit %d, reply %v; want refused %v and %q", c.args, code, reply, c.refused, c.want)
		}
	}
}

// A refusal's reply carries its cause, and a failure that is no refusal
// carries none.
func TestRefusalRepliesCarryTheirCause(t *testing.T) {
	t.Parallel()
	h := newHome(t, "mac")
	d := Deps{Tmux: (&tmuxFake{}).tmux(), Home: h.dir, Run: noGit(t)}
	if _, reply, _ := call(t, d, "", "sync-repo", "--json", "--repo", "o"); reply["cause"] != CauseTransient {
		t.Errorf("a transient refusal: %v", reply)
	}
	d.Home = t.TempDir() // no hosts.toml
	if _, reply, _ := call(t, d, "", "status", "--json"); reply["refused"] != true || reply["cause"] != CauseConfig {
		t.Errorf("a host with no hosts.toml: %v", reply)
	}
	d = Deps{Tmux: (&tmuxFake{fail: errFake, windows: []string{}}).tmux(), Home: h.dir, Run: noGit(t)}
	if _, reply, _ := call(t, d, "", "release", "--json", "--name", "r-7"); reply["refused"] != false || reply["cause"] != nil {
		t.Errorf("a failure: %v", reply)
	}
	// A refusal built without a cause, as a test's fake does, reads transient.
	if f := failure(&RefusedError{Reason: "x"}); f.Cause != CauseTransient || !f.Refused {
		t.Errorf("a refusal without a cause: %+v", f)
	}
}

// The envelope's keys are added to every reply, so no reply may use them.
func TestNoReplyUsesTheEnvelopesKeys(t *testing.T) {
	t.Parallel()
	envelope := map[string]bool{}
	for i := range reflect.TypeFor[Envelope]().NumField() {
		envelope[jsonName(reflect.TypeFor[Envelope]().Field(i))] = true
	}
	for _, typ := range []reflect.Type{reflect.TypeFor[Synced](), reflect.TypeFor[Spawned](), reflect.TypeFor[Status](),
		reflect.TypeFor[Collected](), reflect.TypeFor[Released](), reflect.TypeFor[Merged](), reflect.TypeFor[Failure](),
		reflect.TypeFor[Branched](), reflect.TypeFor[Integrated](),
		reflect.TypeFor[OpenedSession](), reflect.TypeFor[SessionReport](), reflect.TypeFor[TypedSession](), reflect.TypeFor[MovedSession](),
		reflect.TypeFor[ClosedSession]()} {
		for i := range typ.NumField() {
			if name := jsonName(typ.Field(i)); envelope[name] {
				t.Errorf("%s.%s is %q, an envelope key", typ.Name(), typ.Field(i).Name, name)
			}
		}
	}
}

func jsonName(f reflect.StructField) string {
	name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
	return name
}

var errFake = &session.ExitError{Command: "tmux list-windows", Code: 1, Stderr: "tmux died"}

func TestUsageWithoutJSON(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{nil, {"status"}, {"--json"}} {
		code, _, stderr := call(t, Deps{}, "", args...)
		if code != 2 || !strings.Contains(stderr, "usage: engine host <op> --json") {
			t.Errorf("%v: exit %d, stderr %q", args, code, stderr)
		}
	}
}

func TestSpawnReadsTheKickoffFromStdin(t *testing.T) {
	t.Parallel()
	h := newHome(t, "mac")
	h.clone(t)
	tm := &tmuxFake{}
	d := Deps{Tmux: tm.tmux(), Home: h.dir, Run: (&gitFake{}).run, Getenv: func(string) string { return "" }, Now: fixedNow}
	args := []string{"spawn", "--json", "--repo", "o/r", "--task", "7", "--mode", "gated", "--model", "opus-x", "--effort", "high",
		"--run-id", "r-7-20260102T030405Z", "--tier", "deep", "--feature", ref(3), "--heavy"}
	code, reply, _ := call(t, d, "it's the kickoff\n", args...)
	if code != 0 || reply["window"] != "@9" || reply["name"] != "r-7" || reply["protocol"] != float64(Protocol) || reply["host"] != "mac" || !strings.Contains(tm.command, "s the kickoff") || strings.Contains(tm.command, "kickoff\n") {
		t.Errorf("exit %d, reply %v, command %s", code, reply, tm.command)
	}
	if run, ok, err := session.LatestRun(h.dir, "r-7"); err != nil || !ok || !run.Record.Heavy || run.Record.Harness != Claude {
		t.Errorf("--heavy or the default harness is not in run.json: %+v, %v, %v", run, ok, err)
	}
	if code, reply, _ := call(t, d, "k\n", append(slices.Clone(args), "--run-id", "r-7-other", "--harness", "gemini")...); code != 1 || reply["refused"] != true ||
		!strings.Contains(reply["error"].(string), `unknown harness "gemini"`) {
		t.Errorf("--harness: exit %d, reply %v", code, reply)
	}
	if code, reply, _ := call(t, d, "k\n", append(slices.Clone(args), "--run-id", "r-7-other", "--api-key-name", "nope")...); code != 1 || reply["refused"] != true ||
		reply["cause"] != CauseConfig || !strings.Contains(reply["error"].(string), `host mac cannot run a session on api key "nope"`) {
		t.Errorf("--api-key-name: exit %d, reply %v", code, reply)
	}
	code, reply, _ = call(t, d, "", args...)
	if msg, _ := reply["error"].(string); code != 1 || !strings.Contains(msg, "the kickoff is empty") {
		t.Errorf("no kickoff: exit %d, reply %v", code, reply)
	}
}

// --stopped releases a stopped task's session, keeping its worktree; it
// excludes --failed and --done.
func TestReleaseStoppedIsAFlagOfItsOwn(t *testing.T) {
	t.Parallel()
	h := newHome(t, "mac")
	worktree := filepath.Join(h.dir, "wt")
	if err := os.MkdirAll(worktree, 0o755); err != nil {
		t.Fatal(err)
	}
	writeRun(t, h, session.Record{RunID: "r-7-a", Repo: "o/r", Name: "r-7", Worktree: worktree, Spawned: fixedNow()})
	git := &gitFake{}
	d := Deps{Tmux: (&tmuxFake{}).tmux(), Home: h.dir, Exec: agentsFake("[]", nil), Run: git.run}
	code, reply, _ := call(t, d, "", "release", "--json", "--name", "r-7", "--stopped")
	if code != 0 || reply["worktree_kept"] != true || len(git.calls) != 0 {
		t.Errorf("release --stopped: exit %d, reply %v, git %v", code, reply, git.calls)
	}
	for _, other := range []string{"--failed", "--done"} {
		code, reply, _ = call(t, d, "", "release", "--json", "--name", "r-7", "--stopped", other)
		if msg, _ := reply["error"].(string); code != 1 || reply["refused"] != true || !strings.Contains(msg, "exclusive") {
			t.Errorf("--stopped %s: exit %d, reply %v", other, code, reply)
		}
	}
}
