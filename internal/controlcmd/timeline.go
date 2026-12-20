package controlcmd

import (
	"encoding/json"
	"fmt"
	"slices"

	"github.com/dinoderek/engine/internal/control"
)

const (
	timelineUsage = "usage: engine timeline <task-id> [--json]\n" +
		"       engine timeline floor --repo <id> [--since <when>] [--json]\n"
	exportUsage = "usage: engine export reviews|timeline " + filterUsage + "\n" +
		"Writes JSON Lines: one review round, or one timeline event, per line. " + periodUsage
)

// timelineMain is `engine timeline`: a task's phases and events, as text
// or, with --json, the timeline read's.
func timelineMain(args []string, e Env) int {
	if len(args) > 0 && args[0] == "floor" {
		return floorMain(args[1:], e)
	}
	asJSON := slices.Contains(args, "--json")
	rest := slices.DeleteFunc(slices.Clone(args), func(a string) bool { return a == "--json" })
	if len(rest) != 1 || rest[0] == "" || rest[0][0] == '-' {
		fmt.Fprint(e.Err, timelineUsage)
		return 2
	}
	out, code := callServer(e, "engine timeline", control.Request{Op: "timeline", ID: rest[0]})
	if code != 0 {
		return code
	}
	var err error
	switch {
	case out.Timeline == nil:
		err = fmt.Errorf("the server sent no timeline")
	case asJSON:
		err = writeJSON(e.Out, out.Timeline)
	default:
		err = renderTimeline(e.Out, *out.Timeline)
	}
	if err != nil {
		fmt.Fprintln(e.Err, "engine timeline:", err)
		return 1
	}
	return 0
}

// exportOps are the export ops of `engine export`'s kinds.
var exportOps = map[string]string{"reviews": "review-export", "timeline": "timeline-export"}

// exportMain is `engine export`: every selected task's review rounds or
// timeline events, as JSON Lines, read page by page.
func exportMain(args []string, e Env) int {
	var r control.Request
	err := fmt.Errorf("export reviews or timeline")
	if len(args) > 0 && exportOps[args[0]] != "" {
		r.Op = exportOps[args[0]]
		err = parseFilter(&r, args[1:], e)
	}
	if err != nil {
		fmt.Fprintf(e.Err, "engine export: %v\n%s", err, exportUsage)
		return 2
	}
	enc := json.NewEncoder(e.Out)
	for {
		out, code := callServer(e, "engine export", r)
		if code != 0 {
			return code
		}
		if out.Export == nil {
			fmt.Fprintln(e.Err, "engine export: the server sent no export page")
			return 1
		}
		if err = writeLines(enc, out.Export); err != nil {
			fmt.Fprintln(e.Err, "engine export:", err)
			return 1
		}
		if out.Export.Next == "" {
			return 0
		}
		r.After = control.Number(out.Export.Next)
	}
}

// writeLines writes each record of a page as one line.
func writeLines(enc *json.Encoder, page *control.ExportPage) error {
	for _, r := range page.Reviews {
		if err := enc.Encode(r); err != nil {
			return err
		}
	}
	for _, ev := range page.Events {
		if err := enc.Encode(ev); err != nil {
			return err
		}
	}
	return nil
}
