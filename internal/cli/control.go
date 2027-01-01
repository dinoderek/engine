package cli

import (
	"fmt"
	"slices"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/controlcmd"
)

func controlEnv(e Env) controlcmd.Env {
	var server *controlcmd.ServerDeps
	if e.SSH != nil || e.Sleep != nil || e.ServerTmux != nil {
		d := controlcmd.RealServerDeps()
		if e.SSH != nil {
			d.Exec = e.SSH
		}
		if e.ServerTmux != nil {
			d.Tmux = e.ServerTmux
		}
		if e.Sleep != nil {
			d.Sleep = e.Sleep
		}
		server = &d
	}
	return controlcmd.Env{In: e.In, Out: e.Out, Err: e.Err, Home: e.Home, Getenv: e.Getenv, Server: server, Harnesses: adapters(e), Attach: func(args []string) error {
		code, err := e.Stream(nil, Streams{In: e.In, Out: e.Out, Err: e.Err}, args[0], args[1:]...)
		if err != nil {
			return err
		}
		if code != 0 {
			return fmt.Errorf("attach exited %d", code)
		}
		return nil
	}}
}

// removedUsage is what a form that named a GitHub issue, a task by its repo,
// or a task another way than its server ID gets: the server form.
var removedUsage = map[string]string{
	"run":    "usage: engine run <plan-id> [--after <plan-or-task-id>,…]  (p<n>)\n",
	"ps":     "usage: engine ps [--json]  (lists server tasks)\n",
	"attach": "usage: engine attach <task, initiative or session>  (t<n>, n<n> or s<n>)\n",
	"tell":   "usage: engine tell <task-id> <text...|->  (t<n>)\n",
	"lint":   "usage: engine lint <plan-id>  (p<n>)\n",
}

// serverCommand reports whether args are a server command: one of the
// server's own verbs, run, tell, attach, lint or ps in their server form,
// which take the ID of a plan, a task, an initiative or a session (ps takes none), or a host command the server
// answers: host pause, resume, move, quiet or log, or any host command with --all.
func serverCommand(args []string) bool {
	if slices.Contains([]string{"unattended", "decisions", "decide", "overturn", "do", "drop", "reopen", "delete", "restore", "serve", "summary", "initiative", "init", "session", "follow-up", "repo", "plan", "task", "step", "updates", "inbox", "ask", "reply", "resolve", "answered", "merge-queue", "queue", "attempt", "recovery", "balance", "review", "timeline", "report", "export", "archive"}, args[0]) {
		return true
	}
	if args[0] == "host" {
		return len(args) > 1 && (slices.Contains([]string{"pause", "resume", "move", "log", "quiet"}, args[1]) || slices.Contains(args[1:], "--all"))
	}
	if args[0] == "ps" {
		return !slices.Contains(args[1:], "--github")
	}
	return len(args) > 1 && slices.Contains([]string{"run", "tell", "attach", "lint"}, args[0]) && (control.WorkID(args[1]) != "" || control.IsAssignment(args[1]))
}

// serverMergeRefusal tells a server executor how its PR merges instead.
const serverMergeRefusal = "a server session never merges: the coordinator merges on the task's host. " +
	"Run engine task merge-ready <task> --pr <url> --head <reviewed-sha> --method <squash|merge|rebase> --verdict APPROVED, then end your turn: the merge queue wakes you with its update"
