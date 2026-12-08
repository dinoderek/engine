package hostops

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStatusAdvertisesOnlyLocalKeyReadiness(t *testing.T) {
	h := newHome(t, "mac")
	key := keyedHome(t, h)
	d := Deps{Home: h.dir, Tmux: (&tmuxFake{}).tmux()}
	st, err := ReadStatus(d)
	if err != nil {
		t.Fatal(err)
	}
	assertKeyStatus(t, st, h.dir, true, "")
	if err := os.Remove(filepath.Join(key, "auth.json")); err != nil {
		t.Fatal(err)
	}
	st, err = ReadStatus(d)
	if err != nil {
		t.Fatal(err)
	}
	assertKeyStatus(t, st, h.dir, false, "local key login is missing")
}

func assertKeyStatus(t *testing.T, st Status, home string, ready bool, reason string) {
	t.Helper()
	wire, err := json.Marshal(st.APIKeys)
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{home, fixtureKey, "boxkey", "auth.json"} {
		if strings.Contains(string(wire), bad) {
			t.Fatalf("status advertises %q: %s", bad, wire)
		}
	}
	for _, k := range st.APIKeys {
		if k.Name == "k" && k.Harness == "codex" && k.Ready == ready && strings.Contains(k.Reason, reason) {
			return
		}
	}
	t.Fatalf("key status %s, want ready %t and reason %q", wire, ready, reason)
}
