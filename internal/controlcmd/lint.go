package controlcmd

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/controlrun"
	"github.com/dinoderek/engine/internal/lint"
)

func lintMain(args []string, e Env) int {
	if len(args) != 1 || !strings.HasPrefix(control.WorkID(args[0]), "p") {
		fmt.Fprintln(e.Err, "usage: engine lint <plan-id>")
		return 2
	}
	call, err := newCaller(e)
	if err != nil {
		fmt.Fprintf(e.Err, "engine lint: %v\n", err)
		return 2
	}
	client, err := makeClient(e)
	if err != nil {
		fmt.Fprintln(e.Err, "engine lint:", err)
		return 1
	}
	ctx := e.Context
	if ctx == nil {
		ctx = context.Background()
	}
	// A single read returns a consistent, credential-scoped snapshot, including
	// dependencies outside the plan. No approval or coordination is required.
	out, err := call(ctx, client, control.Request{Op: "plan-view", ID: args[0]})
	if err != nil {
		fmt.Fprintln(e.Err, "engine lint:", err)
		return 1
	}
	id := control.WorkID(args[0])
	at := slices.IndexFunc(out.Items, func(item control.Item) bool { return item.ID == id && item.Kind == "plan" })
	if at < 0 {
		fmt.Fprintln(e.Err, "engine lint: unknown or inaccessible plan", args[0])
		return 1
	}
	tasks := controlrun.TasksOf(out.Items, id)
	var outside []control.Item
	for _, it := range out.Items {
		if it.Kind != "repo" && it.ID != id && it.Plan != id {
			outside = append(outside, it)
		}
	}
	problems := lint.Plan(out.Items[at], tasks, outside)
	for _, p := range problems {
		fmt.Fprintln(e.Out, p)
	}
	if len(problems) > 0 {
		fmt.Fprintf(e.Out, "%s: %d problem(s)\n", args[0], len(problems))
		return 1
	}
	fmt.Fprintf(e.Out, "%s: the plan passes, %d tasks\n", args[0], len(tasks))
	return 0
}
