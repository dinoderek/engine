package controlcmd

import (
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

func statusMain(args []string, e Env) int {
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		fmt.Fprint(e.Out, reportUsage)
		return 0
	}
	if len(args) != 0 && !slices.Equal(args, []string{"--json"}) {
		fmt.Fprint(e.Err, reportUsage)
		return 2
	}
	out, code := callServer(e, "engine report status", control.Request{Op: control.OpStatus})
	if code != 0 {
		return code
	}
	if err := printStatus(e.Out, out.Status, len(args) > 0); err != nil {
		fmt.Fprintln(e.Err, "engine report status:", err)
		return 1
	}
	return 0
}

func printStatus(w io.Writer, r *control.StatusReport, json bool) error {
	if r == nil {
		return fmt.Errorf("the server sent no status")
	}
	if json {
		return writeJSON(w, r)
	}
	_, err := io.WriteString(w, statusText(*r, time.Local))
	return err
}

func statusText(r control.StatusReport, zone *time.Location) string {
	var b strings.Builder
	line := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }
	line("Engine · %s", r.At.In(zone).Format("15:04"))
	sessions := "sessions"
	if r.Sessions == 1 {
		sessions = "session"
	}
	capacity := ""
	if len(r.Next) > 0 {
		slots := "slots"
		if r.Next[0].Usable == 1 {
			slots = "slot"
		}
		capacity = fmt.Sprintf(" · %d %s the next task can use", r.Next[0].Usable, slots)
	}
	waiting := ""
	if len(r.Waiting) > 0 {
		waiting = fmt.Sprintf(" · %d waiting for you", len(r.Waiting))
	}
	line("%d %s running%s · %d stuck%s", r.Sessions, sessions, capacity, len(r.Stuck), waiting)
	for _, st := range r.Stuck {
		line("  %s  %s  %s (%s)  %s", st.Name, st.Title, st.Text, lasted(r.At.Sub(st.Since)), st.Next)
	}
	if len(r.Waiting) > 0 {
		line("\nWAITING FOR YOU")
	}
	for _, w := range r.Waiting {
		line("%s  %s (%s)  %s", roundTarget(w), summaryText(w.Text), lasted(r.At.Sub(w.Since)), w.Next)
	}
	line("\nSLOTS")
	if r.HostsAt.IsZero() {
		line("Hosts not read yet")
	} else {
		line("Hosts read %s", r.HostsAt.In(zone).Format("02 Jan 15:04:05"))
	}
	for _, h := range r.Hosts {
		line("%s", statusHost(h))
	}
	line("\nRUNNING")
	if len(r.Running) == 0 {
		line("None")
	}
	for _, g := range control.GroupPlans(r.Running, control.SummaryPlan.InInitiative) {
		rows := ""
		for _, p := range g.Plans {
			rows += statusPlan(p, r.At)
		}
		if g.Initiative != nil {
			rows = initiativeHeading(g.Initiative) + "\n" + indented(rows)
		}
		b.WriteString(rows)
	}
	line("\nNEXT")
	if len(r.Next) == 0 {
		line("None")
	}
	for i, n := range r.Next {
		line("%d. %s  %s  %s", i+1, n.ID, n.Title, n.Reason)
	}
	if r.More > 0 {
		line("and %d more", r.More)
	}
	return b.String()
}

func statusPlan(p control.SummaryPlan, at time.Time) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s  %d of %d  %s\n", p.Name, p.Done, p.Total, p.Title)
	if p.Integrated > 0 {
		fmt.Fprintf(&b, "  %d on plan branch only\n", p.Integrated)
	}
	for _, s := range p.Sessions {
		step := "No step"
		if s.Step != nil {
			step = s.Step.Summary + " (" + lasted(at.Sub(s.Step.At)) + " ago)"
		}
		fmt.Fprintf(&b, "  %s  %s  %s  %s  %s · %s  %s\n", s.ID, s.Host, s.Harness, lasted(at.Sub(s.Started)), s.State, s.Observed, step)
	}
	return b.String()
}

func acceptsWork(h control.StatusHost) bool {
	return h.FreeSlots > 0 && !h.Paused && h.Upgrade == nil && h.Quiet == nil && h.Unready == "" && !h.Broken
}

func statusHost(h control.StatusHost) string {
	parts := []string{h.Name}
	if h.Paused {
		parts = append(parts, "paused")
	}
	if h.PauseSubscriptionsOnly {
		parts = append(parts, "subscriptions only")
	}
	if h.Upgrade != nil {
		parts = append(parts, "upgrade hold")
	}
	if h.Quiet != nil {
		parts = append(parts, h.Quiet.Text())
	}
	if h.Unreachable != "" {
		return strings.Join(append(parts, "unreachable: "+oneLine(h.Unreachable)), "  ")
	}
	parts = append(parts, fmt.Sprintf("%d of %d busy, %d free  heavy %d of %d busy, %d free", h.Slots-h.FreeSlots, h.Slots, h.FreeSlots, h.HeavyBusy, h.HeavySlots, h.FreeHeavySlots))
	for _, name := range slices.Sorted(maps.Keys(h.Unlaunchable)) {
		parts = append(parts, "cannot launch "+name+": "+oneLine(h.Unlaunchable[name]))
	}
	if acceptsWork(h) {
		if h.FreeHeavySlots == 0 {
			parts = append(parts, "light work only")
		} else {
			parts = append(parts, "light or heavy work")
		}
	}
	if h.RunsError != "" {
		parts = append(parts, "runs unavailable: "+oneLine(h.RunsError))
	}
	if ready := readinessText(h.HostRow); ready != "ready" {
		parts = append(parts, ready)
	}
	if len(h.Limited) > 0 {
		parts = append(parts, "limited: "+strings.Join(h.Limited, ", "))
	}
	if h.Idle != nil && h.Idle.Detail != "" {
		parts = append(parts, h.Idle.Detail)
	}
	for _, k := range slices.Sorted(maps.Keys(h.Sessions)) {
		parts = append(parts, fmt.Sprintf("%s × %d", k, h.Sessions[k]))
	}
	if len(h.Quota) > 0 {
		parts = append(parts, "Quota "+quotaText(h.HostRow))
	}
	return strings.Join(parts, "  ")
}
