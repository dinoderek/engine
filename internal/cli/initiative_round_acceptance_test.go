package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/telegram"
)

// reactHead begins what the fake session does about a line: it runs the
// harness's hooks on it, and is done with one of the harness's own commands.
// The harness says /cleared once a /clear gave it the conversation $1.
// @ENGINE@ stands for the engine binary.
const reactHead = `#!/bin/sh
engine() { ` + engineProcessVar + `=1 '@ENGINE@' "$@"; }
transcript=$HOME/.claude/projects/$1.jsonl
event() { printf '{"session_id":"%s","hook_event_name":"%s","transcript_path":"%s","prompt":"%s","reason":"clear","source":"clear"}' "$1" "$2" "$transcript" "$3"; }
moves() { event "$1" "$2" | engine hook conversation --harness claude; }
[ -z "$ENGINE_ATTEMPT_ID" ] || [ -e "$transcript" ] || : > "$transcript"
case $2 in
/compact) moves "$1" PreCompact; moves "$1" PostCompact; exit;;
/clear) moves "$1" SessionEnd; exit;;
/cleared) moves "$1" SessionStart; exit;;
esac
printf '{"type":"user","sessionId":"%s","timestamp":"%s","promptSource":"typed","message":{"role":"user","content":"%s"}}\n' "$1" "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "$2" >> "$transcript"
event "$1" UserPromptSubmit "$2" | engine hook prompt --harness claude
`

// reactScript is what the session then does, as engine or the operator asks.
// @IN@, @ENDED@ and @NEXT@ stand for the initiative, the plan that ends and the
// one after it.
const reactScript = reactHead + `
case $2 in
*"initiative saved"*) engine initiative saved @IN@ --unchanged;;
*" is due, "*)
  engine initiative ready @IN@ --kind next --summary "Too early" --doc https://claude.ai/public/artifacts/d1
  version=$(engine plan show @ENDED@)
  version=${version#*'"version": '}
  version=${version%%,*}
  engine plan edit @ENDED@ --version "$version" --result "Twice as fast" --lesson "Measure first"
  engine initiative ready @IN@ --kind next --summary "Twice as fast. Next: the cache" --doc https://claude.ai/public/artifacts/d1;;
*"go ahead with it"*)
  tries=0
  until engine plan approve @NEXT@ --quote "go ahead with it"; do tries=$((tries+1)); [ $tries -lt 100 ] || exit 1; done;;
esac
`

// A plan ends, the session of its initiative saves, is cleared, prepares a
// round and invites the operator, who tells it to go ahead with the next plan.
// That approves it, and its first task starts.
func TestARoundLeadsFromAPlansEndToTheNextPlansStart(t *testing.T) {
	t.Parallel()
	k := newKeptServer(t)
	k.made("", "repo", "add", "--title", "Demo", "--slug", "o/demo", "--remote", k.remote())
	in := k.made("Be fast.", "init", "create", "--repo", "demo", "--word", "goal", "--title", "Reach the goal", "--brief-file", "-")
	plan := func(word string) string {
		return k.made("What it does", "plan", "create", "--repo", "demo", "--word", word, "--title", "Do "+word, "--initiative", in, "--body-file", "-")
	}
	first, next := plan("index"), plan("cache")
	task := k.made("## Outcome\nCached\n## Tests\nProve it", "task", "create", "--repo", "demo", "--plan", next, "--word", "build", "--title", "Build", "--body-file", "-")
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	writeExec(t, filepath.Join(k.home, "react"), strings.NewReplacer("@ENGINE@", self, "@IN@", in, "@ENDED@", first, "@NEXT@", next).Replace(reactScript))
	k.run("", "initiative", "session", "open", in)
	opened := k.session(in)

	k.run("", "plan", "approve", first)
	k.run("", "drop", first, "--why", "done another way")
	defer func() {
		if t.Failed() {
			t.Logf("typed %q\nreacted %s", k.lines("typed"), strings.Join(k.lines("reacted"), "\n"))
			t.Logf("%s\n%s\n%s", k.run("", "summary"), k.run("", "updates", next), k.run("", "host", "status", "--all"))
		}
	}()
	k.eventually("the invitation", func() bool {
		k.run("", "initiative", "session", "open", in) // the loop looks at once
		time.Sleep(300 * time.Millisecond)
		r := k.round(in)
		return r != nil && !r.Ready.IsZero()
	})
	typed, reacted := k.lines("typed"), strings.Join(k.lines("reacted"), "\n")
	if len(typed) != 3 || !strings.Contains(typed[0], "initiative saved") || typed[1] != "/clear" || !strings.Contains(typed[2], "Ended: "+first) {
		t.Errorf("engine typed %q", typed)
	}
	if v := k.session(in); v.Attempt != opened.Attempt || v.Window != opened.Window || len(k.lines("launched")) != 1 || len(k.lines("cleared")) != 1 {
		t.Errorf("the session was %+v, is %+v, cleared %q, launched %q", opened, v, k.lines("cleared"), k.lines("launched"))
	}
	if !strings.Contains(reacted, first+" lacks a result and a lesson") {
		t.Errorf("a round without a result was not refused: %s", reacted)
	}
	invited := k.invites()
	if len(invited) != 1 || !strings.Contains(fmt.Sprint(invited[0].Body), "https://claude.ai/public/artifacts/d1") || !strings.Contains(fmt.Sprint(invited[0].Body), "https://claude.ai/code/session_01") {
		t.Fatalf("the invitation: %v", invited)
	}
	if task := k.item(task); task.State != "todo" {
		t.Fatalf("it started before it was approved: %+v", task)
	}

	// The fake transcript counts whole seconds, so the words need a later one.
	time.Sleep(time.Until(k.round(in).Ready.Truncate(time.Second).Add(time.Second)))
	k.tmux("send-keys", "-t", k.window(in), "-l", "Good. Now go ahead with it")
	k.tmux("send-keys", "-t", k.window(in), "Enter")
	k.eventually("the approval", func() bool { return k.item(next).ApprovedVersion != 0 })
	writeExec(t, filepath.Join(k.tools, "gh"), "#!/bin/sh\n") // it is signed in
	k.passes("the first task to start", task, func(t control.Item) bool { return t.Attempt != "" })
	p := k.item(next)
	if !p.Coordinating || p.ApprovedVersion == 0 {
		t.Errorf("the plan: %+v; %s", p, strings.Join(k.lines("reacted"), "\n"))
	}
	if text := k.run("", "summary"); !strings.Contains(text, "approved on your words in the session of "+in) || !strings.Contains(text, "“…go ahead with it” (message ") {
		t.Errorf("the summary does not say so:\n%s", text)
	}
	if r := k.round(in); r.Cleared.IsZero() {
		t.Errorf("the invitation still stands: %+v", r)
	}
}

func (k *keptServer) round(in string) *control.Round {
	k.t.Helper()
	var out control.Response
	if err := json.Unmarshal([]byte(k.run("", "initiative", "show", in, "--json")), &out); err != nil || out.Initiative == nil {
		k.t.Fatalf("show: %v", err)
	}
	return out.Initiative.Round
}

func (k *keptServer) item(id string) control.Item {
	k.t.Helper()
	var out control.Response
	kind := map[byte]string{'p': "plan", 't': "task"}[id[0]]
	if err := json.Unmarshal([]byte(k.run("", kind, "show", id)), &out); err != nil || out.Item == nil {
		k.t.Fatalf("show %s: %v", id, err)
	}
	return *out.Item
}

// window is the ID of the tmux window of in's session.
func (k *keptServer) window(in string) string {
	k.t.Helper()
	for _, line := range strings.Split(k.tmux("list-windows", "-a", "-F", "#{window_id} #{window_name}"), "\n") {
		if id, ok := strings.CutSuffix(line, "-"+in+".session"); ok {
			id, _, _ = strings.Cut(id, " ")
			return id
		}
	}
	k.t.Fatalf("no window of %s", in)
	return ""
}

// restart stops the server, runs meanwhile, and starts it again where it was.
func (k *keptServer) restart(meanwhile func()) {
	k.t.Helper()
	k.stop()
	meanwhile()
	k.serverProcess = startServerOn(k.t, k.home, k.db, k.tools, "--listen", k.addr)
}

const keptProbeResult = ".local/share/engine/readiness/o/demo/result.json"

// lintPlan brings forward the pass that lints an approved plan.
// One-shot plans can dispatch in the same pass. For ordinary plans the
// next restart is useful as soon as lint and the real readiness probe
// finish. Restarting earlier can interrupt Git in the scratch worktree.
// The probe publishes by rename after cleanup, and a cached answer for
// this head is valid throughout the fixture's unchanged host config.
func (k *keptServer) lintPlan(item control.Item) int {
	k.t.Helper()
	target := item.ID
	if item.Kind == "task" {
		item = k.pollItem(item.Plan)
	}
	if item.State != "approved" {
		return 0
	}
	plan := item.ID
	head := strings.TrimSpace(k.git("rev-parse", "main"))
	path := filepath.Join(k.home, keptProbeResult)
	// The one-shot removal runs after the initiative window closes. Its
	// host status can outrun even a cached fetch. Hold the fake harness's
	// auth reply until a fresh result exists, then let both turns finish.
	poll := filepath.Join(k.home, "probe-poll")
	k.restart(func() {
		if !item.OneShot {
			return
		}
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			k.t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(k.tools, "sleep"), poll); err != nil {
			k.t.Fatal(err)
		}
	})
	k.pollUntil("lint and readiness for "+plan, 100*time.Millisecond, func() bool {
		ready, err := probePublished(path, head)
		if err != nil {
			k.t.Fatal(err)
		}
		if !ready {
			return false
		}
		if item.OneShot {
			return k.pollItem(target).Attempt != ""
		}
		state := k.pollItem(plan).State
		return state == "planned" || state == "done"
	})
	if item.OneShot {
		if err := os.Remove(poll); err != nil {
			k.t.Fatal(err)
		}
	}
	return 1
}

func probePublished(path, head string) (bool, error) {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var result hostops.Readiness
	if err := json.Unmarshal(data, &result); err != nil {
		return false, err
	}
	if result.Head != head {
		return false, nil
	}
	if !result.OK() {
		return false, fmt.Errorf("readiness for %s: %+v", head, result.Checks)
	}
	return true, nil
}

// passes brings forward a dispatch or completion pass by restarting.
// A cached probe still races the host read, so leave the fourth server
// alive for its next scheduled pass.
func (k *keptServer) passes(what, id string, reached func(control.Item) bool) {
	k.t.Helper()
	ok := func() bool { return reached(k.pollItem(id)) }
	servers := k.lintPlan(k.pollItem(id))
	k.eventually(what, func() bool {
		if ok() {
			return true
		}
		k.restart(func() {})
		wait := 700 * time.Millisecond
		if servers++; servers > 3 {
			wait = 40 * time.Second
		}
		for end := time.Now().Add(wait); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
			if ok() {
				return true
			}
		}
		return ok()
	})
	// Poll the same server over HTTP, then prove the CLI reports the result.
	if got := k.item(id); !reached(got) {
		k.t.Fatalf("CLI did not confirm %s: %+v", what, got)
	}
}

func (k *keptServer) pollItem(id string) control.Item {
	k.t.Helper()
	out := k.call(k.t, control.Request{Op: "get", ID: id})
	if out.Item == nil {
		k.t.Fatalf("no item for %s", id)
	}
	return *out.Item
}

// invites are the messages that invite the operator to a next step.
func (k *keptServer) invites() []botCall {
	k.t.Helper()
	return slices.DeleteFunc(k.messages(), func(c botCall) bool { return !strings.Contains(fmt.Sprint(c.Body), "Next step") })
}

// messages is what a loop on the stopped server's database sends a fake
// Telegram, since the server's own reaches only the real one.
func (k *keptServer) messages() []botCall {
	k.t.Helper()
	bot := newFakeTelegram(k.t)
	k.restart(func() {
		store, err := control.Open(k.db)
		if err != nil {
			k.t.Fatal(err)
		}
		l := &telegram.Loop{Service: control.Service{Store: store}, Bot: bot.bot(), Chat: operatorChat, Logf: k.t.Logf}
		for range 2 {
			if err := l.Pass(k.t.Context(), time.Now()); err != nil {
				k.t.Fatal(err)
			}
		}
		closeStore(k.t, store, k.db)
	})
	return bot.sent("sendMessage")
}

func TestProbePublication(t *testing.T) {
	t.Parallel()
	const ready = `{"head":"tip","checks":[{"ok":true}]}`
	for _, tc := range []struct {
		name    string
		results []string
		fail    bool
	}{
		{"cached", []string{ready}, false},
		{"missing then stale then current", []string{"", `{"head":"old","checks":[{"ok":true}]}`, ready}, false},
		{"failed check", []string{`{"head":"tip","checks":[{"ok":false}]}`}, true},
		{"invalid publication", []string{"{"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), "result.json")
			for i, data := range tc.results {
				if data != "" {
					writeFile(t, path, data)
				}
				got, err := probePublished(path, "tip")
				want := i == len(tc.results)-1 && !tc.fail
				if got != want || (err != nil) != tc.fail {
					t.Fatalf("publication %q: ready %t, error %v", data, got, err)
				}
			}
		})
	}
}
