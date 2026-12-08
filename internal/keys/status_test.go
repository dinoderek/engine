package keys

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestStatusReportsEachDeclaredKey(t *testing.T) {
	f := newFixture(t, keysTOML)
	keys := filepath.Join(f.home, "keys")
	stdout, _ := f.run(1, "status")
	want := "both (keyed): not ready: " + keys + ": missing; enroll it: engine key provision both --harness keyed --stdin\n" +
		"both (second): not ready: " + filepath.Join(f.home, "keys2") + ": missing; enroll it: engine key provision both --harness second --stdin\n" +
		"k (keyed): not ready: " + keys + ": missing; enroll it: engine key provision k --harness keyed --stdin\n" +
		`plainkey (plain): not ready: api key "plainkey": harness "plain" cannot run on a named API key` + "\n"
	if stdout != want {
		t.Errorf("stdout:\n%s\nwant:\n%s", stdout, want)
	}
	f.run(0, "provision", "k", "--stdin")
	stdout, _ = f.run(1, "status")
	if !strings.Contains(stdout, "\nk (keyed): ready\n") {
		t.Errorf("enrolled key: %q", stdout)
	}
	f.keyed.KeyReadyErr = errors.New("no API key login")
	if stdout, _ = f.run(1, "status"); !strings.Contains(stdout, "\nk (keyed): not ready: no API key login\n") {
		t.Errorf("adapter's reason: %q", stdout)
	}
	if slices.ContainsFunc(f.keyed.Calls(), func(c string) bool { return strings.HasPrefix(c, "smoke-key") }) {
		t.Errorf("status made a request: %q", f.keyed.Calls())
	}
}

func TestStatusAllReadyAndNoneDeclared(t *testing.T) {
	f := newFixture(t, strings.Split(keysTOML, "[api_keys.elsewhere]")[0])
	f.run(0, "provision", "k", "--stdin")
	if stdout, _ := f.run(0, "status"); stdout != "k (keyed): ready\n" {
		t.Errorf("stdout %q", stdout)
	}
	f = newFixture(t, strings.Split(keysTOML, "[api_keys.k]")[0])
	if stdout, _ := f.run(0, "status"); stdout != "no api key is declared for this host\n" {
		t.Errorf("none: %q", stdout)
	}
}

func TestCheckPathReportsEachFault(t *testing.T) {
	dir := t.TempDir()
	uid := os.Getuid()
	parent := filepath.Join(dir, "parent")
	home := filepath.Join(parent, "home")
	must(t, os.MkdirAll(home, 0o700))
	must(t, os.Chmod(parent, 0o700))
	p := place{home: home, file: "login"}
	login := p.login()
	if err := p.check(uid); err == nil || err.Error() != login+": missing" || !missing(err) {
		t.Errorf("missing: %v", err)
	}
	must(t, os.WriteFile(login, []byte("x"), 0o600))
	if err := p.check(uid); err != nil {
		t.Errorf("good: %v", err)
	}
	if err := p.check(uid + 1); err == nil || !strings.Contains(err.Error(), "parent: owned by uid") {
		t.Errorf("another account's: %v", err)
	}
	cases := []struct {
		name  string
		spoil func()
		want  string
	}{
		{"group-readable", func() { must(t, os.Chmod(login, 0o640)) }, login + ": mode 0640, want 0600"},
		{"world-readable", func() { must(t, os.Chmod(login, 0o604)) }, login + ": mode 0604, want 0600"},
		{"symlink", func() {
			must(t, os.Rename(login, login+".real"))
			must(t, os.Symlink(login+".real", login))
		}, login + ": a symlink, not the file itself"},
		{"directory", func() { must(t, os.Remove(login)); must(t, os.Mkdir(login, 0o700)) }, login + ": not a regular file"},
		{"wrong-mode home", func() { must(t, os.Chmod(home, 0o750)) }, home + ": mode 0750, want 0700"},
		{"wrong-mode parent", func() { must(t, os.Chmod(parent, 0o711)) }, parent + ": mode 0711, want 0700"},
		{"home a file", func() {
			must(t, os.RemoveAll(home))
			must(t, os.WriteFile(home, nil, 0o600))
		}, home + ": not a directory"},
	}
	for _, c := range cases {
		must(t, os.Chmod(parent, 0o700))
		must(t, os.RemoveAll(home))
		must(t, os.Mkdir(home, 0o700))
		must(t, os.WriteFile(login, []byte("x"), 0o600))
		c.spoil()
		if err := p.check(uid); err == nil || err.Error() != c.want {
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
		}
	}
}

func TestSmoke(t *testing.T) {
	f := newFixture(t, keysTOML)
	stdout, _ := f.run(1, "smoke", "k")
	if !strings.HasPrefix(stdout, "k (keyed): not ready, so no request was made: ") || !strings.HasSuffix(stdout, "; enroll it: engine key provision k --harness keyed --stdin\n") {
		t.Errorf("not ready: %q", stdout)
	}
	if slices.ContainsFunc(f.keyed.Calls(), func(c string) bool { return strings.HasPrefix(c, "smoke-key") }) {
		t.Error("smoked a key that is not ready")
	}
	f.run(0, "provision", "k", "--stdin")
	if stdout, _ = f.run(0, "smoke", "k"); stdout != "k (keyed): smoke passed: the API accepted the key\n" {
		t.Errorf("passed: %q", stdout)
	}
	f.keyed.SmokeErr = errors.New("the API refused the key")
	if stdout, _ = f.run(1, "smoke", "k", "--harness", "keyed"); stdout != "k (keyed): smoke failed: the API refused the key\n" {
		t.Errorf("failed: %q", stdout)
	}
	if _, stderr := f.run(1, "smoke", "nope"); stderr != "engine key smoke: api key \"nope\" is not declared under [api_keys] in hosts.toml\n" {
		t.Errorf("undeclared: %q", stderr)
	}
	last := f.keyed.Calls()[len(f.keyed.Calls())-1]
	if last != "smoke-key "+filepath.Join(f.home, "bin", "keyed")+" "+filepath.Join(f.home, "keys", "k") {
		t.Errorf("smoke ran %q", last)
	}
}

func TestStatusFunctionNeverSmokes(t *testing.T) {
	f := newFixture(t, keysTOML)
	f.run(0, "provision", "k", "--stdin")
	list, err := Status(context.Background(), f.deps())
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, r := range list {
		names = append(names, r.Name+"/"+r.Harness)
	}
	if strings.Join(names, " ") != "both/keyed both/second k/keyed plainkey/plain" {
		t.Errorf("listed %v", names)
	}
	for _, c := range f.keyed.Calls() {
		if strings.HasPrefix(c, "smoke-key") {
			t.Errorf("Status smoked: %q", c)
		}
	}
}
