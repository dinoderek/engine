package controlcmd

import (
	"cmp"
	"flag"
	"fmt"
	"io"

	"github.com/dinoderek/engine/internal/control"
)

func parsePlanning(args []string) (control.Request, error) {
	var r control.Request
	if len(args) == 0 || args[0] != "open" && args[0] != "close" {
		return r, fmt.Errorf("plan session takes open <idea> or close [<plan>]")
	}
	fs := flag.NewFlagSet("plan session", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&r.Key, "request-key", "", "")
	flags, pos := splitFlags(args[1:])
	if err := fs.Parse(flags); err != nil {
		return r, err
	}
	if len(pos) > 1 || len(pos) == 0 && args[0] == "open" {
		return r, fmt.Errorf("open names one idea and close at most one plan")
	}
	if len(pos) == 1 {
		r.ID = pos[0]
	}
	r.Op = control.OpPlanningClose
	if args[0] == "open" {
		r.Op = control.OpPlanningOpen
	}
	r.Key = cmp.Or(r.Key, control.Secret())
	return r, nil
}
