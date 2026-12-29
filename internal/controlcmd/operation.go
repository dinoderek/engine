package controlcmd

import (
	"fmt"

	"github.com/dinoderek/engine/internal/control"
)

// taskOps are the operations only a task has: the CLI's name for each, and
// the request's.
var taskOps = map[string]string{"complete-external": "complete-external", "merge-ready": "merge-request", "merge-extend": "merge-extend", "merge-approve": "merge-approve", "cleaned": "cleaned",
	"integrate": "integrate-request", "checkpoint": "checkpoint", "final-wait": "final-wait", "final-turn": "final-turn", "final-extend": "final-extend", "final-release": "final-release"}

// lifecycleOps are the request ops of approve, cancel, stop, resume,
// move, delivery and gates, by what they act on.
var lifecycleOps = map[string]string{"task cancel": "task-cancel", "repo short": "repo-short", "plan preview": "conversion-preview", "plan approve": "approve", "plan cancel": "cancel", "plan stop": "stop", "plan finish": control.OpPlanFinish, "task finish": control.OpTaskFinish, "task stop": "task-stop", "task wait": "task-wait", "task resume": "task-resume", "task move": "task-move",
	"repo delivery": "delivery", "plan delivery": "delivery", "repo gates": "gates"}

func operation(args []string) (control.Request, []string, error) {
	r := control.Request{}
	head, rest := args[0], args[1:]
	switch head {
	case "repo", "plan", "task", "attempt":
		if len(rest) == 0 {
			return r, nil, fmt.Errorf("%s requires an operation", head)
		}
		op := rest[0]
		rest = rest[1:]
		if head == "attempt" {
			if op != "list" && op != "reconcile" {
				return r, nil, fmt.Errorf("attempt supports list or reconcile")
			}
			r.Op = "attempts"
			if op == "reconcile" {
				r.Op = "attempt-reconcile"
			}
			return r, rest, nil
		}
		r.Item.Kind = head
		switch op {
		case "add", "create":
			r.Op = "create"
		case "show":
			r.Op = "get"
		case "list":
			r.Op = "list"
			r.State = head
		case "complete-external", "merge-ready", "merge-extend", "merge-approve", "cleaned", "integrate", "checkpoint", "final-wait", "final-turn", "final-extend", "final-release":
			if head != "task" {
				return r, nil, fmt.Errorf("%s requires a task", op)
			}
			r.Op = taskOps[op]
		case "short", "preview", "approve", "cancel", "stop", "wait", "resume", "move", "delivery", "gates", "finish":
			if r.Op = lifecycleOps[head+" "+op]; r.Op == "" {
				return r, nil, fmt.Errorf("%s requires %s", op, map[string]string{"preview": "a plan", "approve": "a plan", "cancel": "a plan", "stop": "a plan or a task", "finish": "a plan or a task", "wait": "a task", "resume": "a task", "move": "a task",
					"delivery": "a repository or a plan", "gates": "a repository"}[op])
			}
		case "edit", "state":
			r.Op = op
		case control.KindOverride:
			if head == "repo" {
				return r, nil, fmt.Errorf("override requires a plan or a task")
			}
			r.Op = op
		default:
			return r, nil, fmt.Errorf("unknown %s operation %s", head, op)
		}
	case "host":
		r.Op, rest = "host-"+rest[0], rest[1:]
	case "do":
		r.Op, r.Item.Kind = "do", "task"
	case "tell":
		r.Op = "say"
	case "step":
		r.Op = control.KindStep
	case "ps":
		r.Op = "list"
		r.State = "task"
		r.Waiting = true
	case "run", "drop", "reopen", "delete", "restore", "updates", "ask", "inbox", "reply", "resolve", "answered", "merge-queue":
		r.Op = head
	default:
		return r, nil, fmt.Errorf("unknown server command %s", head)
	}
	return r, rest, nil
}
