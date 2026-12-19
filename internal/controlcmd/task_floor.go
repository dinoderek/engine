package controlcmd

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/dinoderek/engine/internal/control"
)

const floorUsage = "usage: engine timeline floor --repo <id> [--since <when>] [--json]\n" +
	"A <when> is a date (midnight UTC), an RFC 3339 time, or an age such as 30d or 12h. " +
	"--since is inclusive and defaults to 30d.\n"

func floorMain(args []string, e Env) int {
	const command = "engine timeline floor"
	r := control.Request{Op: "timeline-floor"}
	var since string
	var asJSON bool
	fs := flag.NewFlagSet(command, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&r.ID, "repo", "", "")
	fs.StringVar(&since, "since", "", "")
	fs.BoolVar(&asJSON, "json", false, "")
	if err := fs.Parse(args); errors.Is(err, flag.ErrHelp) {
		fmt.Fprint(e.Out, floorUsage)
		return 0
	} else if err != nil || fs.NArg() > 0 || strings.TrimSpace(r.ID) == "" {
		if err != nil {
			fmt.Fprintln(e.Err, command+":", err)
		}
		fmt.Fprint(e.Err, floorUsage)
		return 2
	}
	var err error
	if r.Since, err = periodTime("--since", since, e.Retry.now()); err != nil {
		fmt.Fprintln(e.Err, command+":", err)
		return 2
	}
	out, code := callServer(e, command, r)
	if code != 0 {
		return code
	}
	if err := printTaskFloor(e.Out, r.ID, out.TaskFloor, asJSON); err != nil {
		fmt.Fprintln(e.Err, command+":", err)
		return 1
	}
	return 0
}

func printTaskFloor(w io.Writer, repo string, floor *control.TaskFloor, asJSON bool) error {
	switch {
	case floor == nil:
		return fmt.Errorf("the server sent no task floor")
	case asJSON:
		return writeJSON(w, floor)
	case floor.Tasks == 0:
		_, err := fmt.Fprintf(w, "No finished tasks for %s in the selected period.\n", repo)
		return err
	default:
		_, err := fmt.Fprintf(w, "%s finished tasks: %d\nLower quartile: %d minutes\nMedian: %d minutes\n",
			repo, floor.Tasks, floor.LowerQuartileMinutes, floor.MedianMinutes)
		return err
	}
}
