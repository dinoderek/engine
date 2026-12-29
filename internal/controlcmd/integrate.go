package controlcmd

import (
	"flag"
	"fmt"
	"strings"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

// integrateFlags reads a gate's evidence: --base, --tree, --scope, --form,
// --refresh-base, --evidence, --started, --ended and each --ran "<result> <command>", with
// --head and --verdict, which merge-ready shares, from merge. The function
// it returns, run after parsing, builds the request's evidence: always for
// task integrate, and when given for merge-ready (a plan's final request)
// and task final-release, which take no --form. It refuses each flag on any
// other command. It also reads --result, the line both requests take.
func integrateFlags(fs *flag.FlagSet, r *control.Request, merge *control.MergeRequest) func() error {
	var ev control.Evidence
	var started, ended string
	set := false
	text := func(dst *string) func(string) error {
		return func(v string) error { *dst, set = v, true; return nil }
	}
	fs.Func("base", "", text(&ev.Base))
	fs.Func("tree", "", text(&ev.Tree))
	fs.Func("scope", "", text(&ev.Scope))
	fs.Func("form", "", text(&ev.Form))
	fs.Func("refresh-base", "", text(&ev.RefreshBase))
	fs.Func("evidence", "", text(&ev.Text))
	fs.Func("started", "", text(&started))
	fs.Func("ended", "", text(&ended))
	fs.Func("ran", "", func(v string) error {
		result, command, _ := strings.Cut(strings.TrimSpace(v), " ")
		ev.Runs, set = append(ev.Runs, control.GateRun{Command: strings.TrimSpace(command), Result: result}), true
		return nil
	})
	fs.StringVar(&r.Result, "result", "", "")
	return func() error {
		switch {
		case r.Result != "" && r.Op != "integrate-request" && r.Op != "merge-request" && r.Op != control.OpTaskFinish:
			return fmt.Errorf("--result is only for task merge-ready, task integrate and task finish")
		case r.Op == "integrate-request":
		case !set:
			return nil
		case r.Op != "merge-request" && r.Op != "final-release":
			return fmt.Errorf("gate evidence flags are only for task integrate, merge-ready and final-release")
		case ev.Form != "" || ev.RefreshBase != "":
			return fmt.Errorf("--form and --refresh-base are only for task integrate")
		}
		var err error
		if ev.Started, err = gateTime("--started", started); err != nil {
			return err
		}
		if ev.Ended, err = gateTime("--ended", ended); err != nil {
			return err
		}
		ev.Head, ev.Verdict = merge.Head, merge.Verdict
		r.Evidence = &ev
		return nil
	}
}

// gateTime is an RFC 3339 time a gate started or ended.
func gateTime(flag, v string) (time.Time, error) {
	t, err := time.Parse(time.RFC3339, v)
	if err != nil {
		return t, fmt.Errorf("%s takes an RFC 3339 time, such as 2026-01-02T15:04:05Z", flag)
	}
	return t, nil
}
