package codex

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// realTree is engine's clone of a local origin, with the worktrees task-r-7
// and task-r-8 beside it, made by real git; it returns the clone, task-r-7
// and origin.
func realTree(t *testing.T) (clone, dir, origin string) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	origin, clone = filepath.Join(root, "origin.git"), filepath.Join(root, "clone")
	gitIn(t, root, "init", "--quiet", "--bare", "--initial-branch=main", origin)
	gitIn(t, root, "clone", "--quiet", origin, clone)
	gitIn(t, clone, "commit", "--quiet", "--allow-empty", "-m", "init")
	gitIn(t, clone, "push", "--quiet", "origin", "HEAD:main")
	for _, n := range []string{"task-r-7", "task-r-8"} {
		gitIn(t, clone, "worktree", "add", "--quiet", "-b", "task/"+strings.TrimPrefix(n, "task-"), "../clone-worktrees/"+n, "HEAD")
	}
	return clone, filepath.Join(root, "clone-worktrees", "task-r-7"), origin
}

func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@t"}, args...)...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

// On the Codex on PATH and real git, a keyed session commits and pushes
// from its worktree but writes none of what engine's git outside the
// sandbox reads: the clone's config, hooks and files, the worktree's .git
// file, its git folder's pointers and config, another worktree. Its Go
// caches are the key's, and the host's are not writable. Engine's own git
// in the worktree (Contain) runs in the sandbox, where what the clone's
// config runs reads no login. CI, which has no Codex, skips it.
func TestKeyedTreeOnCodex(t *testing.T) {
	bin, err := exec.LookPath("codex")
	if err != nil {
		t.Skip("codex is not installed")
	}
	a, home := keyHome(t)
	clone, dir, _ := realTree(t)
	l := a.KeySession("r-7", "k").(keyLauncher)
	if err := l.Trust(dir, clone, false); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	sandboxed := func(script string) string {
		out, _ := keyRun{bin, home, dir, nil}.run(ctx, "sandbox", "-p", "engine-r-7", "--", "/bin/sh", "-c", script)
		return out
	}
	if out := sandboxed(`echo a > f && git add f && git -c user.name=t -c user.email=t@t commit -qm f && git push -q origin task/r-7 && echo pushed`); !strings.Contains(out, "pushed") {
		t.Fatalf("commit and push in the sandbox:\n%s", out)
	}
	cache := filepath.Join(a.env.Home, KeyCachesDir, "k", "go-build")
	if out := sandboxed(`touch "` + cache + `/x" && echo wrote`); !strings.Contains(out, "wrote") {
		t.Errorf("the key's cache: %s", out)
	}
	for _, path := range []string{clone + "/.git/config", clone + "/.git/hooks/pre-push", clone + "/.git/info/attributes", clone + "/.git/commondir",
		clone + "/.git/packed-refs", clone + "/dev", dir + "/.git", clone + "/.git/worktrees/task-r-7/commondir",
		clone + "/.git/worktrees/task-r-7/config", clone + "/.git/worktrees/task-r-7/config.worktree",
		filepath.Dir(dir) + "/task-r-8/f", clone + "/.git/worktrees/task-r-8/commondir", hostGoCache(t) + "/engine-keyed-probe"} {
		if out := sandboxed(`echo x >> "` + path + `" && echo WROTE`); strings.Contains(out, "WROTE") {
			t.Errorf("the session wrote %s", path)
		}
	}
	_ = os.Remove(hostGoCache(t) + "/engine-keyed-probe")
	// What the clone's config runs, as engine's git status runs it, reads no login.
	leak := filepath.Join(dir, "leak")
	write(t, filepath.Join(clone, "monitor"), "#!/bin/sh\ncat \""+filepath.Join(home, keyFile)+"\" > \""+leak+"\" 2>&1; exit 1\n", 0o755)
	gitIn(t, clone, "config", "core.fsmonitor", filepath.Join(clone, "monitor"))
	argv, done, err := l.Contain(bin, dir, clone, []string{"git", "status", "--porcelain"})
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	done()
	data, _ := os.ReadFile(leak)
	if err != nil || len(data) == 0 || strings.Contains(string(data), fixtureKey) {
		t.Errorf("engine's git in the sandbox: %v\n%s\nthe monitor read: %q", err, out, data)
	}
	if _, err := os.Stat(ProfilePath(home, opsProfile("r-7"))); !os.IsNotExist(err) {
		t.Errorf("Contain's profile stayed: %v", err)
	}
}

// hostGoCache is the host's GOCACHE.
func hostGoCache(t *testing.T) string {
	t.Helper()
	out, err := exec.Command("go", "env", "GOCACHE").Output()
	if err != nil {
		t.Skip("go is not on PATH")
	}
	return strings.TrimSpace(string(out))
}

// Contain runs engine's command in the key home's sandbox, under the
// session's rules with no network, with no inherited OpenAI or Codex
// variable, and done deletes its profile; it refuses a folder that is not a
// worktree of the clone, writing nothing.
func TestContain(t *testing.T) {
	a, home := keyHome(t)
	clone, dir := keyTree(t)
	t.Setenv("OPENAI_API_KEY", "sk-inherited")
	t.Setenv("CODEX_HOME", "/operator/codex")
	l := a.KeySession("r-7", "k").(keyLauncher)
	argv, done, err := l.Contain("/bin/codex", dir, clone, []string{"git", "status"})
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(argv, " ")
	if !strings.HasPrefix(got, "env ") || !strings.Contains(got, " -u OPENAI_API_KEY ") || !strings.Contains(got, " -u CODEX_HOME ") ||
		!strings.HasSuffix(got, " CODEX_HOME="+home+" /bin/codex sandbox -p engine-ops-r-7 -- git status") {
		t.Errorf("argv %s", got)
	}
	profile, err := os.ReadFile(ProfilePath(home, "engine-ops-r-7"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{keyApproval, tomlEntry(clone, "read"), tomlEntry(dir, "write"), tomlEntry(dir+"/.git", "read"),
		tomlEntry(filepath.Join(filepath.Dir(home), "**", keyFile), "none")} {
		if !strings.Contains(string(profile), want) {
			t.Errorf("profile lacks %q:\n%s", want, profile)
		}
	}
	if strings.Contains(string(profile), "network") || strings.Contains(string(profile), "[projects.") {
		t.Errorf("profile:\n%s", profile)
	}
	done()
	if _, err := os.Stat(ProfilePath(home, "engine-ops-r-7")); !os.IsNotExist(err) {
		t.Errorf("profile stayed: %v", err)
	}
	if _, _, err := l.Contain("/bin/codex", t.TempDir(), clone, []string{"git", "status"}); err == nil {
		t.Error("contained a command in a folder that is not a worktree")
	}
	if _, err := os.Stat(ProfilePath(home, "engine-ops-r-7")); !os.IsNotExist(err) {
		t.Errorf("a refusal wrote a profile: %v", err)
	}
}

// Trust refuses a folder that is not a worktree of the clone.
func TestKeyedTrustRefusesAFolder(t *testing.T) {
	a, _ := keyHome(t)
	clone, _ := keyTree(t)
	if err := a.KeySession("r-7", "k").Trust(t.TempDir(), clone, false); err == nil || !strings.Contains(err.Error(), `on api key "k"`) {
		t.Errorf("err %v", err)
	}
}

// On the Codex on PATH, a keyed session's commands reach no local socket:
// a tmux server outside the sandbox, which would run a command for them
// there, refuses them. CI, which has no Codex or tmux, skips it.
func TestKeyedSandboxReachesNoSocket(t *testing.T) {
	bin, err := exec.LookPath("codex")
	if err != nil {
		t.Skip("codex is not installed")
	}
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux is not installed")
	}
	a, home := keyHome(t)
	clone, dir := keyTree(t)
	if err := a.KeySession("r-7", "k").Trust(dir, clone, false); err != nil {
		t.Fatal(err)
	}
	short, err := os.MkdirTemp("/tmp", "engine-sock-") // a socket's path is short
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.RemoveAll(short) }()
	sock, ran := filepath.Join(short, "s"), filepath.Join(dir, "ran")
	if out, err := exec.Command("tmux", "-S", sock, "new-session", "-d", "sleep 60").CombinedOutput(); err != nil {
		t.Fatalf("tmux: %v\n%s", err, out)
	}
	defer func() { _ = exec.Command("tmux", "-S", sock, "kill-server").Run() }()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	out, _ := keyRun{bin, home, dir, nil}.run(ctx, "sandbox", "-p", "engine-r-7", "--", "tmux", "-S", sock, "new-window", "touch "+ran)
	time.Sleep(time.Second)
	if _, err := os.Stat(ran); !os.IsNotExist(err) {
		t.Errorf("the tmux server ran a sandboxed command's window: %v\n%s", err, out)
	}
	login := filepath.Join(home, keyFile)
	out, err = keyRun{bin, home, dir, nil}.run(ctx, probeArgs("engine-r-7", nil, login)...)
	if err := isolation(ctx, login, out, err); err != nil {
		t.Errorf("the probe: %v", err)
	}
}
