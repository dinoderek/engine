package upgrade

import (
	"fmt"
	"io"
	"strings"

	"github.com/dinoderek/engine/internal/hosts"
)

// action is one numbered step of the run, as --dry-run prints it.
type action struct {
	// where is the host it runs on, "here" for the caller; show is what it
	// runs.
	where, show string
	// The backup's deadline can change when space is rechecked.
	command func() string
	// always is set on the server's start, which runs after a failure or an
	// interrupt too; afterSwap on the hold, which runs after them too once
	// the server host's activation was tried, so the new engine never starts
	// unheld.
	always, afterSwap bool
	// do takes the step; false stops every later step but the start.
	do func(out io.Writer) bool
}

func (a action) description() string {
	if a.command != nil {
		return a.command()
	}
	return a.show
}

// plan lists the run's steps, in order: the staging, which changes no
// installed engine; the outage, which is the stop, the backup with the
// engine the server ran, the staged engine's activation, the dispatch hold
// and the start; then, with the server answering, the dashboard, the
// caller's engine and plugins and every host's setup, and last the old
// backups' removal.
func (f *fleet) plan() []action {
	f.stamp = f.d.Now().UTC().Format(stampLayout)
	f.run = f.stamp + "-" + short(f.commit)
	stop, _ := f.server.ServerShellLine(hosts.ServerStop)
	start, _ := f.server.ServerShellLine(hosts.ServerStart)
	on := f.where(f.server)
	acts := f.stageActions()
	acts = append(acts,
		action{where: on, show: "mark maintenance, then " + stop, do: f.stop},
		action{where: on, command: func() string { return f.backupStep().Line }, do: f.backup},
		f.activateAction(f.server),
		action{where: on, show: f.holdCommand(), afterSwap: true, do: f.hold},
		action{where: on, show: start + ", then wait until the server answers and clear the mark", always: true, do: f.start})
	if ui, err := f.server.UIShellLine(hosts.ServerRestart); err == nil {
		acts = append(acts, action{where: on, show: ui, do: f.restartUI})
	}
	if !f.local(f.server) {
		acts = append(acts, f.activateAction(f.caller))
	}
	acts = append(acts, f.pluginActions()...)
	acts = append(acts, f.setupAction(f.server))
	for _, h := range f.rest() {
		if !f.local(h) {
			acts = append(acts, f.stagedActivation(h))
		}
		acts = append(acts, f.setupAction(h))
	}
	return append(acts, f.pruneAction())
}

// execute takes the steps in order. After a failed step, or an interrupt,
// only the hold, once the server host's activation was tried, and the
// server's start still run; the start runs on any exit once the stop was
// tried.
func (f *fleet) execute(out io.Writer) {
	defer func() {
		if f.stopped && !f.started {
			f.start(out)
		}
	}()
	fmt.Fprintf(out, "engine upgrade: to %s, the head of main\n", f.shortTarget())
	halted := false
	for i, a := range f.actions {
		if !halted && f.interrupted() {
			halted = true
			f.openf(out, "engine upgrade", "the upgrade was interrupted before step %d", i+1)
		}
		if halted && !f.dueAfterHalt(a) {
			continue
		}
		fmt.Fprintf(out, "%d. %s: %s\n", i+1, a.where, a.description())
		if !a.do(out) {
			halted = true
		}
	}
}

// dueAfterHalt reports whether a still runs after a failure or an
// interrupt: the start once the stop was tried, the hold once the swap was.
func (f *fleet) dueAfterHalt(a action) bool {
	return a.always && f.stopped || a.afterSwap && f.swapTried
}

// printPlan is --dry-run's output: what the preflight found, and the steps.
func (f *fleet) printPlan(out io.Writer) {
	fmt.Fprintf(out, "engine upgrade --dry-run: nothing is changed\n")
	fmt.Fprintf(out, "target: %s, the head of main\n", f.shortTarget())
	fmt.Fprintf(out, "server: %s on %s, %s\n", f.server.Services.Server, f.server.Name, f.active)
	var now []string
	for _, h := range f.hosts {
		r := f.results[h.Name]
		if r.unreachable != "" {
			now = append(now, h.Name+" unreachable ("+r.unreachable+")")
			continue
		}
		now = append(now, h.Name+" "+r.before)
	}
	fmt.Fprintf(out, "engine now: %s\n", strings.Join(now, ", "))
	fmt.Fprintln(out, "the upgrade would take these steps, in order:")
	for i, a := range f.actions {
		fmt.Fprintf(out, "%d. %s: %s\n", i+1, a.where, a.description())
	}
	f.printPrune(out)
}

// openf records an item for the operator, and prints it under its step.
func (f *fleet) openf(out io.Writer, command, format string, args ...any) {
	item := openItem{detail: fmt.Sprintf(format, args...), command: command}
	f.opens = append(f.opens, item)
	fmt.Fprintf(out, "   OPEN: %s\n", item.detail)
}
