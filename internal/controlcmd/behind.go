package controlcmd

import (
	"flag"
	"fmt"
	"io"

	"github.com/BurntSushi/toml"
	"github.com/dinoderek/engine/internal/control"
)

func parseBehind(args []string) (control.Request, error) {
	var r control.Request
	if len(args) < 2 {
		return r, fmt.Errorf("expected repository and strict or relaxed")
	}
	r.Op, r.ID, r.State = "repo-behind", args[0], args[1]
	fs := flag.NewFlagSet("behind", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&r.Key, "request-key", control.Secret(), "")
	fs.IntVar(&r.Version, "version", 0, "")
	file := fs.String("rule-file", "", "")
	if err := fs.Parse(args[2:]); err != nil {
		return r, err
	}
	if fs.NArg() != 0 || r.Version <= 0 || r.Key == "" {
		return r, fmt.Errorf("expected --version and a nonempty request key")
	}
	if r.State == "strict" && *file == "" {
		return r, nil
	}
	if r.State != "relaxed" {
		return r, fmt.Errorf("choose strict, or relaxed [--rule-file <toml>]")
	}
	var rule control.BehindRule
	r.Item.BehindRule = &rule
	if *file == "" {
		return r, nil // no exceptions
	}
	meta, err := toml.DecodeFile(*file, &rule)
	if err != nil {
		return r, err
	}
	if keys := meta.Undecoded(); len(keys) > 0 {
		return r, fmt.Errorf("unknown rule key %s", keys[0])
	}
	return r, nil
}
