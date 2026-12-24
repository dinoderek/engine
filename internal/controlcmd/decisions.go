package controlcmd

import (
	"flag"
	"fmt"
	"io"
	"strconv"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

func parseDecision(args []string) (control.Request, error) {
	r := control.Request{Op: args[0]}
	fs := flag.NewFlagSet(r.Op, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&r.Key, "request-key", control.Secret(), "")
	flags, pos := splitFlags(args[1:])
	switch {
	case r.Op == "unattended" && len(pos) == 1:
		r.Op, r.ID = "unattended-show", pos[0]
	case r.Op == "unattended" && len(pos) == 2:
		r.ID, r.Setting = pos[0], &control.Setting{Mode: pos[1]}
		fs.StringVar(&r.Setting.Wait, "wait", "", "")
		fs.StringVar(&r.Setting.Decider, "decider", "", "")
	case r.Op == "decisions" && len(pos) == 0:
		fs.StringVar(&r.Item.Repo, "repo", "", "")
		fs.Func("since", "", func(v string) error {
			d, err := time.Parse(time.RFC3339, v)
			r.Since = d
			return err
		})
	case (r.Op == "overturn" || r.Op == "decide") && len(pos) == 2:
		id, err := strconv.Atoi(pos[0])
		if err != nil || id < 1 {
			return r, fmt.Errorf("expected update number")
		}
		r.ReplyTo, r.Body = id, pos[1]
		if r.Op == "decide" {
			fs.StringVar(&r.DecisionWhy, "why", "", "")
			fs.StringVar(&r.Undo, "undo", "", "")
		}
	default:
		return r, fmt.Errorf("invalid %s arguments", r.Op)
	}
	return r, fs.Parse(flags)
}
