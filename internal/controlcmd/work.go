package controlcmd

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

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
	case control.OpPlanFinish:
		if l := r.Item.Initiative; r.Item.PR == "" || l == nil || l.Result == "" || l.Lesson == "" {
			return fmt.Errorf("plan finish requires --pr, --result and --lesson")
		}
	case control.OpTaskFinish:
		if r.Result == "" {
			return fmt.Errorf("task finish requires --result, one line on what came of it")
		}
	case control.KindOverride:
		if r.State == "" {
			return fmt.Errorf("override requires --state and --why")
		}
	case "drop", "reopen", "delete", "restore":
		return changedItems(r, pos)
	}
	if (r.Op == "do" || r.Op == "create" && r.Item.Kind != "repo") && r.Item.Word == "" {
		return fmt.Errorf("--word is required")
	}
	return positionals(r, pos)
}

// changedItems are the plans, tasks and initiatives one drop, reopen, delete or restore
// names. Commas may separate them too.
func changedItems(r *control.Request, pos []string) error {
	ids := words(strings.Join(pos, ","))
	switch {
	case len(ids) == 0 || slices.Contains(ids, ""):
		return fmt.Errorf("%s names one or more plans and tasks", r.Op)
	case len(ids) > 1 && r.Version != 0:
		return fmt.Errorf("--version goes with one plan or task")
	case len(ids) == 1:
		r.ID = ids[0]
	default:
		r.IDs = ids
	}
	return nil
}
