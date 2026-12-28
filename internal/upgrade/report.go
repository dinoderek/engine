package upgrade

import (
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/dinoderek/engine/internal/hosts"
)

// report prints each host's engine before and after, its plugin, its setup
// and its dispatch hold; then the server's backup, the old ones removed,
// its outage, the command's length and what the fleet's readiness waits on,
// each apart; then every open item with its command, and reports whether
// there are none.
func (f *fleet) report(out io.Writer) bool {
	fmt.Fprintf(out, "\nengine upgrade: %s, the head of main\n", f.shortTarget())
	opens := append([]openItem(nil), f.opens...)
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "host\tbefore\tafter\tplugin\tsetup\tdispatch")
	for _, h := range f.hosts {
		r := f.results[h.Name]
		state, item := f.hostState(h, r)
		if item != nil {
			opens = append(opens, *item)
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", h.Name, r.before, dash(r.after), dash(r.plugin), state, f.dispatchState(r))
	}
	_ = tw.Flush()
	fmt.Fprintf(out, "server: %s on %s %s\n", f.server.Services.Server, f.server.Name, f.serverState())
	if f.backedUp {
		size, err := f.backupSize()
		if err != nil {
			fmt.Fprintf(out, "backup: %s, size unavailable (%v)\n", f.backupElapsed, err)
		} else {
			fmt.Fprintf(out, "backup: %s, %d KiB including archive\n", f.backupElapsed, size)
		}
	}
	f.pruned.report(out)
	f.intervals(out)
	if len(opens) == 0 {
		fmt.Fprintln(out, "every host is upgraded")
	} else {
		fmt.Fprintf(out, "%d open item(s); run each command, then rerun engine upgrade:\n", len(opens))
		for _, o := range opens {
			fmt.Fprintf(out, "  %s: %s\n", o.detail, o.command)
		}
	}
	fmt.Fprintln(out, f.uiState())
	return len(opens) == 0
}

// hostState is a host's setup column, and its open item.
func (f *fleet) hostState(h hosts.Host, r *hostResult) (string, *openItem) {
	name := h.Name
	switch {
	case r.unreachable != "":
		return "OPEN: unreachable", &openItem{name + " could not be reached (" + r.unreachable + ")", f.manualSetup(h)}
	case !r.ran:
		return "not run", &openItem{name + " was not set up: the upgrade stopped first", "engine upgrade"}
	case r.open != "":
		return "OPEN", &openItem{name + ": " + r.open, f.manualSetup(h)}
	}
	return "set up", nil
}

// serverState is how the run left the server.
func (f *fleet) serverState() string {
	switch {
	case !f.stopped:
		return "was not stopped"
	case f.answered && f.backedUp:
		return fmt.Sprintf("was backed up to ~/.local/share/engine/server/backups/%s.db, and started and answers", f.stamp)
	case f.answered:
		return "was not backed up; it started and answers"
	}
	return "is open: see below"
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// dispatchState is a host's dispatch column: whether its hold was lifted.
func (f *fleet) dispatchState(r *hostResult) string {
	switch {
	case !f.held:
		return "not held"
	case r.released:
		return "released"
	}
	return "held"
}

// intervals prints three measures apart: the server's outage, from its stop
// until it answered; the command, from its start to now; and the fleet's
// readiness, which is still pending when the command returns: the
// coordinator probes each active repo again on each released host, past
// any result the old engine cached.
func (f *fleet) intervals(out io.Writer) {
	switch {
	case !f.stopped:
		fmt.Fprintln(out, "server offline: not stopped")
	case f.answered:
		fmt.Fprintf(out, "server offline: %s, from its stop until it answered\n", f.up.Sub(f.down).Round(time.Second))
	default:
		fmt.Fprintf(out, "server offline: since its stop %s ago, not answering\n", f.d.Now().Sub(f.down).Round(time.Second))
	}
	fmt.Fprintf(out, "upgrade command: %s\n", f.d.Now().Sub(f.begun).Round(time.Second))
	var released, held []string
	for _, h := range f.hosts {
		if f.results[h.Name].released {
			released = append(released, h.Name)
		} else {
			held = append(held, h.Name)
		}
	}
	switch {
	case !f.held:
		fmt.Fprintln(out, "fleet readiness: not guarded; the coordinator places work on each host as its probes answer (engine host status)")
		return
	case len(released) > 0:
		fmt.Fprintf(out, "fleet readiness: pending; the coordinator probes each active repo on %s again, past the old engine's results, before it places work there (engine host status)\n", strings.Join(released, ", "))
	default:
		fmt.Fprintln(out, "fleet readiness: no host is released")
	}
	if len(held) > 0 {
		fmt.Fprintf(out, "held: %s take no new work until their setup passes (the open items)\n", strings.Join(held, ", "))
	}
}
