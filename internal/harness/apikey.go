package harness

import (
	"fmt"
	"maps"
	"slices"

	"github.com/dinoderek/engine/internal/hosts"
)

// APIKeyed is an adapter that can run a session on a named API key, declared
// under hosts.toml's [api_keys], instead of the harness's usual sign-in. An
// adapter without it runs no keyed session.
type APIKeyed interface {
	// RunsOnAPIKey reports whether the adapter can run a session on a named
	// API key.
	RunsOnAPIKey() bool
}

// RunsOnAPIKey reports whether the adapter called name, in set, can run a
// session on a named API key.
func RunsOnAPIKey(set Adapters, name string) bool {
	if set == nil {
		return false
	}
	a, ok := set.Get(name)
	if !ok || name == "" {
		return false
	}
	k, ok := a.(APIKeyed)
	return ok && k.RunsOnAPIKey()
}

// CheckAPIKeys refuses a config whose [api_keys] declaration lists a harness
// whose adapter cannot run on a named API key. Keys are checked in name
// order, so the error is the same every time.
func CheckAPIKeys(cfg *hosts.Config, set Adapters) error {
	for _, name := range slices.Sorted(maps.Keys(cfg.APIKeys)) {
		for _, h := range cfg.APIKeys[name].Harnesses {
			if !RunsOnAPIKey(set, h) {
				return fmt.Errorf("hosts.toml: api_keys.%s: harness %q cannot run on a named API key", name, h)
			}
		}
	}
	return nil
}

// CheckAPIKey checks a task's selection of the key called name for its
// harness against the config and the adapters: the declaration's checks
// (hosts.Config.CheckAPIKey), then the harness's support for named keys.
// Creation, edits, dispatch and launch all run it.
func CheckAPIKey(cfg *hosts.Config, set Adapters, name, harness string) error {
	if err := cfg.CheckAPIKey(name, harness); err != nil {
		return err
	}
	if !RunsOnAPIKey(set, harness) {
		return fmt.Errorf("api key %q: harness %q cannot run on a named API key", name, harness)
	}
	return nil
}
