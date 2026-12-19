package controlcmd

import (
	"flag"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

// filterUsage and periodUsage describe the selection review metrics and
// exports share.
const (
	filterUsage = "[--repo <id>] [--plan <id>] [--task <id>] [--model <id>] [--since <when>] [--until <when>]"
	periodUsage = "A <when> is a date (2026-12-01, midnight UTC), an RFC 3339 time, or an age such as 30d or 12h; " +
		"--since is inclusive, --until exclusive, and the default is every record.\n"
)

// parseFilter reads the selection flags into r's filter. The command takes
// no positional argument.
func parseFilter(r *control.Request, args []string, e Env) error {
	var f control.ReviewFilter
	var since, until string
	fs := flag.NewFlagSet("engine filter", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&f.Repo, "repo", "", "")
	fs.StringVar(&f.Plan, "plan", "", "")
	fs.StringVar(&f.Task, "task", "", "")
	fs.StringVar(&f.Model, "model", "", "")
	fs.StringVar(&since, "since", "", "")
	fs.StringVar(&until, "until", "", "")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected arguments: %s", strings.Join(fs.Args(), " "))
	}
	now := e.Retry.now()
	var err error
	if f.Since, err = periodTime("--since", since, now); err != nil {
		return err
	}
	if f.Until, err = periodTime("--until", until, now); err != nil {
		return err
	}
	if !f.Since.IsZero() && !f.Until.IsZero() && !f.Since.Before(f.Until) {
		return fmt.Errorf("--since must be before --until")
	}
	r.Filter = &f
	return nil
}

// periodTime is a --since or --until value as a time: a date, an RFC 3339
// time, or an age before now in days (30d) or hours and minutes (12h, 90m).
// Empty is no bound.
func periodTime(flagName, v string, now time.Time) (time.Time, error) {
	if v == "" {
		return time.Time{}, nil
	}
	if t, err := time.Parse(time.DateOnly, v); err == nil {
		return t, nil
	}
	if t, err := time.Parse(time.RFC3339, v); err == nil {
		return t.UTC(), nil
	}
	if days, ok := strings.CutSuffix(v, "d"); ok {
		if n, err := strconv.Atoi(days); err == nil && n > 0 {
			return now.UTC().AddDate(0, 0, -n), nil
		}
	}
	if d, err := time.ParseDuration(v); err == nil && d > 0 {
		return now.UTC().Add(-d), nil
	}
	return time.Time{}, fmt.Errorf("%s takes a date, an RFC 3339 time or an age such as 30d, not %q", flagName, v)
}
