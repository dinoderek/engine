package controlcmd

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/harness"
	"github.com/dinoderek/engine/internal/harness/harnesstest"
	"github.com/dinoderek/engine/internal/harness/registry"
	"github.com/dinoderek/engine/internal/hosts"
)

const keptHosts = `default_harness = "claude"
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

[host.mac]
address = "me@mac"
harnesses = ["claude"]
ram_gb = 24
bin = { claude = "~/bin/claude" }
`

// keptEnv is environment on the configured host box, with an initiative and
// the fake harness "fake", whose sessions hold named conversations. Each
// sleep of the CLI's runs step, as the session loop would meanwhile.
func keptEnv(t *testing.T) (e Env, svc control.Service, in string, fake *harnesstest.Fake, step *func()) {
	t.Helper()
	e, svc = environment(t)
	dir := hosts.ConfigDir(e.Home)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{"host": "box\n", "hosts.toml": keptHosts} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	fake = &harnesstest.Fake{Called: "fake", Named: true, Dirs: map[string]string{}}
	e.Harnesses = harness.NewAdapters(&harnesstest.Fake{Called: "other"}, fake)
	at, run := time.Unix(0, 0), func() {}
	step = &run
	e.Retry = &Retry{Now: func() time.Time { return at }, Sleep: func(_ context.Context, d time.Duration) error { at = at.Add(d); (*step)(); return nil }}
	command(t, e, "repo", "add", "--title", "Demo", "--slug", "owner/demo", "--remote", "git@example.test:owner/demo.git")
	in = command(t, e, "initiative", "create", "--repo", "demo", "--word", "goal", "--title", "Reach the goal").Item.ID
	return e, svc, in, fake, step
}

// says runs a command that prints text, and returns it with the errors.
func says(t *testing.T, e Env, want int, args ...string) string {
	t.Helper()
	out, errOut := e.Out.(*bytes.Buffer), e.Err.(*bytes.Buffer)
	out.Reset()
	errOut.Reset()
	if code := Main(append([]string{"initiative"}, args...), e); code != want {
		t.Errorf("%v: exit %d, want %d: %s%s", args, code, want, out, errOut)
	}
	return out.String() + errOut.String()
}

func holds(t *testing.T, what, text string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(text, w) {
			t.Errorf("%s lacks %q:\n%s", what, w, text)
		}
	}
}

// opens is what the loop of a server on host does to open in's session there.
func opens(t *testing.T, svc control.Service, in, host string) func() {
	done := false
	return func() {
		if done {
			return
		}
		done = true
		if err := svc.ReserveSession(in, host, host, "fake", "c1"); err != nil {
			t.Error(err)
			return
		}
		var id string
		if err := svc.Store.Read(t.Context(), func(tx *control.Tx) error { id = tx.SessionWork(time.Now())[0].Attempt.ID; return tx.Err() }); err != nil {
			t.Error(err)
		}
		if _, err := svc.BeginOpening(id, false, 0, false); err != nil {
			t.Error(err)
		}
		if err := svc.SessionOpened(id, "@7", ""); err != nil {
			t.Error(err)
		}
	}
}

func TestTheSessionCommands(t *testing.T) {
	t.Parallel()
	e, svc, in, _, step := keptEnv(t)
	holds(t, "show, before any", says(t, e, 0, "session", "show", in), "has no session: engine initiative session open "+in)
	if got := says(t, e, 0, "session", "show", in, "--json"); got != "null\n" {
		t.Errorf("--json, before any: %q", got)
	}
	holds(t, "attach, before any", attachText(t, e, in), "engine initiative session open")

	*step = opens(t, svc, in, "mac")
	name := "demo-goal-" + in
	holds(t, "open", says(t, e, 0, "session", "open", in), name+" — open on mac", "in the harness's apps, where it is called "+name, "engine attach "+in)
	var ran []string
	e.Attach = func(args []string) error { ran = args; return nil }
	if text := attachText(t, e, in); text != "" || !strings.HasPrefix(strings.Join(ran, " "), "ssh -t me@mac ") || !strings.Contains(strings.Join(ran, " "), "=engine:@7") {
		t.Errorf("attach ran %q: %s", ran, text)
	}

	holds(t, "close", says(t, e, 0, "session", "close", in), name+" — closed", "still to be closed on mac")
	holds(t, "show", says(t, e, 0, "show", in), "\nSession\n   "+name+" — closed")
	// The loop does not come round: the command says what is to happen.
	*step = func() {}
	holds(t, "open, unanswered", says(t, e, 0, "session", "open", in), "not open", "it is about to open")
	if err := svc.SessionBlocked(in, "no harness"); err != nil {
		t.Fatal(err)
	}
	holds(t, "show, blocked", says(t, e, 0, "session", "show", in), "Why: no harness")

	for _, args := range [][]string{{"session"}, {"session", "end", in}, {"session", "open"}, {"session", "open", in, "more"}, {"session", "show", in, "--request-key", "k"},
		{"session", "attach", in, "c1", "more"}, {"session", "open", in, "--force"}} {
		holds(t, strings.Join(args, " "), says(t, e, 2, args...), "usage: engine initiative")
	}
	says(t, e, 1, "session", "open", "n99")
}

func attachText(t *testing.T, e Env, id string) string {
	t.Helper()
	e.Err.(*bytes.Buffer).Reset()
	Main([]string{"attach", id}, e)
	return e.Err.(*bytes.Buffer).String()
}

func TestAttachTakesTheCallingConversation(t *testing.T) {
	t.Parallel()
	e, _, in, fake, _ := keptEnv(t)
	work := t.TempDir()
	holds(t, "attach outside a session", says(t, e, 1, "session", "attach", in), "name the conversation")
	holds(t, "attach of a stranger", says(t, e, 1, "session", "attach", in, "c5"), "no such fake conversation")
	fake.Current, fake.Dirs["c1"], fake.Dirs["c2"] = "c1", work, filepath.Join(work, "gone")
	holds(t, "attach of one whose directory is gone", says(t, e, 1, "session", "attach", in, "c2"), "no such file")
	holds(t, "attach", says(t, e, 0, "session", "attach", in), "A copy of conversation c1, in "+work+" on box")
	fake.Dirs["c3"] = work
	holds(t, "attach by ID", says(t, e, 0, "session", "attach", in, "c3"), "A copy of conversation c3, in "+work+" on box")
	if err := os.Remove(filepath.Join(hosts.ConfigDir(e.Home), "hosts.toml")); err != nil {
		t.Fatal(err)
	}
	holds(t, "attach on another host", says(t, e, 1, "session", "attach", in), "this host keeps no sessions")
}

func TestTheInitiativeSettingsHostAndComments(t *testing.T) {
	t.Parallel()
	e, _, in, _, _ := keptEnv(t)
	for _, c := range [][]string{{"the server's own"}, {"mac", "host", "mac"}, {"mac"}, {"the server's own", "host", ""}} {
		holds(t, strings.Join(c, " "), says(t, e, 0, append([]string{"settings"}, c[1:]...)...), c[0])
	}
	for _, args := range [][]string{{"settings", "host"}, {"settings", "colour", "red"}, {"settings", "--request-key", "k"}, {"settings", "--all"}} {
		holds(t, strings.Join(args, " "), says(t, e, 2, args...), "usage: engine initiative")
	}
	host := func(args ...string) string {
		t.Helper()
		return command(t, e, append([]string{"initiative", "edit", in}, args...)...).Item.Host
	}
	if got := host("--host", "mac", "--title", "Go"); got != "mac" {
		t.Errorf("the host is %q", got)
	}
	if got := host("--host="); got != "" {
		t.Errorf("cleared, it is %q", got)
	}
	holds(t, "an edit of nothing", says(t, e, 2, "edit", in), "--title or --host")
	says(t, e, 0, "say", in, "Mind", "the", "cost")
	if got := command(t, e, "updates", in).Updates; !slices.ContainsFunc(got, func(u control.Update) bool { return u.Body == "Mind the cost" && u.Author == "operator" }) {
		t.Errorf("the thread: %+v", got)
	}
}

func TestANewConversationsHarness(t *testing.T) {
	t.Parallel()
	all := registry.New(harness.Env{})
	capable := ""
	for _, name := range all.Names() {
		if a, _ := all.Get(name); a != nil {
			if _, ok := a.Conversations(); ok {
				capable = name
			}
		}
	}
	for _, c := range []struct {
		runs []string
		def  string
		want string
	}{{all.Names(), capable, capable}, {all.Names(), "another", capable}, {nil, capable, ""}} {
		if got := conversationHarness(all, &hosts.Config{DefaultHarness: c.def}, hosts.Host{Name: "h", Harnesses: c.runs}); got != c.want || capable == "" {
			t.Errorf("a host that runs %v, by default %s, uses %q, want %q", c.runs, c.def, got, c.want)
		}
	}
}
