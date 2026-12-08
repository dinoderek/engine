package hosts

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// APIKey is one [api_keys.<name>] declaration: the hosts that may hold the
// named key and the harnesses that may run on it. It is metadata only: the
// key itself lives in each host's own credential store, never in hosts.toml.
type APIKey struct {
	Hosts     []string
	Harnesses []string
}

// apiKeyName is a key's name: letters, digits, - and _, starting with a
// letter or digit, so it is safe as a path segment and a CLI argument.
var apiKeyName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*$`)

// ValidAPIKeyName reports whether name is a well-formed key name.
func ValidAPIKeyName(name string) bool { return apiKeyName.MatchString(name) }

// CheckAPIKey checks a task's selection of the key called name for harness:
// the key is declared, and the task names an explicit harness the
// declaration lists. The error names the key and the reason.
func (c *Config) CheckAPIKey(name, harness string) error {
	key, ok := c.APIKeys[name]
	switch {
	case !ok:
		return fmt.Errorf("api key %q is not declared under [api_keys] in hosts.toml", name)
	case harness == "":
		return fmt.Errorf("api key %q needs an explicit --harness: one of %s", name, strings.Join(key.Harnesses, ", "))
	case !slices.Contains(key.Harnesses, harness):
		return fmt.Errorf("api key %q is not declared for harness %q: its harnesses are %s", name, harness, strings.Join(key.Harnesses, ", "))
	}
	return nil
}

// CheckAPIKeyHost checks the selection and whether the declaration scopes it
// to host. The host's own readiness is checked separately.
func (c *Config) CheckAPIKeyHost(name, harness, host string) error {
	if err := c.CheckAPIKey(name, harness); err != nil {
		return err
	}
	if !slices.Contains(c.APIKeys[name].Hosts, host) {
		return fmt.Errorf("api key %q is not declared for host %s", name, host)
	}
	return nil
}

// apiKeys reads the optional [api_keys] table once the harnesses and hosts
// are known.
func (v *validator) apiKeys(c *Config, r *reader) {
	n := r.table("api_keys", false)
	v.children(n, "api_keys", func(name string, child *node) {
		where := "api_keys." + name
		if !ValidAPIKeyName(name) {
			v.fail(child.pos, "%s: the name must be letters, digits, - and _, starting with a letter or digit", where)
		}
		kr := v.reader(child, where)
		key := APIKey{
			Hosts:     v.keyScope(kr, "hosts", func(s string) bool { _, ok := c.Hosts[s]; return ok }, "[host]"),
			Harnesses: v.keyScope(kr, "harnesses", func(s string) bool { _, ok := c.Harnesses[s]; return ok }, "[harness]"),
		}
		kr.finish()
		if c.APIKeys == nil {
			c.APIKeys = map[string]APIKey{}
		}
		c.APIKeys[name] = key
	})
}

// keyScope reads a declaration's required, non-empty list of hosts or
// harnesses, each defined under table and listed once.
func (v *validator) keyScope(r *reader, key string, known func(string) bool, table string) []string {
	list, at := r.list(key, true)
	if at == nil {
		return nil
	}
	if len(list) == 0 {
		v.fail(at.pos, "%s: %s must list at least one", r.where, key)
	}
	for i, name := range list {
		if !known(name) {
			v.fail(at.pos, "%s: %s lists %q, which is not defined under %s", r.where, key, name, table)
		}
		if slices.Contains(list[:i], name) {
			v.fail(at.pos, "%s: %s lists %q twice", r.where, key, name)
		}
	}
	return list
}
