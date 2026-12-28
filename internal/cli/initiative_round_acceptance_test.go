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
	"github.com/dinoderek/engine/internal/telegram"
)

// reactScript is what the fake session does about a line: it runs the
// harness's hooks on it, then what engine or the operator asks. @ENGINE@, @IN@,
// @ENDED@ and @NEXT@ stand for the engine binary, the initiative, the plan that
// ends and the one after it.
const reactScript = `#!/bin/sh
engine() { ` + engineProcessVar + `=1 '@ENGINE@' "$@"; }
transcript=$HOME/.claude/projects/$1.jsonl
event() { printf '{"session_id":"%s","hook_event_name":"%s","transcript_path":"%s","prompt":"%s"}' "$1" "$2" "$transcript" "$3"; }
case $2 in
/compact) for e in PreCompact PostCompact; do event "$1" "$e" | engine hook conversation --harness claude; done; exit;;
esac
printf '{"type":"user","sessionId":"%s","timestamp":"%s","promptSource":"typed","message":{"role":"user","content":"%s"}}\n' "$1" "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "$2" >> "$transcript"
event "$1" UserPromptSubmit "$2" | engine hook prompt --harness claude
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

// A plan ends, the session of its initiative saves, is compacted, prepares a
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
	if len(typed) != 3 || !strings.Contains(typed[0], "initiative saved") || typed[1] != "/compact" || !strings.Contains(typed[2], "Ended: "+first) {
		t.Errorf("engine typed %q", typed)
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
	k.passes("the first task to start", func() bool { return k.item(task).Attempt != "" })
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

// passes has the server pass over its work until ok. Its first pass is at
// once, so a restart brings one, but it may read the host before the readiness
// probe it asked for answers, however often it is restarted. So the fourth
// server stays up for its second pass, 30 seconds later, which has the answer.
func (k *keptServer) passes(what string, ok func() bool) {
	k.t.Helper()
	servers := 0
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
}

// invites is what a loop on the stopped server's database sends a fake
// Telegram, since the server's own reaches only the real one.
func (k *keptServer) invites() []botCall {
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
	return slices.DeleteFunc(bot.sent("sendMessage"), func(c botCall) bool { return !strings.Contains(fmt.Sprint(c.Body), "Next step") })
}
