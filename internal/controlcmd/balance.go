package controlcmd

import (
	"flag"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hosts"
)

const balanceUsage = "usage: engine balance show | set <backend>=<weight>... [--for <hours>h] | clear | reset"

func balanceDefaults(home string) func() (control.BalanceDefaults, error) {
	return func() (control.BalanceDefaults, error) {
		cfg, _, err := hosts.Open(hosts.ConfigDir(home))
		if err != nil {
			return control.BalanceDefaults{}, err
		}
		backends := make(map[string]int, len(cfg.Harnesses))
		for name, harness := range cfg.Harnesses {
			backends[name] = harness.MaxSessions
		}
		return control.BalanceDefaults{Backends: backends, Ratio: cfg.HarnessRatio, Default: cfg.DefaultHarness}, nil
	}
}

func parseBalance(args []string) (control.Request, error) {
	if len(args) == 1 && args[0] == "show" {
		return control.Request{Op: "balance-show"}, nil
	}
	r := control.Request{Op: "balance-change", Balance: &control.BalanceChange{}}
	fs := flag.NewFlagSet("balance", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&r.Key, "request-key", "", "")
	fs.IntVar(&r.Version, "version", 0, "")
	var duration *string
	fs.Func("for", "", func(value string) error {
		duration = &value
		return nil
	})
	if len(args) == 0 {
		return r, fmt.Errorf("%s", balanceUsage)
	}
	flags, weights := splitFlags(args[1:])
	if err := fs.Parse(flags); err != nil {
		return r, err
	}
	switch args[0] {
	case "set":
		return r, setBalanceArgs(r.Balance, duration, weights)
	case "clear", "reset":
		r.Balance.Mode = args[0]
		if len(weights) == 0 && duration == nil {
			return r, nil
		}
	}
	return r, fmt.Errorf("%s", balanceUsage)
}

func setBalanceArgs(b *control.BalanceChange, duration *string, args []string) error {
	b.Mode = "fixed"
	if duration != nil {
		d, err := time.ParseDuration(*duration)
		if err != nil || d < time.Hour || d%time.Hour != 0 {
			return fmt.Errorf("--for takes a positive whole number of hours, such as 12h")
		}
		b.Mode, b.Hours = "temporary", int(d/time.Hour)
	}
	if len(args) == 0 {
		return fmt.Errorf("set needs at least one backend=weight")
	}
	b.Weights = make(map[string]int, len(args))
	for _, arg := range args {
		name, raw, ok := strings.Cut(arg, "=")
		weight, err := strconv.Atoi(raw)
		if !ok || name == "" || err != nil || weight < 0 {
			return fmt.Errorf("expected backend=nonnegative-weight, got %q", arg)
		}
		if _, exists := b.Weights[name]; exists {
			return fmt.Errorf("duplicate backend %q", name)
		}
		b.Weights[name] = weight
	}
	return nil
}
