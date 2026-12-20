package control

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"time"
)

// BalanceDefaults is the fleet's configured backends and its hosts.toml balance.
type BalanceDefaults struct {
	Backends map[string]int
	Ratio    map[string]int
	Default  string
}

// BalanceWeights encodes exact integer weights as decimal strings for
// browser clients. Both JSON integer and decimal string inputs are accepted.
type BalanceWeights map[string]int

func (w BalanceWeights) MarshalJSON() ([]byte, error) {
	if w == nil {
		return []byte("null"), nil
	}
	values := make(map[string]string, len(w))
	for name, weight := range w {
		values[name] = strconv.Itoa(weight)
	}
	return json.Marshal(values)
}

func (w *BalanceWeights) UnmarshalJSON(raw []byte) error {
	var values map[string]json.Number
	if err := json.Unmarshal(raw, &values); err != nil {
		return err
	}
	if values == nil {
		*w = nil
		return nil
	}
	weights := make(BalanceWeights, len(values))
	for name, value := range values {
		weight, err := strconv.Atoi(value.String())
		if err != nil {
			return fmt.Errorf("weight for %q must be an integer: %w", name, err)
		}
		weights[name] = weight
	}
	*w = weights
	return nil
}

// BalanceChange sets or clears one layer of the balance.
type BalanceChange struct {
	Mode    string         `json:"mode"`
	Weights BalanceWeights `json:"weights,omitempty"`
	Hours   int            `json:"hours,omitempty"`
}

// TemporaryBalance takes precedence until ExpiresAt, exclusive.
type TemporaryBalance struct {
	Weights   BalanceWeights `json:"weights"`
	ExpiresAt time.Time      `json:"expires_at"`
}

type balanceRecord struct {
	Version   int
	Fixed     map[string]int
	Temporary *TemporaryBalance
}

// BackendBalance describes the fixed, temporary and effective weights.
type BackendBalance struct {
	Version              int               `json:"version"`
	Backends             []string          `json:"backends"`
	Fixed                BalanceWeights    `json:"fixed"`
	FixedSource          string            `json:"fixed_source"`
	FixedUnavailable     string            `json:"fixed_unavailable,omitempty"`
	Temporary            *TemporaryBalance `json:"temporary,omitempty"`
	TemporaryUnavailable string            `json:"temporary_unavailable,omitempty"`
	Effective            BalanceWeights    `json:"effective"`
	EffectiveSource      string            `json:"effective_source"`
}

func (t *Tx) balance() balanceRecord {
	b, ok := fetch[balanceRecord](t, "SELECT data FROM marks WHERE name='backend-balance'")
	if !ok {
		b.Version = 1
	}
	return b
}

// BackendBalance reads the policy in the same snapshot as a dispatch decision.
func (t *Tx) BackendBalance(d BalanceDefaults, now time.Time) BackendBalance {
	return t.balance().effective(d, now)
}

func (b balanceRecord) effective(d BalanceDefaults, now time.Time) BackendBalance {
	out := BackendBalance{Version: b.Version, Backends: slices.Sorted(maps.Keys(d.Backends)), Fixed: d.Ratio, FixedSource: "hosts.toml"}
	if out.Fixed == nil {
		out.Fixed = map[string]int{d.Default: 1}
	}
	out.Effective, out.EffectiveSource = out.Fixed, "hosts.toml"
	if b.Fixed != nil {
		out.Fixed, out.FixedSource = b.Fixed, "server"
		if err := validateWeights(d, b.Fixed); err != nil {
			out.FixedUnavailable = err.Error()
		} else {
			out.Effective, out.EffectiveSource = b.Fixed, "fixed"
		}
	}
	if tmp := b.Temporary; tmp != nil && now.Before(tmp.ExpiresAt) {
		out.Temporary = tmp
		if err := validateWeights(d, tmp.Weights); err != nil {
			out.TemporaryUnavailable = err.Error()
		} else {
			out.Effective, out.EffectiveSource = tmp.Weights, "temporary"
		}
	}
	return out
}

func (s Service) balanceCommand(tx *Tx, a Actor, r Request) (Response, error) {
	if err := operator(a); err != nil {
		return Response{}, err
	}
	if s.BalanceDefaults == nil {
		return Response{}, problem(503, "backend configuration is unavailable")
	}
	d, err := s.BalanceDefaults()
	if err != nil {
		return Response{}, fmt.Errorf("read backend configuration: %w", err)
	}
	now, b := s.now(), tx.balance()
	if r.Op == "balance-change" {
		if r.Version != 0 && r.Version != b.Version {
			return Response{}, problem(409, "the backend balance changed; reload and try again")
		}
		if err := b.change(r.Balance, d, now); err != nil {
			return Response{}, err
		}
		b.Version++
		tx.mustWrite()
		tx.exec("INSERT OR REPLACE INTO marks(name,data) VALUES('backend-balance',?)", tx.encode(b))
	}
	out := b.effective(d, now)
	return Response{Balance: &out}, nil
}

func (b *balanceRecord) change(c *BalanceChange, d BalanceDefaults, now time.Time) error {
	if c == nil {
		return problem(400, "a backend balance change is required")
	}
	switch c.Mode {
	case "fixed", "temporary":
		return b.set(c, d, now)
	case "reset", "clear":
		if c.Weights != nil || c.Hours != 0 {
			return problem(400, "clearing a balance takes no weights or duration")
		}
		if c.Mode == "reset" {
			b.Fixed = nil
		} else {
			b.Temporary = nil
		}
		return nil
	default:
		return problem(400, "unknown balance mode %q", c.Mode)
	}
}

// MaxBalanceHours is the largest whole hour duration a time.Duration holds.
const MaxBalanceHours = int((1<<63 - 1) / int64(time.Hour))

func (b *balanceRecord) set(c *BalanceChange, d BalanceDefaults, now time.Time) error {
	if err := validateWeights(d, c.Weights); err != nil {
		return err
	}
	weights := maps.Clone(c.Weights)
	maps.DeleteFunc(weights, func(_ string, weight int) bool { return weight == 0 })
	if c.Mode == "temporary" {
		if c.Hours < 1 || c.Hours > MaxBalanceHours {
			return problem(400, "temporary balance duration must be 1–%d whole hours", MaxBalanceHours)
		}
		b.Temporary = &TemporaryBalance{Weights: weights, ExpiresAt: now.Add(time.Duration(c.Hours) * time.Hour)}
		return nil
	}
	if c.Hours != 0 {
		return problem(400, "fixed balance takes no duration")
	}
	b.Fixed = weights
	return nil
}

func validateWeights(d BalanceDefaults, weights map[string]int) error {
	positive := false
	for _, name := range slices.Sorted(maps.Keys(weights)) {
		if _, ok := d.Backends[name]; !ok {
			return problem(400, "unknown backend %q", name)
		}
		if weights[name] < 0 {
			return problem(400, "weight for %q must be nonnegative", name)
		}
		positive = positive || weights[name] > 0
	}
	if !positive {
		return problem(400, "at least one backend needs a positive weight")
	}
	return nil
}

func balanceField(r Request) error {
	if r.Balance != nil && r.Op != "balance-change" {
		return problem(400, "only balance-change takes a balance change")
	}
	return nil
}
