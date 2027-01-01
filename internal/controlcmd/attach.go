package controlcmd

import (
	"context"
	"fmt"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/remote"
)

func attachMain(args []string, e Env) int {
	if len(args) != 1 {
		fmt.Fprintln(e.Err, "usage: engine attach <task, initiative or session>")
		return 2
	}
	client, err := makeClient(e)
	if err == nil {
		err = attachTask(client, args[0], e)
	}
	if err != nil {
		fmt.Fprintln(e.Err, "engine attach:", err)
		return 1
	}
	return 0
}

func attachTask(client control.Client, id string, e Env) error {
	ctx := e.Context
	if ctx == nil {
		ctx = context.Background()
	}
	if control.IsAssignment(id) {
		return attachAssignment(ctx, client, id, e)
	}
	item, err := client.Call(ctx, control.Request{Op: "get", ID: id})
	if err != nil {
		return err
	}
	if item.Item.Kind == control.KindInitiative {
		out, err := client.Call(ctx, control.Request{Op: control.OpInitiative, ID: id})
		if err != nil {
			return err
		}
		k := keptOf(out)
		if k == nil || !k.Open || k.Window == "" {
			return fmt.Errorf("its session is not open: engine initiative session open %s", item.Item.ID)
		}
		return attachWindow(e, k.Host, k.Window)
	}
	attempts, err := client.Call(ctx, control.Request{Op: "attempts", ID: id})
	if err != nil {
		return err
	}
	for _, at := range attempts.Attempts {
		if at.ID != item.Item.Attempt {
			continue
		}
		if at.Window == "" || at.State == "ended" {
			return fmt.Errorf("execution has no active window")
		}
		return attachWindow(e, at.Host, at.Window)
	}
	return fmt.Errorf("task has no execution")
}

// attachWindow attaches the terminal to window on host, here or over ssh.
func attachWindow(e Env, host, window string) error {
	cfg, local, err := hosts.Open(hosts.ConfigDir(e.Home))
	if err != nil {
		return err
	}
	h, ok := cfg.Hosts[host]
	if !ok {
		return fmt.Errorf("execution host is not configured")
	}
	command := []string{"tmux", "attach", "-t", "=engine:" + window}
	if h.Name != local.Name {
		command = []string{"ssh", "-t", h.Address, remote.ShellJoin(command)}
	}
	if e.Attach == nil {
		return fmt.Errorf("interactive attach is unavailable")
	}
	return e.Attach(command)
}
