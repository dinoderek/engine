// Package hosts reads engine's host config: the harnesses and machines of
// ~/.config/engine/hosts.toml, and this machine's name from
// ~/.config/engine/host. It parses the file with the TOML library and reports
// the first violation in the file: a syntax error with its line, a rule
// violation with its table and key.
package hosts

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/dinoderek/engine/internal/recovery"
)

// Tier names how much judgement a task needs, and so how much model. A
// harness maps every tier to a model and an effort level. The planner's rule
// for choosing one is in the engine skill's plan reference.
type Tier string

// The tiers, strongest first.
const (
	Deep     Tier = "deep"
	Standard Tier = "standard"
	Light    Tier = "light"
)

// Tiers lists every tier: the ones a card may name.
var Tiers = []Tier{Deep, Standard, Light}

// The roles are runs that build no card: a plan's planner, the reviewer a
// build spawns, the decider, the one-shot process that answers an unattended
// question, the diagnostician, the one that diagnoses a recovery decision,
// and the session a host keeps open for an initiative. A harness may map each
// to its own model and effort; one it leaves out runs at Deep, the
// diagnostician at Light. A card never names a role.
const (
	Planner       Tier = "planner"
	Reviewer      Tier = "reviewer"
	Decider       Tier = "decider"
	Diagnostician Tier = "diagnostician"
	Initiative    Tier = "initiative"
)

// Roles lists every role.
var Roles = []Tier{Planner, Reviewer, Decider, Diagnostician, Initiative}

// Capabilities lists what a host may declare and a card may require.
var Capabilities = []string{"macos", "linux", "ios", "vm", "docker"}

// ParseTier returns the tier named s.
func ParseTier(s string) (Tier, error) {
	if t := Tier(s); slices.Contains(Tiers, t) {
		return t, nil
	}
	return "", fmt.Errorf("unknown tier %q: want deep, standard or light", s)
}

// TierModel is the model and effort level a tier runs at.
type TierModel struct {
	Model  string
	Effort string
}

// Harness is one agent CLI engine launches.
type Harness struct {
	// MaxSessions caps the harness across all hosts.
	MaxSessions int
	// Launch is the launch line, with {bin}, {model}, {effort}, {name},
	// {title} and {clone} placeholders.
	Launch string
	Tiers  map[Tier]TierModel
}

// Host is one machine that runs sessions.
type Host struct {
	Name    string
	Address string // <user>@<tailscale name>, passed to ssh as is
	// Harnesses are the names of the harnesses the host runs.
	Harnesses    []string
	RAMGB        int
	ReserveGB    int
	GBPerSession int
	// MaxSessions replaces the count derived from RAM; 0 means derive it.
	MaxSessions int
	// MaxHeavySessions caps the heavy sessions below Slots; 0 means no cap
	// of their own.
	MaxHeavySessions int
	Capabilities     []string
	// Bin is the path of each harness binary, as written: it may start with ~.
	Bin map[string]string
	// Path are directories put first on PATH for the host's sessions and
	// readiness probes, in order, as written: each may start with ~/.
	Path []string
	// Services records how the host runs the control server; the zero value
	// records nothing.
	Services Services
}

// Slots is how many sessions the host runs at once: MaxSessions when set,
// else (RAMGB - ReserveGB) / GBPerSession rounded down, never below 0.
func (h Host) Slots() int {
	if h.MaxSessions > 0 {
		return h.MaxSessions
	}
	if h.GBPerSession < 1 {
		return 0
	}
	return max(0, (h.RAMGB-h.ReserveGB)/h.GBPerSession)
}

// HeavySlots is how many heavy sessions the host runs at once:
// MaxHeavySessions when set, else all its slots.
func (h Host) HeavySlots() int {
	if h.MaxHeavySessions > 0 {
		return h.MaxHeavySessions
	}
	return h.Slots()
}

// Runs reports whether the host runs the harness.
func (h Host) Runs(harness string) bool { return slices.Contains(h.Harnesses, harness) }

// Config is a validated hosts.toml.
type Config struct {
	DefaultHarness string
	HarnessRatio   map[string]int
	// QuotaThresholds is the percent of each usage window at which a
	// harness is near full, by window name.
	QuotaThresholds map[string]int
	GBPerSession    int
	ReserveGB       int
	// HeavyCapabilities make a task heavy when its card or repository requires
	// one.
	HeavyCapabilities []string
	Harnesses         map[string]Harness
	Hosts             map[string]Host
	// APIKeys are the named API keys a task may select, by name; nil when
	// none is declared.
	APIKeys map[string]APIKey
	// Recovery is the effective policy the [recovery] table states. When the
	// table is invalid it is recovery.Off and RecoveryErr says why; the rest
	// of the file still loads.
	Recovery    recovery.Policy
	RecoveryErr *Error
}

// HostNames lists the configured hosts, sorted.
func (c *Config) HostNames() []string {
	names := make([]string, 0, len(c.Hosts))
	for name := range c.Hosts {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// Heavy reports whether a task that requires these capabilities is heavy.
func (c *Config) Heavy(requires []string) bool { return IsHeavy(requires, c.HeavyCapabilities) }

// IsHeavy reports whether requires names one of the heavy capabilities.
func IsHeavy(requires, heavy []string) bool {
	return slices.ContainsFunc(requires, func(r string) bool { return slices.Contains(heavy, r) })
}

// Model returns the model and effort the harness runs a tier or a role at; a
// role the harness leaves out runs at Deep, the diagnostician at Light.
func (c *Config) Model(harness string, tier Tier) (TierModel, error) {
	h, ok := c.Harnesses[harness]
	if !ok {
		return TierModel{}, fmt.Errorf("harness %q is not in hosts.toml", harness)
	}
	m, ok := h.Tiers[tier]
	if !ok && slices.Contains(Roles, tier) {
		fallback := Deep
		if tier == Diagnostician {
			fallback = Light
		}
		m, ok = h.Tiers[fallback]
	}
	if !ok {
		return TierModel{}, fmt.Errorf("harness %q has no tier %q", harness, tier)
	}
	return m, nil
}

// Local returns the host this machine is, by the name in its host file.
func (c *Config) Local(name string) (Host, error) {
	h, ok := c.Hosts[name]
	if !ok {
		return Host{}, fmt.Errorf("host %q is not in hosts.toml (hosts: %s)", name, strings.Join(c.HostNames(), ", "))
	}
	return h, nil
}

// Parse validates the text of a hosts.toml. The error is an *Error.
func Parse(src string) (*Config, error) {
	root, err := parse(src)
	if err != nil {
		return nil, err
	}
	c, bad := decode(root)
	if bad != nil {
		return nil, bad
	}
	return c, nil
}

// Load reads and validates the hosts.toml at path.
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read host config: %w", err)
	}
	c, err := Parse(string(data))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return c, nil
}

// ReadHostName reads this machine's name from its host file: one line.
func ReadHostName(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read host file: %w", err)
	}
	name := strings.TrimSpace(string(data))
	switch {
	case name == "":
		return "", errors.New(path + " is empty: it holds this host's name")
	case strings.ContainsAny(name, " \t\r\n"):
		return "", errors.New(path + " must hold one host name on one line")
	}
	return name, nil
}

// ConfigDir is where the host config lives under home.
func ConfigDir(home string) string { return filepath.Join(home, ".config", "engine") }

// Open loads hosts.toml and the host file from dir, and returns the config
// with the host this machine is.
func Open(dir string) (*Config, Host, error) {
	c, err := Load(filepath.Join(dir, "hosts.toml"))
	if err != nil {
		return nil, Host{}, err
	}
	name, err := ReadHostName(filepath.Join(dir, "host"))
	if err != nil {
		return nil, Host{}, err
	}
	h, err := c.Local(name)
	if err != nil {
		return nil, Host{}, err
	}
	return c, h, nil
}
