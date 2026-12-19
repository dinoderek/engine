package hosts

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// validator collects every violation, so the one reported is the first in the
// file whatever order the rules ran in.
type validator struct{ errs []*Error }

func (v *validator) fail(pos int, format string, args ...any) {
	v.errs = append(v.errs, &Error{Msg: fmt.Sprintf(format, args...), pos: pos})
}

func (v *validator) first() *Error {
	if len(v.errs) == 0 {
		return nil
	}
	first := v.errs[0]
	for _, e := range v.errs[1:] {
		if e.pos < first.pos {
			first = e
		}
	}
	return first
}

// reader reads typed keys from one table and flags the keys nothing read.
type reader struct {
	v     *validator
	n     *node
	where string
	used  map[string]bool
}

func (v *validator) reader(n *node, where string) *reader {
	return &reader{v: v, n: n, where: where, used: map[string]bool{}}
}

// lookup returns the key's value, or nil after recording why there is none.
func (r *reader) lookup(key string, k kind, required bool) *node {
	r.used[key] = true
	n := r.n.entries[key]
	switch {
	case n == nil && required:
		r.v.fail(r.n.pos, "%s: missing %s", r.where, key)
	case n == nil:
	case n.kind != k:
		r.v.fail(n.pos, "%s: %s must be %s", r.where, key, k)
	default:
		return n
	}
	return nil
}

// text reads a non-empty string.
func (r *reader) text(key string, required bool) (string, *node) {
	n := r.lookup(key, kString, required)
	if n == nil {
		return "", nil
	}
	if n.str == "" {
		r.v.fail(n.pos, "%s: %s must not be empty", r.where, key)
	}
	return n.str, n
}

// number reads an integer of at least lo, and says whether the key was set.
func (r *reader) number(key string, required bool, lo int) (int, bool) {
	n := r.lookup(key, kInt, required)
	if n == nil {
		return 0, false
	}
	if n.num < lo {
		r.v.fail(n.pos, "%s: %s must be at least %d", r.where, key, lo)
	}
	return n.num, true
}

func (r *reader) list(key string, required bool) ([]string, *node) {
	n := r.lookup(key, kArray, required)
	if n == nil {
		return nil, nil
	}
	return n.items, n
}

func (r *reader) table(key string, required bool) *node {
	return r.lookup(key, kTable, required)
}

// finish flags every key that was never read.
func (r *reader) finish() {
	for _, key := range r.n.order {
		if !r.used[key] {
			r.v.fail(r.n.entries[key].pos, "%s: unknown key %s", r.where, key)
		}
	}
}

// children reads each entry of the table as a table of its own.
func (v *validator) children(n *node, where string, each func(name string, child *node)) {
	if n == nil {
		return
	}
	for _, name := range n.order {
		child := n.entries[name]
		if child.kind != kTable {
			v.fail(child.pos, "%s.%s must be a table", where, name)
			continue
		}
		each(name, child)
	}
}

// decode validates the parsed file against the rules of the host config and
// builds the typed Config from it.
func decode(root *node) (*Config, *Error) {
	v := &validator{}
	c := &Config{Harnesses: map[string]Harness{}, Hosts: map[string]Host{}}
	r := v.reader(root, "top level")
	var defaultAt *node
	c.DefaultHarness, defaultAt = r.text("default_harness", true)
	c.GBPerSession, _ = r.number("gb_per_session", true, 1)
	c.ReserveGB, _ = r.number("reserve_gb", true, 0)
	c.HeavyCapabilities = v.capabilities(r, "heavy_capabilities")
	harnesses := r.table("harness", true)
	v.children(harnesses, "harness", func(name string, n *node) { c.Harnesses[name] = v.harness(name, n) })
	hosts := r.table("host", true)
	v.children(hosts, "host", func(name string, n *node) { c.Hosts[name] = v.host(c, name, n) })
	c.HarnessRatio = v.ratio(c, r)
	c.QuotaThresholds = v.thresholds(r)
	v.apiKeys(c, r)
	c.Recovery, c.RecoveryErr = decodeRecovery(r)
	r.finish()
	if hosts != nil && len(hosts.order) == 0 {
		v.fail(hosts.pos, "top level: no [host.<name>] is defined")
	}
	if harnesses != nil && len(harnesses.order) == 0 {
		v.fail(harnesses.pos, "top level: no [harness.<name>] is defined")
	}
	if defaultAt != nil && len(c.Harnesses) > 0 {
		if _, ok := c.Harnesses[c.DefaultHarness]; !ok {
			v.fail(defaultAt.pos, "top level: default_harness %q is not defined under [harness]", c.DefaultHarness)
		}
	}
	return c, v.first()
}

// launchPlaceholders are the {words} a launch line may use.
var launchPlaceholders = []string{"bin", "model", "effort", "name", "title", "clone"}

var placeholder = regexp.MustCompile(`\{([A-Za-z_]+)\}`)

func (v *validator) harness(name string, n *node) Harness {
	where := "harness." + name
	r := v.reader(n, where)
	h := Harness{Tiers: map[Tier]TierModel{}}
	h.MaxSessions, _ = r.number("max_sessions", true, 1)
	launch, at := r.text("launch", true)
	if at != nil {
		v.checkLaunch(where, launch, at.pos)
		h.Launch = launch
	}
	if tiers := r.table("tiers", true); tiers != nil {
		tr := v.reader(tiers, where+".tiers")
		for _, tier := range Tiers {
			h.Tiers[tier], _ = v.tier(tr, where+".tiers."+string(tier), tier, true)
		}
		for _, role := range Roles {
			if m, ok := v.tier(tr, where+".tiers."+string(role), role, false); ok {
				h.Tiers[role] = m
			}
		}
		tr.finish()
	}
	r.finish()
	return h
}

// efforts are the levels a tier may run at. High is the ceiling: the levels
// above it cost far more for little gain.
var efforts = []string{"minimal", "low", "medium", "high"}

// tier reads a tier's or a role's model and effort, and says whether it was
// set; a tier is required, a role optional.
func (v *validator) tier(tiers *reader, where string, tier Tier, required bool) (TierModel, bool) {
	n := tiers.table(string(tier), required)
	if n == nil {
		return TierModel{}, false
	}
	r := v.reader(n, where)
	var m TierModel
	m.Model, _ = r.text("model", true)
	effort, at := r.text("effort", true)
	if at != nil && effort != "" && !slices.Contains(efforts, effort) {
		v.fail(at.pos, "%s: effort %q must be one of %s; nothing above high", where, effort, strings.Join(efforts, ", "))
	}
	m.Effort = effort
	r.finish()
	return m, true
}

func (v *validator) checkLaunch(where, launch string, pos int) {
	if launch != "{bin}" && !strings.HasPrefix(launch, "{bin} ") {
		v.fail(pos, "%s: launch must start with {bin}, so it never runs whichever install is first on PATH", where)
	}
	if !strings.Contains(launch, "{model}") {
		v.fail(pos, "%s: launch must contain {model}", where)
	}
	for _, m := range placeholder.FindAllStringSubmatch(launch, -1) {
		if !slices.Contains(launchPlaceholders, m[1]) {
			v.fail(pos, "%s: launch uses unknown placeholder {%s}; known: %s", where, m[1], strings.Join(launchPlaceholders, ", "))
		}
	}
}

func (v *validator) host(c *Config, name string, n *node) Host {
	where := "host." + name
	r := v.reader(n, where)
	h := Host{Name: name, ReserveGB: c.ReserveGB, GBPerSession: c.GBPerSession}
	if addr, at := r.text("address", true); at != nil {
		h.Address = addr
		if user, machine, ok := strings.Cut(addr, "@"); !ok || user == "" || machine == "" || strings.Contains(machine, "@") || strings.HasPrefix(addr, "-") {
			v.fail(at.pos, "%s: address %q must be <user>@<tailscale name>", where, addr)
		}
	}
	v.hostHarnesses(c, r, &h)
	v.hostLimits(r, &h)
	v.hostCapabilities(r, &h)
	v.hostBin(r, &h)
	v.hostPath(r, &h)
	v.hostServices(r, &h)
	r.finish()
	return h
}

func (v *validator) hostHarnesses(c *Config, r *reader, h *Host) {
	list, at := r.list("harnesses", true)
	if at == nil {
		return
	}
	if len(list) == 0 {
		v.fail(at.pos, "%s: harnesses must list at least one harness", r.where)
	}
	for i, name := range list {
		if _, ok := c.Harnesses[name]; !ok {
			v.fail(at.pos, "%s: harnesses lists %q, which is not defined under [harness]", r.where, name)
		}
		if slices.Contains(list[:i], name) {
			v.fail(at.pos, "%s: harnesses lists %q twice", r.where, name)
		}
	}
	h.Harnesses = list
}

func (v *validator) hostLimits(r *reader, h *Host) {
	h.RAMGB, _ = r.number("ram_gb", true, 1)
	if n, ok := r.number("reserve_gb", false, 0); ok {
		h.ReserveGB = n
	}
	if n, ok := r.number("gb_per_session", false, 1); ok {
		h.GBPerSession = n
	}
	h.MaxSessions, _ = r.number("max_sessions", false, 1)
	if n, ok := r.number("max_heavy_sessions", false, 1); ok {
		h.MaxHeavySessions = n
		if slots := h.Slots(); n > slots {
			v.fail(r.n.entries["max_heavy_sessions"].pos, "%s: max_heavy_sessions (%d) must not exceed the host's %d sessions", r.where, n, slots)
		}
	}
}

func (v *validator) hostCapabilities(r *reader, h *Host) {
	h.Capabilities = v.capabilities(r, "capabilities")
}

// capabilities reads an optional list of known capabilities, each once.
func (v *validator) capabilities(r *reader, key string) []string {
	list, at := r.list(key, false)
	if at == nil {
		return nil
	}
	for i, name := range list {
		if !slices.Contains(Capabilities, name) {
			v.fail(at.pos, "%s: unknown capability %q; known: %s", r.where, name, strings.Join(Capabilities, ", "))
		}
		if slices.Contains(list[:i], name) {
			v.fail(at.pos, "%s: %s lists %q twice", r.where, key, name)
		}
	}
	return list
}

// hostBin reads the path of each harness binary: every harness the host runs
// has one, and no other does.
func (v *validator) hostBin(r *reader, h *Host) {
	bin := r.table("bin", true)
	if bin == nil || len(h.Harnesses) == 0 {
		return
	}
	br := v.reader(bin, r.where+".bin")
	h.Bin = map[string]string{}
	for _, harness := range h.Harnesses {
		if path, _ := br.text(harness, true); path != "" {
			h.Bin[harness] = path
		}
	}
	br.finish()
}

// hostPath reads the optional directories put first on a session's PATH:
// each absolute or under ~/, with no colon, which PATH reads as a separator.
func (v *validator) hostPath(r *reader, h *Host) {
	list, at := r.list("path", false)
	if at == nil {
		return
	}
	for i, dir := range list {
		switch {
		case !strings.HasPrefix(dir, "/") && !strings.HasPrefix(dir, "~/"):
			v.fail(at.pos, "%s: path entry %q must be an absolute directory or one under ~/", r.where, dir)
		case strings.Contains(dir, ":"):
			v.fail(at.pos, "%s: path entry %q must not contain a colon", r.where, dir)
		case slices.Contains(list[:i], dir):
			v.fail(at.pos, "%s: path lists %q twice", r.where, dir)
		}
	}
	h.Path = list
}

// ratio reads optional weights after the harness definitions are known.
func (v *validator) ratio(c *Config, r *reader) map[string]int {
	n := r.table("harness_ratio", false)
	if n == nil {
		return nil
	}
	rr := v.reader(n, "harness_ratio")
	weights := map[string]int{}
	before := len(v.errs)
	for _, name := range n.order {
		weights[name], _ = rr.number(name, true, 0)
	}
	// The ratio as a whole is judged only once every weight reads.
	if err := c.ValidateRatio(weights); err != nil && len(v.errs) == before {
		v.fail(n.pos, "%v", err)
	}
	return weights
}
