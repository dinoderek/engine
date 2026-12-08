package keys

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/harness"
	"github.com/dinoderek/engine/internal/harness/harnesstest"
	"github.com/dinoderek/engine/internal/hosts"
)

// harnessTOML is one harness's table.
func harnessTOML(name string) string {
	return "[harness." + name + `]
max_sessions = 1
launch = "{bin} -m {model}"
tiers.deep     = { model = "m", effort = "high" }
tiers.standard = { model = "m", effort = "high" }
tiers.light    = { model = "m", effort = "low" }
`
}

// keysTOML is a fleet where this host, mac, runs keyed, second and plain;
// plain's adapter cannot hold a key, and other runs nowhere.
var keysTOML = `default_harness = "keyed"
gb_per_session = 8
reserve_gb = 8

` + harnessTOML("keyed") + harnessTOML("second") + harnessTOML("plain") + harnessTOML("other") + `
[host.mac]
address = "me@mac"
harnesses = ["keyed", "second", "plain"]
ram_gb = 16
bin = { keyed = "~/bin/keyed", second = "~/bin/second", plain = "~/bin/plain" }

[host.devbox]
address = "me@devbox"
harnesses = ["keyed", "other"]
ram_gb = 16
bin = { keyed = "~/bin/keyed", other = "~/bin/other" }

[api_keys.k]
hosts = ["mac", "devbox"]
harnesses = ["keyed"]

[api_keys.elsewhere]
hosts = ["devbox"]
harnesses = ["keyed"]

[api_keys.unrun]
hosts = ["mac", "devbox"]
harnesses = ["other"]

[api_keys.plainkey]
hosts = ["mac"]
harnesses = ["plain"]

[api_keys.both]
hosts = ["mac"]
harnesses = ["keyed", "second"]
`

// fixture is a home on host mac with keysTOML, the fake adapters, and a
// stdin that fails the test when a refusal reads it.
type fixture struct {
	t        *testing.T
	home     string
	keyed    *harnesstest.Fake
	second   *harnesstest.Fake
	in       *guardReader
	out, err bytes.Buffer
	uid      int
}

// guardReader is stdin: it records a read, and serves key.
type guardReader struct {
	key  *strings.Reader
	read bool
}

func (g *guardReader) Read(p []byte) (int, error) {
	g.read = true
	return g.key.Read(p)
}

func newFixture(t *testing.T, toml string) *fixture {
	t.Helper()
	home := t.TempDir()
	dir := hosts.ConfigDir(home)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string]string{"hosts.toml": toml, "host": "mac\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return &fixture{
		t: t, home: home, uid: os.Getuid(),
		keyed:  &harnesstest.Fake{Called: "keyed", Keyed: true, KeyRoot: filepath.Join(home, "keys")},
		second: &harnesstest.Fake{Called: "second", Keyed: true, KeyRoot: filepath.Join(home, "keys2")},
		in:     &guardReader{key: strings.NewReader("sk-secret-one")},
	}
}

func (f *fixture) deps() Deps {
	return Deps{
		Home: f.home, UID: f.uid, In: f.in, Out: &f.out, Err: &f.err,
		Harnesses: harness.NewAdapters(f.keyed, f.second, &harnesstest.Fake{Called: "plain"}),
	}
}

// run runs engine key args, wants code, and returns stdout and stderr.
func (f *fixture) run(code int, args ...string) (string, string) {
	f.t.Helper()
	f.out.Reset()
	f.err.Reset()
	if got := Main(args, f.deps()); got != code {
		f.t.Fatalf("engine key %v: exit %d, want %d\nstdout: %s\nstderr: %s", args, got, code, f.out.String(), f.err.String())
	}
	return f.out.String(), f.err.String()
}

// login is key k's login file for the keyed harness.
func (f *fixture) login() string { return filepath.Join(f.home, "keys", "k", "login") }

func TestUsage(t *testing.T) {
	f := newFixture(t, keysTOML)
	if _, stderr := f.run(2); !strings.Contains(stderr, "usage: engine key") {
		t.Errorf("no command: %q", stderr)
	}
	if stdout, _ := f.run(0, "--help"); !strings.Contains(stdout, "provision <name> [--harness <name>] --stdin") {
		t.Errorf("help: %q", stdout)
	}
	cases := map[string][]string{
		`engine key: unknown command "rm"`:                                  {"rm", "k"},
		"engine key provision: reads the key from stdin only: pass --stdin": {"provision", "k"},
		"engine key provision: takes one key name, got 0":                   {"provision", "--stdin"},
		"engine key smoke: takes one key name, got 2":                       {"smoke", "k", "j"},
		"engine key status: takes no key name, got k":                       {"status", "k"},
		"engine key status: unknown flag --harness":                         {"status", "--harness", "keyed"},
		"engine key smoke: unknown flag --stdin":                            {"smoke", "k", "--stdin"},
		"engine key provision: unknown flag --harness":                      {"provision", "k", "--stdin", "--harness"},
	}
	for want, args := range cases {
		if _, stderr := f.run(2, args...); !strings.HasPrefix(stderr, want+"\n") {
			t.Errorf("%v: stderr %q, want %q", args, stderr, want)
		}
	}
	if f.in.read {
		t.Error("a usage error read stdin")
	}
}

func TestProvisionRefusesBeforeReadingStdin(t *testing.T) {
	f := newFixture(t, keysTOML)
	cases := map[string][]string{
		`"../k" is not a key name: letters, digits, - and _`:                                    {"../k"},
		`api key "nope" is not declared under [api_keys] in hosts.toml`:                         {"nope"},
		`api key "elsewhere" is not declared for this host, mac: its hosts are devbox`:          {"elsewhere"},
		`this host, mac, runs none of api key "unrun"'s harnesses: other`:                       {"unrun"},
		`this host, mac, does not run harness "other"`:                                          {"unrun", "--harness", "other"},
		`api key "k" is not declared for harness "second": its harnesses are keyed`:             {"k", "--harness=second"},
		`api key "plainkey": harness "plain" cannot run on a named API key`:                     {"plainkey"},
		`api key "both" is declared for keyed and second, which this host runs: pass --harness`: {"both"},
	}
	for want, args := range cases {
		_, stderr := f.run(1, append([]string{"provision", "--stdin"}, args...)...)
		if stderr != "engine key provision: "+want+"\n" {
			t.Errorf("%v: stderr %q, want %q", args, stderr, want)
		}
	}
	if f.in.read {
		t.Error("a refusal read stdin")
	}
	if len(f.keyed.Calls()) != 0 {
		t.Errorf("a refusal ran the adapter: %v", f.keyed.Calls())
	}
}

func TestProvisionRefusesATerminal(t *testing.T) {
	f := newFixture(t, keysTOML)
	dev, err := os.Open(os.DevNull)
	must(t, err)
	defer func() { _ = dev.Close() }()
	d := f.deps()
	d.In = dev
	if code := Main([]string{"provision", "k", "--stdin"}, d); code != 1 || !strings.HasPrefix(f.err.String(), "engine key provision: stdin is a terminal or device: pipe the key in") {
		t.Errorf("exit %d: %q", code, f.err.String())
	}
	if len(f.keyed.Calls()) != 0 {
		t.Errorf("ran the adapter: %v", f.keyed.Calls())
	}
}

func TestProvisionRefusesWithoutHostConfig(t *testing.T) {
	f := newFixture(t, keysTOML)
	if err := os.Remove(filepath.Join(hosts.ConfigDir(f.home), "host")); err != nil {
		t.Fatal(err)
	}
	if _, stderr := f.run(1, "provision", "k", "--stdin"); !strings.Contains(stderr, "read host file") {
		t.Errorf("stderr %q", stderr)
	}
	if _, stderr := f.run(1, "status"); !strings.Contains(stderr, "engine key status: read host file") {
		t.Errorf("status: %q", stderr)
	}
}

func TestProvisionEnrollsThenRotates(t *testing.T) {
	f := newFixture(t, keysTOML)
	stdout, _ := f.run(0, "provision", "k", "--stdin")
	home := filepath.Join(f.home, "keys", "k")
	if stdout != "k (keyed): enrolled the login in "+home+"\n" {
		t.Errorf("stdout %q", stdout)
	}
	if err := (place{home: home, file: "login"}).check(f.uid); err != nil {
		t.Fatalf("enrolled login: %v", err)
	}
	if data, _ := os.ReadFile(f.login()); string(data) != "sk-secret-one" {
		t.Errorf("login holds %q", data)
	}
	f.in = &guardReader{key: strings.NewReader("sk-secret-two")}
	if stdout, _ := f.run(0, "provision", "k", "--harness", "keyed", "--stdin"); stdout != "k (keyed): rotated the login in "+home+"\n" {
		t.Errorf("rotate: %q", stdout)
	}
	if data, _ := os.ReadFile(f.login()); string(data) != "sk-secret-two" {
		t.Errorf("rotated login holds %q", data)
	}
	checkNoStage(t, filepath.Join(f.home, "keys"))
	calls := f.keyed.Calls()
	if len(calls) != 4 || !strings.HasPrefix(calls[0], "enroll-key "+filepath.Join(f.home, "bin", "keyed")+" "+filepath.Join(f.home, "keys", ".k.stage-")) ||
		!strings.HasPrefix(calls[1], "key-ready ") || strings.Contains(calls[1], home+" ") {
		t.Errorf("adapter calls %q: want enroll and ready in a stage, twice", calls)
	}
}

// checkNoStage fails when a stage directory is left under parent.
func checkNoStage(t *testing.T, parent string) {
	t.Helper()
	entries, err := os.ReadDir(parent)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.Contains(e.Name(), ".stage-") {
			t.Errorf("stage %s left behind", e.Name())
		}
	}
}

func TestFailedRotationKeepsTheLogin(t *testing.T) {
	for name, set := range map[string]func(*fixture){
		"login fails":    func(f *fixture) { f.keyed.EnrollErr = errors.New("login exited 1") },
		"stage unusable": func(f *fixture) { f.keyed.KeyReadyErr = errors.New("no API key login") },
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, keysTOML)
			f.run(0, "provision", "k", "--stdin")
			before, _ := os.ReadFile(f.login())
			set(f)
			f.in = &guardReader{key: strings.NewReader("sk-secret-two")}
			_, stderr := f.run(1, "provision", "k", "--stdin")
			if !strings.HasPrefix(stderr, "engine key provision: k (keyed): ") || !strings.HasSuffix(stderr, "; the login already there is unchanged\n") {
				t.Errorf("stderr %q", stderr)
			}
			if after, _ := os.ReadFile(f.login()); !bytes.Equal(before, after) {
				t.Errorf("login changed: %q, was %q", after, before)
			}
			checkNoStage(t, filepath.Join(f.home, "keys"))
		})
	}
}

func TestFailedFirstEnrollmentSaysSo(t *testing.T) {
	f := newFixture(t, keysTOML)
	f.keyed.EnrollErr = errors.New("login exited 1")
	if _, stderr := f.run(1, "provision", "k", "--stdin"); stderr != "engine key provision: k (keyed): login exited 1\n" {
		t.Errorf("stderr %q", stderr)
	}
	if _, err := os.Lstat(f.login()); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a failed enrollment left a login: %v", err)
	}
	checkNoStage(t, filepath.Join(f.home, "keys"))
}

func TestProvisionClearsAStaleStage(t *testing.T) {
	f := newFixture(t, keysTOML)
	stale := filepath.Join(f.home, "keys", ".k.stage-crashed")
	if err := os.MkdirAll(stale, 0o700); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(f.home, "keys", ".kk.stage-other")
	if err := os.MkdirAll(other, 0o700); err != nil {
		t.Fatal(err)
	}
	f.run(0, "provision", "k", "--stdin")
	if _, err := os.Stat(stale); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("stale stage kept: %v", err)
	}
	if _, err := os.Stat(other); err != nil {
		t.Errorf("another key's stage removed: %v", err)
	}
}

func TestProvisionRefusesToWriteThroughAFault(t *testing.T) {
	cases := map[string]func(f *fixture) string{
		"symlinked login": func(f *fixture) string {
			target := filepath.Join(f.home, "elsewhere")
			must(f.t, os.WriteFile(target, []byte("theirs"), 0o600))
			must(f.t, os.Symlink(target, f.login()))
			return f.login() + ": a symlink, not the file itself"
		},
		"open parent": func(f *fixture) string {
			must(f.t, os.Chmod(filepath.Join(f.home, "keys"), 0o755))
			return filepath.Join(f.home, "keys") + ": mode 0755, want 0700"
		},
		"loose login": func(f *fixture) string {
			must(f.t, os.WriteFile(f.login(), []byte("old"), 0o644))
			must(f.t, os.Chmod(f.login(), 0o644))
			return f.login() + ": mode 0644, want 0600"
		},
	}
	for name, fault := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, keysTOML)
			must(t, os.MkdirAll(filepath.Join(f.home, "keys", "k"), 0o700))
			want := fault(f)
			if _, stderr := f.run(1, "provision", "k", "--stdin"); !strings.Contains(stderr, want) {
				t.Errorf("stderr %q, want %q", stderr, want)
			}
			if f.in.read || slices.ContainsFunc(f.keyed.Calls(), func(c string) bool { return strings.HasPrefix(c, "enroll-key") }) {
				t.Error("enrolled through a fault")
			}
		})
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
