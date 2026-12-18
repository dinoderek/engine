package controlcmd

import (
	"flag"
	"fmt"

	"github.com/dinoderek/engine/internal/control"
)

// deliveryFlags reads --delivery, for plan create and repo or plan
// delivery, and repo gates' --focused, --full and each --check, one check
// name verbatim: commas never split it. The function it returns, run after
// parsing, refuses each on any other command.
func deliveryFlags(fs *flag.FlagSet, r *control.Request) func() error {
	fs.StringVar(&r.Snapshot, "snapshot", "", "")
	var gates control.GateContract
	contract := false
	fs.StringVar(&r.Item.Delivery, "delivery", "", "")
	fs.Func("focused", "", func(v string) error { gates.Focused, contract = v, true; return nil })
	fs.Func("full", "", func(v string) error { gates.Full, contract = v, true; return nil })
	fs.Func("check", "", func(v string) error { gates.Checks, contract = append(gates.Checks, v), true; return nil })
	return func() error {
		takesMode := r.Op == "delivery" || r.Op == "create" && r.Item.Kind == "plan"
		switch {
		case r.Snapshot != "" && (r.Op != "delivery" || r.Item.Kind != "plan"):
			return fmt.Errorf("--snapshot requires plan delivery")
		case r.Item.Delivery != "" && !takesMode:
			return fmt.Errorf("--delivery is only for plan create and repo or plan delivery")
		case r.Op == "delivery" && r.Item.Delivery == "":
			return fmt.Errorf("delivery requires --delivery task|plan")
		case contract && r.Op != "gates":
			return fmt.Errorf("--focused, --full and --check are only for repo gates")
		case r.Op == "gates" && (gates.Focused == "" || gates.Full == ""):
			return fmt.Errorf("repo gates requires --focused and --full")
		case r.Op == "gates":
			r.Item.Gates = &gates
		}
		return nil
	}
}
