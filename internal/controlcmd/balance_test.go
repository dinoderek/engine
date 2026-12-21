package controlcmd

import (
	"net/http/httptest"
	"testing"

	"github.com/dinoderek/engine/internal/control"
)

func TestBalanceCLI(t *testing.T) {
	t.Parallel()
	e, svc := environment(t)
	svc.BalanceDefaults = func() (control.BalanceDefaults, error) {
		return control.BalanceDefaults{Backends: map[string]int{"claude": 3, "codex": 3}, Default: "claude"}, nil
	}
	token := control.Secret()
	server := httptest.NewServer(control.Handler(svc, token, t.Logf))
	t.Cleanup(server.Close)
	e.Client = &control.Client{URL: server.URL, Token: token}
	fixed := command(t, e, "balance", "set", "claude=2", "codex=1").Balance
	got := command(t, e, "balance", "set", "codex=1", "--for", "12h").Balance
	if got.Temporary == nil || got.Effective["claude"] != 0 || got.Fixed["claude"] != fixed.Fixed["claude"] {
		t.Fatalf("CLI temporary balance = %+v", got)
	}
	if b := command(t, e, "balance", "show").Balance; b.Version != got.Version {
		t.Fatalf("CLI show = %+v", b)
	}
	if b := command(t, e, "balance", "clear").Balance; b.Temporary != nil || b.Effective["claude"] != 2 {
		t.Fatalf("CLI clear = %+v", b)
	}
	if b := command(t, e, "balance", "reset").Balance; b.FixedSource != "hosts.toml" {
		t.Fatalf("CLI reset = %+v", b)
	}
}

func TestBalanceCLIUsage(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{
		{}, {"unknown"}, {"clear", "--for", "1h"}, {"set"}, {"set", "codex"}, {"set", "codex=-1"},
		{"set", "codex=1", "codex=2"}, {"set", "--for", "30m", "codex=1"}, {"set", "--for", "", "codex=1"},
	} {
		if _, err := parseBalance(args); err == nil {
			t.Errorf("accepted %v", args)
		}
	}
}
