package harness_test

import (
	"testing"

	"github.com/dinoderek/engine/internal/harness"
	"github.com/dinoderek/engine/internal/harness/harnesstest"
	"github.com/dinoderek/engine/internal/hosts"
)

// keyedConfig declares key k for the harnesses given.
func keyedConfig(harnesses ...string) *hosts.Config {
	return &hosts.Config{APIKeys: map[string]hosts.APIKey{"k": {Hosts: []string{"mac"}, Harnesses: harnesses}}}
}

func TestRunsOnAPIKeyAsksTheAdapter(t *testing.T) {
	set := harness.NewAdapters(&harnesstest.Fake{Called: "plain"}, &harnesstest.Fake{Called: "keyed", Keyed: true})
	for name, want := range map[string]bool{"keyed": true, "plain": false, "unknown": false, "": false} {
		if got := harness.RunsOnAPIKey(set, name); got != want {
			t.Errorf("RunsOnAPIKey(%q) = %v, want %v", name, got, want)
		}
	}
	if harness.RunsOnAPIKey(nil, "keyed") {
		t.Error("no adapters ran on a key")
	}
}

func TestCheckAPIKeysRefusesAHarnessWithoutSupport(t *testing.T) {
	set := harness.NewAdapters(&harnesstest.Fake{Called: "plain"}, &harnesstest.Fake{Called: "keyed", Keyed: true})
	if err := harness.CheckAPIKeys(keyedConfig("keyed"), set); err != nil {
		t.Errorf("supported: %v", err)
	}
	if err := harness.CheckAPIKeys(&hosts.Config{}, set); err != nil {
		t.Errorf("no declarations: %v", err)
	}
	err := harness.CheckAPIKeys(keyedConfig("keyed", "plain"), set)
	if err == nil || err.Error() != `hosts.toml: api_keys.k: harness "plain" cannot run on a named API key` {
		t.Errorf("unsupported: %v", err)
	}
}

func TestCheckAPIKeySelection(t *testing.T) {
	set := harness.NewAdapters(&harnesstest.Fake{Called: "plain"}, &harnesstest.Fake{Called: "keyed", Keyed: true})
	if err := harness.CheckAPIKey(keyedConfig("keyed"), set, "k", "keyed"); err != nil {
		t.Errorf("compatible: %v", err)
	}
	cases := []struct {
		cfg                *hosts.Config
		key, harness, want string
	}{
		{keyedConfig("keyed"), "other", "keyed", `api key "other" is not declared under [api_keys] in hosts.toml`},
		{keyedConfig("keyed"), "k", "", `api key "k" needs an explicit --harness: one of keyed`},
		{keyedConfig("keyed"), "k", "plain", `api key "k" is not declared for harness "plain": its harnesses are keyed`},
		{keyedConfig("plain"), "k", "plain", `api key "k": harness "plain" cannot run on a named API key`},
	}
	for _, c := range cases {
		if err := harness.CheckAPIKey(c.cfg, set, c.key, c.harness); err == nil || err.Error() != c.want {
			t.Errorf("CheckAPIKey(%q, %q) = %v, want %q", c.key, c.harness, err, c.want)
		}
	}
}
