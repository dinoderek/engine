package controlcmd

import (
	"flag"
	"fmt"
	"strings"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/session"
)

// deliveryFlags reads --delivery, for plan create and repo or plan
// delivery, and repo gates' --focused, --full, --full-refresh and each --check, one check
// name verbatim: commas never split it. The function it returns, run after
// parsing, refuses each on any other command.
func deliveryFlags(fs *flag.FlagSet, r *control.Request) func() error {
	fs.StringVar(&r.Snapshot, "snapshot", "", "")
	var gates control.GateContract
	contract := false
	fs.StringVar(&r.Item.Delivery, "delivery", "", "")
	fs.Func("focused", "", func(v string) error { gates.Focused, contract = v, true; return nil })
	fs.Func("full", "", func(v string) error { gates.Full, contract = v, true; return nil })
	fs.BoolVar(&gates.FullRefresh, "full-refresh", false, "")
	fs.Func("check", "", func(v string) error { gates.Checks, contract = append(gates.Checks, v), true; return nil })
	return func() error {
		fs.Visit(func(f *flag.Flag) { contract = contract || f.Name == "full-refresh" })
		takesMode := r.Op == "delivery" || r.Op == "create" && r.Item.Kind == "plan"
		switch {
		case r.Snapshot != "" && (r.Op != "delivery" || r.Item.Kind != "plan"):
			return fmt.Errorf("--snapshot requires plan delivery")
		case r.Item.Delivery != "" && !takesMode:
			return fmt.Errorf("--delivery is only for plan create and repo or plan delivery")
		case r.Op == "delivery" && r.Item.Delivery == "":
			return fmt.Errorf("delivery requires --delivery task|plan")
		case contract && r.Op != "gates":
			return fmt.Errorf("--focused, --full, --full-refresh and --check are only for repo gates")
		case r.Op == "gates" && (gates.Focused == "" || gates.Full == ""):
			return fmt.Errorf("repo gates requires --focused and --full")
		case r.Op == "gates":
			r.Item.Gates = &gates
		}
		return nil
	}
}

// branchTip reads the configured remote without creating or syncing a clone.
func branchTip(home string, run session.RunFunc) func(control.Item, string) string {
	return func(repo control.Item, branch string) string {
		ref := "refs/heads/" + branch
		out, err := run(home, []string{"GIT_TERMINAL_PROMPT=0"}, "git", "ls-remote", "--refs", "--", repo.Remote, ref)
		hash, name, ok := strings.Cut(strings.TrimSpace(out), "\t")
		if err != nil || !ok || name != ref {
			return ""
		}
		return hash
	}
}
