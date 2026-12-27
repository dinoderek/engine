package upgrade

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/dinoderek/engine/internal/harness"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/setup"
)

// backupDir is where the server's backups go, as the host's shell writes it;
// the report shows it under ~.
const serverDir = "$HOME/.local/share/engine/server"
const backupDir = serverDir + "/backups"

// backupStep writes a backup with the engine the unit runs, before the
// staged one replaces it: a newer engine migrates the database when it
// opens it.
func (f *fleet) backupStep() harness.SetupCommand {
	copy := fmt.Sprintf(`"$HOME/%s" serve --backup "%s/%s.db"`, newBinary, backupDir, f.stamp)
	if !f.local(f.server) {
		copy = remoteCopy(copy, f.backupLimit)
	}
	line := fmt.Sprintf(`mkdir -p "%s" && %s`, backupDir, copy)
	return harness.SetupCommand{Operation: "the backup", Line: line, Limit: f.backupLimit}
}

// runOn runs line on h, and records an open item, closed by running it
// again, when it fails.
func (f *fleet) runOn(h hosts.Host, op harness.SetupCommand, out io.Writer) bool {
	return f.runOnWithin(f.d.Context, h, op, out)
}

// runOnWithin is runOn under ctx.
func (f *fleet) runOnWithin(ctx context.Context, h hosts.Host, op harness.SetupCommand, out io.Writer) bool {
	return f.runCommand(ctx, f.shell(h), h.Name, op, out)
}

func (f *fleet) runCommand(ctx context.Context, sh setup.Shell, host string, op harness.SetupCommand, out io.Writer) bool {
	res, err := sh.Timed(ctx, f.timing(host), op.Operation).Run(op)
	switch {
	case err != nil:
		f.openf(out, sh.OnHost(op.Line, false), "%s failed: %v", op.Operation, err)
		return false
	case res.Code != 0:
		f.openf(out, sh.OnHost(op.Line, false), "%s failed: %s", op.Operation, res.Why())
		return false
	}
	return true
}

func serviceCommand(operation, line string) harness.SetupCommand {
	return harness.SetupCommand{Operation: operation, Line: line, Limit: 2 * time.Minute}
}

// stop reads what the upgrade changes and marks its start on the server,
// sets the maintenance mark, which keeps the watcher from starting the
// server, then stops the server's unit. From the stop on, the start runs on
// every exit.
func (f *fleet) stop(out io.Writer) bool {
	// Staging and the build cache can consume space since preflight.
	if err := f.checkBackupSpace(); err != nil {
		f.openf(out, "engine upgrade", "backup on %s: %v", f.server.Name, err)
		return false
	}
	f.readChanges(out)
	f.mark(out, false)
	f.marked = true
	if !f.runOn(f.server, serviceCommand("the maintenance mark", hosts.MarkMaintenanceLine()), out) {
		return false
	}
	f.stopped, f.down = true, f.d.Now()
	line, _ := f.server.ServerShellLine(hosts.ServerStop)
	return f.runOn(f.server, serviceCommand("the server's stop", line), out)
}

// backup writes the database's backup; without one the upgrade goes no
// further.
func (f *fleet) backup(out io.Writer) bool {
	op := f.backupStep()
	sh := f.shellWith(f.server, f.backupExec(op.Limit))
	started := f.d.Now()
	if !f.runCommand(f.d.Context, sh, f.server.Name, op, out) {
		return false
	}
	f.backupElapsed = f.d.Now().Sub(started)
	f.backedUp = true
	return true
}

// start starts the server's unit, once and only after a stop was tried, and
// waits until the server answers. A start that fails, or a server that does
// not answer, is open with the command that reads its log. Either way it
// then clears the maintenance mark, so the watcher may act again.
func (f *fleet) start(out io.Writer) bool {
	if !f.stopped || f.started {
		return true
	}
	f.started = true
	ctx := context.WithoutCancel(f.d.Context)
	defer f.clearMaintenance(ctx, out)
	sh := f.shell(f.server)
	journal := sh.OnHost("journalctl --user -u "+hosts.ShellWord(f.server.Services.Server), false)
	line, _ := f.server.ServerShellLine(hosts.ServerStart)
	res, err := sh.Timed(ctx, f.timing(f.server.Name), "start server unit").Sh(line, "")
	switch {
	case err != nil:
		f.openf(out, journal, "the server did not start: %v; read its log", err)
	case res.Code != 0:
		f.openf(out, journal, "the server did not start: %s; read its log", res.Why())
	case !f.answers(ctx):
		f.openf(out, journal, "the server started but did not answer within %s; read its log", answerTries*answerPause)
	default:
		f.answered, f.up = true, f.d.Now()
	}
	return true
}

func (f *fleet) clearMaintenance(ctx context.Context, out io.Writer) {
	sh := f.shell(f.server).Timed(ctx, f.timing(f.server.Name), "clear maintenance mark")
	line := hosts.ClearMaintenanceLine()
	res, err := sh.Sh(line, "")
	if err != nil || res.Code != 0 {
		f.openf(out, sh.OnHost(line, false), "clearing the maintenance mark failed: %s", whyOf(res, err))
	}
}

// answers includes every API call and the pause between tries in one budget.
func (f *fleet) answers(parent context.Context) bool {
	finish := f.timing(f.server.Name).Begin("await control server", "")
	ctx, cancel := context.WithTimeout(parent, answerTries*answerPause)
	defer cancel()
	for i := 0; i < answerTries && ctx.Err() == nil; i++ {
		probe, stop := context.WithTimeout(ctx, 3*time.Second)
		err := f.d.Answers(probe)
		stop()
		if err == nil && ctx.Err() == nil {
			finish("ok", nil)
			return true
		}
		if i+1 < answerTries && ctx.Err() == nil {
			if f.d.Sleep != nil {
				f.d.Sleep(answerPause)
			} else {
				pauseForAnswer(ctx)
			}
		}
	}
	finish("", context.DeadlineExceeded)
	return false
}

func pauseForAnswer(ctx context.Context) {
	timer := time.NewTimer(answerPause)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-ctx.Done():
	}
}

// restartUI restarts the dashboard's unit, after setup replaced the binary
// it runs; restart also starts a unit that was stopped. A failure stays
// open and the other hosts are still set up.
func (f *fleet) restartUI(out io.Writer) bool {
	line, _ := f.server.UIShellLine(hosts.ServerRestart)
	f.uiRestarted = f.runOn(f.server, serviceCommand("the dashboard's restart", line), out)
	return true
}

// uiState is how the run left the dashboard.
func (f *fleet) uiState() string {
	ui := f.server.Services.UI
	switch {
	case ui == "":
		return "engine ui is not restarted: record its unit as ui in [host." + f.server.Name + ".services], or restart it by hand where it runs"
	case f.uiRestarted:
		return "engine ui: " + ui + " on " + f.server.Name + " restarted"
	}
	return "engine ui: " + ui + " on " + f.server.Name + " was not restarted"
}
