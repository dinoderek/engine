package controlcmd

import (
	"fmt"
	"strconv"

	"github.com/dinoderek/engine/internal/control"
)

// afterFlag reads --after: for run, the plans and tasks the plan waits on
// before it starts; for task wait, the task it waits on; for a read, the
// update sequence it starts after.
func afterFlag(r *control.Request, v string) error {
	if r.Op == "do" || r.Op == "run" || r.Op == "task-wait" {
		if r.Item.After = words(v); len(r.Item.After) == 0 {
			return fmt.Errorf("--after names no plan or task")
		}
		return nil
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return fmt.Errorf("--after takes an update sequence")
	}
	r.After = n
	return nil
}

func workArgs(r *control.Request, pos []string, bodyFile string) error {
	switch r.Op {
	case "do":
		if r.Item.Repo == "" || r.Item.Title == "" || bodyFile == "" {
			return fmt.Errorf("do requires --repo, --title and --body-file")
		}
	case "repo-short":
		if len(pos) != 2 || r.Version < 1 {
			return fmt.Errorf("repo short requires repository, name and --version")
		}
		r.Item.Short = pos[1]
		pos = pos[:1]
	case "task-cancel":
		if r.Version < 1 {
			return fmt.Errorf("task cancel requires --version")
		}
	}
	if (r.Op == "do" || r.Op == "create" && r.Item.Kind != "repo") && r.Item.Word == "" {
		return fmt.Errorf("--word is required")
	}
	return positionals(r, pos)
}
