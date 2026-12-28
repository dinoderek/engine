package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

// keptHarnessScript is a harness that holds named conversations: it logs its
// directory and arguments, lists itself as idle, files a transcript under its
// conversation, and echoes each line typed to it, in a box with room for a
// long one. $HOME/begin and $HOME/react, if they are there, do what the session
// does about its kickoff, which ends it if that fails, and about a line. A
// /clear gives it another conversation, listed in $HOME/cleared, at the address
// it had. It runs without a PATH.
const keptHarnessScript = `#!/bin/sh
state=$HOME/.claude
case $1 in
auth)
  while [ -x "$HOME/probe-poll" ] && [ ! -f "$HOME/` + keptProbeResult + `" ]; do
    "$HOME/probe-poll" 0.1 || exit 1
  done
  echo '{"loggedIn": true}'; exit 0;;
agents) printf '['; sep=; for f in "$state"/sessions/*.json; do [ -r "$f" ] || continue
  read -r line < "$f" || continue; printf '%s%s' "$sep" "$line"; sep=,; done; echo ']'; exit 0;;
esac
printf '%s|%s\n' "$PWD" "$*" >> "$HOME/launched"
id=; copied=; kickoff=
while [ $# -gt 0 ]; do case $1 in
  --session-id) id=$2; shift;;
  --resume) copied=$2; shift;;
  --) kickoff=$2; break;;
esac; shift; done
id=${id:-$copied}
address=session_01${id%%-*} clears=0
file() { printf '{"pid":%s,"sessionId":"%s","status":"idle","bridgeSessionId":"%s"}\n' $$ "$id" "$address" > "$state/sessions/$$.json"; }
react() { [ ! -x "$HOME/react" ] || "$HOME/react" "$id" "$1" >> "$HOME/reacted" 2>&1; }
file
[ -z "$kickoff" ] || [ ! -x "$HOME/begin" ] || "$HOME/begin" "$kickoff" >> "$HOME/began" 2>&1 || exit 0
while :; do
  printf '──────\n❯ \n\n\n\n\n\n\n\n──────\033[8A\r\033[2C'
  IFS= read -r line || exit 0
  printf '\r\033[J'
  echo "$line" >> "$HOME/typed"
  react "$line"
  if [ "$line" = /clear ]; then
    clears=$((clears+1)) id=c1ea4ed0-0000-4000-8000-$(printf '%08d%04d' $$ $((clears+1)))
    echo "$id" >> "$HOME/cleared"
    file
    react /cleared
  fi
done
`

// keptServer is a server whose own host, box, keeps sessions for real: real
// git and a private tmux server, reached through a wrapper that is all the
// tmux there is on its PATH.
type keptServer struct {
	*serverProcess
	dir   string // the repository the server clones
	tools string
	tmux  func(args ...string) string
}

func newKeptServer(t *testing.T) *keptServer {
	t.Helper()
	k := &keptServer{tools: t.TempDir()}
	home := serverHome(t)
	socket := "engine-cli-kept-" + control.Secret()[:16] // two parallel tests may read the same clock
	for _, name := range []string{"tmux", "git"} {
		bin, err := exec.LookPath(name)
		if err != nil {
			t.Skip(name + " is not installed")
		}
		wrapper := "#!/bin/sh\nexec " + bin + ` "$@"` + "\n"
		if name == "tmux" {
			wrapper = "#!/bin/sh\nexec " + bin + " -L " + socket + ` -f /dev/null "$@"` + "\n"
			k.tmux = func(args ...string) string {
				out, _ := exec.CommandContext(t.Context(), bin, append([]string{"-L", socket}, args...)...).CombinedOutput()
				return strings.TrimSpace(string(out))
			}
			t.Cleanup(func() {
				path, _ := exec.Command(bin, "-L", socket, "display-message", "-p", "#{socket_path}").Output()
				_ = exec.Command(bin, "-L", socket, "kill-server").Run()
				if p := strings.TrimSpace(string(path)); strings.Contains(p, socket) {
					_ = os.Remove(p)
				}
			})
		}
		writeExec(t, filepath.Join(k.tools, name), wrapper)
	}
	for _, name := range []string{"sleep", "cat", "tail", "date"} { // what engine's windows run
		bin, err := exec.LookPath(name)
		if err == nil {
			err = os.Symlink(bin, filepath.Join(k.tools, name))
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	writeExec(t, filepath.Join(home, "bin", "claude"), keptHarnessScript)
	for _, dir := range []string{".claude/sessions", ".claude/projects"} {
		if err := os.MkdirAll(filepath.Join(home, dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(t, filepath.Join(home, ".gitconfig"), "[user]\n\tname = Kept\n\temail = kept@example.test\n[init]\n\tdefaultBranch = main\n")
	writeFile(t, filepath.Join(home, ".claude.json"), "{}")
	writeFile(t, filepath.Join(home, ".config", "engine", "host"), "box\n")
	writeFile(t, filepath.Join(home, ".config", "engine", "hosts.toml"), `default_harness = "claude"
gb_per_session = 8
reserve_gb = 8

[harness.claude]
max_sessions = 1
launch = "{bin} --model {model} --effort {effort} -n {title}"
tiers.deep     = { model = "m", effort = "high" }
tiers.standard = { model = "m", effort = "high" }
tiers.light    = { model = "m", effort = "high" }

[host.box]
address = "me@box"
harnesses = ["claude"]
ram_gb = 24
bin = { claude = "~/bin/claude" }
`)
	k.serverProcess = startServerOn(t, home, filepath.Join(t.TempDir(), "control.db"), k.tools)
	return k
}

// remote is a repository with one commit, reached as a file.
func (k *keptServer) remote() string {
	k.t.Helper()
	dir := filepath.Join(k.t.TempDir(), "o", "demo.git")
	for _, args := range [][]string{{"init", "-q", dir}, {"-C", dir, "commit", "-q", "--allow-empty", "-m", "base"}} {
		cmd := exec.CommandContext(k.t.Context(), filepath.Join(k.tools, "git"), args...)
		cmd.Env = append(processEnv(), "HOME="+k.home)
		if out, err := cmd.CombinedOutput(); err != nil {
			k.t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	k.dir = dir
	return "file://" + dir
}

func (k *keptServer) lines(file string) []string {
	data, _ := os.ReadFile(filepath.Join(k.home, file))
	return strings.FieldsFunc(string(data), func(r rune) bool { return r == '\n' })
}

func (k *keptServer) eventually(what string, ok func() bool) {
	k.t.Helper()
	k.pollUntil(what, 50*time.Millisecond, ok)
}

func (k *keptServer) pollUntil(what string, interval time.Duration, ok func() bool) {
	k.t.Helper()
	for deadline := time.Now().Add(60 * time.Second); !ok(); time.Sleep(interval) {
		if time.Now().After(deadline) {
			k.t.Fatalf("gave up waiting for %s; launched %q; stderr %s", what, k.lines("launched"), k.stderr.String())
		}
	}
}

func (k *keptServer) session(name string) control.SessionView {
	k.t.Helper()
	var v control.SessionView
	if err := json.Unmarshal([]byte(k.run("", "initiative", "session", "show", name, "--json")), &v); err != nil {
		k.t.Fatal(err)
	}
	return v
}

// flag is the value of an argument in a launch line.
func flagOf(line, name string) string {
	_, rest, _ := strings.Cut(line, " "+name+" ")
	value, _, _ := strings.Cut(rest, " ")
	return value
}

// The operator opens an initiative's session, comments, loses its window and
// closes it, then brings in a conversation of their own, all through the CLI.
func TestAnInitiativesSessionIsKeptThroughTheCLI(t *testing.T) {
	t.Parallel()
	k := newKeptServer(t)
	k.made("", "repo", "add", "--title", "Demo", "--slug", "o/demo", "--remote", k.remote())
	in := k.made("Be fast.", "init", "create", "--repo", "demo", "--word", "goal", "--title", "Reach the goal", "--brief-file", "-")
	name := "demo-goal-" + in

	text := k.run("", "initiative", "session", "open", name)
	first := k.lines("launched")
	if len(first) != 1 || !strings.Contains(first[0], "initiative "+name+" mode") {
		t.Fatalf("launched %q, stderr %s, printed %s", first, k.stderr.String(), text)
	}
	conversation := flagOf(first[0], "--session-id")
	short, _, _ := strings.Cut(conversation, "-")
	for _, want := range []string{name + " — open on box", "Carry on at https://claude.ai/code/session_01" + short, "engine attach " + in} {
		if !strings.Contains(text, want) {
			t.Errorf("open lacks %q:\n%s", want, text)
		}
	}

	k.run("", "initiative", "say", name, "Mind the cost")
	k.eventually("the pointer", func() bool { return len(k.lines("typed")) == 1 })
	if typed := k.lines("typed")[0]; !strings.Contains(typed, "engine updates "+in) || strings.Contains(typed, "Mind the cost") {
		t.Errorf("typed %q", typed)
	}

	k.tmux("kill-server")
	k.run("", "tell", name, "Still there?") // the loop looks at once
	k.eventually("the resume", func() bool { return len(k.lines("launched")) == 2 })
	again := k.lines("launched")[1]
	if flagOf(again, "--resume") != conversation || strings.Contains(again, " -- ") {
		t.Errorf("resumed %q, want conversation %s", again, conversation)
	}
	k.run("", "initiative", "session", "open", name) // waits until it is open
	k.run("", "initiative", "session", "close", name)
	k.eventually("the close", func() bool { return len(k.session(name).Left) == 0 })
	if v, windows := k.session(name), k.tmux("list-windows", "-a", "-F", "#{window_name}"); v.Open || v.Attempt != "" || strings.Contains(windows, name) {
		t.Errorf("closed: %+v, windows %q", v, windows)
	}

	k.attachesACopy(in, name)
}

// attachesACopy attaches the operator's own conversation, from the shell of
// its session, which has gone elsewhere since, and deletes the initiative.
func (k *keptServer) attachesACopy(in, name string) {
	t := k.t
	t.Helper()
	work, own := filepath.Join(k.home, "work"), "7c1d2e3f-0a1b-4c2d-9e3f-4a5b6c7d8e9f"
	folder := filepath.Join(k.home, ".claude", "projects", strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' {
			return r
		}
		return '-'
	}, work))
	for _, dir := range []string{work, folder} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	transcript, notes := filepath.Join(folder, own+".jsonl"), filepath.Join(work, "notes.txt")
	writeFile(t, transcript, fmt.Sprintf(`{"cwd":%q}`+"\n", work))
	writeFile(t, notes, "mine\n")
	attach := engineCommand(t.Context(), t, k.home, "initiative", "session", "attach", name)
	attach.Dir = t.TempDir()
	attach.Env = append(attach.Env, "ENGINE_SERVER_URL="+k.url(), "CLAUDE_CODE_SESSION_ID="+own)
	out, err := attach.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "A copy of conversation "+own+", in "+work+" on box") {
		t.Fatalf("attach: %v: %s", err, out)
	}
	copied := k.lines("launched")[2]
	if !strings.HasPrefix(copied, work+"|") || flagOf(copied, "--resume") != own || !strings.Contains(copied, "--fork-session") || slices.Contains([]string{"", own}, flagOf(copied, "--session-id")) {
		t.Errorf("the copy: %q", copied)
	}
	k.run("", "delete", name)
	k.eventually("the copy to close", func() bool { return !strings.Contains(k.tmux("list-windows", "-a", "-F", "#{window_name}"), name) })
	if string(readFile(t, notes)) != "mine\n" || string(readFile(t, transcript)) != fmt.Sprintf(`{"cwd":%q}`+"\n", work) {
		t.Error("the operator's files changed")
	}
}

// An attach from a host that keeps no sessions is refused, and nothing is
// sent.
func TestAnAttachNeedsAHostThatKeepsSessions(t *testing.T) {
	t.Parallel()
	cmd := engineCommand(t.Context(), t, serverHome(t), "initiative", "session", "attach", "n1", "7c1d2e3f-0a1b-4c2d-9e3f-4a5b6c7d8e9f")
	cmd.Env = append(cmd.Env, "ENGINE_SERVER_URL=http://127.0.0.1:1")
	if out, err := cmd.CombinedOutput(); err == nil || !strings.Contains(string(out), "keeps no sessions") {
		t.Errorf("attach: %v: %s", err, out)
	}
}

// A fake poll publishes the probe result or fails, without using a clock.
func TestKeptHarnessWaitsForProbe(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, poll  string
		ready, fail bool
	}{
		{"already published", "exit 1", true, false},
		{"published during status", ": > \"$HOME/" + keptProbeResult + "\"", false, false},
		{"poll interrupted", "exit 1", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			home := t.TempDir()
			result := filepath.Join(home, keptProbeResult)
			if err := os.MkdirAll(filepath.Dir(result), 0o700); err != nil {
				t.Fatal(err)
			}
			if tc.ready {
				writeFile(t, result, "{}")
			}
			bin := filepath.Join(home, "harness")
			writeExec(t, bin, keptHarnessScript)
			writeExec(t, filepath.Join(home, "probe-poll"), "#!/bin/sh\n"+tc.poll+"\n")
			cmd := exec.CommandContext(t.Context(), bin, "auth", "status")
			cmd.Env = []string{"HOME=" + home}
			out, err := cmd.CombinedOutput()
			if (err != nil) != tc.fail || !tc.fail && strings.TrimSpace(string(out)) != `{"loggedIn": true}` {
				t.Fatalf("auth: %s, %v", out, err)
			}
			if _, err := os.Stat(result); !tc.fail && err != nil {
				t.Fatal(err)
			}
		})
	}
}
