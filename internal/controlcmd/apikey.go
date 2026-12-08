package controlcmd

import (
	"fmt"
	"path/filepath"

	"github.com/dinoderek/engine/internal/harness"
	"github.com/dinoderek/engine/internal/harness/registry"
	"github.com/dinoderek/engine/internal/hosts"
)

// apiKeyAdapters are the adapters as far as named API keys go: whether each
// runs on one needs nothing from the host.
func apiKeyAdapters(e Env) harness.Adapters {
	return registry.New(harness.Env{Home: e.Home, Getenv: e.Getenv})
}

// apiKeyCheck is the server's check of a task's named API key: the fleet
// config, read afresh as every server read of it is, must declare the key
// for the task's harness, and that harness's adapter must run on one.
func apiKeyCheck(e Env) func(name, harnessName string) error {
	adapters := apiKeyAdapters(e)
	return func(name, harnessName string) error {
		cfg, err := hosts.Load(filepath.Join(hosts.ConfigDir(e.Home), "hosts.toml"))
		if err != nil {
			return fmt.Errorf("api key %q: %w", name, err)
		}
		if err = harness.CheckAPIKeys(cfg, adapters); err != nil {
			return err
		}
		return harness.CheckAPIKey(cfg, adapters, name, harnessName)
	}
}

func apiKeyHostCheck(e Env) func(name, harness, host string) error {
	return func(name, harness, host string) error {
		cfg, err := hosts.Load(filepath.Join(hosts.ConfigDir(e.Home), "hosts.toml"))
		if err != nil {
			return fmt.Errorf("could not read the fleet key declarations")
		}
		return cfg.CheckAPIKeyHost(name, harness, host)
	}
}

// checkAPIKeyDeclarations refuses to start a server whose hosts.toml declares
// a named API key for a harness that cannot run on one. A file that does not
// load is left to the coordinator, which reports it on every pass.
func checkAPIKeyDeclarations(e Env) error {
	cfg, err := hosts.Load(filepath.Join(hosts.ConfigDir(e.Home), "hosts.toml"))
	if err != nil {
		return nil
	}
	return harness.CheckAPIKeys(cfg, apiKeyAdapters(e))
}
