package controlcmd

import (
	"flag"
	"fmt"
	"io"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

const quietUsage = "engine host quiet <host> [--for <duration> --why <text> | --end] [--json]"

// parseQuiet reads host quiet's arguments: with --for and --why it starts the
// hold or moves its end, with --end it ends it, and alone it shows it.
func parseQuiet(args []string) (control.Request, error) {
	r := control.Request{Op: control.OpHostQuietShow}
	fs := flag.NewFlagSet("engine host quiet", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	length := fs.Duration("for", 0, "")
	end := fs.Bool("end", false, "")
	fs.StringVar(&r.Body, "why", "", "")
	fs.StringVar(&r.Key, "request-key", "", "")
	fs.Bool("json", true, "")
	flags, position := splitFlags(args)
	if err := fs.Parse(flags); err != nil {
		return r, fmt.Errorf("%w; usage: %s", err, quietUsage)
	}
	given := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { given[f.Name] = true })
	starts := given["for"] || given["why"]
	switch {
	case len(position) != 1 || starts && (*end || !given["for"] || r.Body == ""):
		return r, fmt.Errorf("usage: %s", quietUsage)
	case starts && (*length < time.Second || *length > control.QuietLimit):
		return r, fmt.Errorf("--for takes a duration such as 90m, at most %d hours", int(control.QuietLimit/time.Hour))
	case starts:
		r.Op, r.QuietSeconds = control.OpHostQuiet, int(*length/time.Second)
	case *end:
		r.Op = control.OpHostQuietEnd
	}
	r.ID = position[0]
	if r.Key == "" {
		r.Key = control.Secret()
	}
	return r, nil
}
