package controlcmd

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

const recoveryUsage = "usage: engine recovery status [--json]\n"

// recoveryMain is `engine recovery status`: the recovery policy the running
// coordinator holds, and the active and recently closed incidents with their
// budgets, as text or, with --json, the op's reply. It reads the server and
// reaches no host.
func recoveryMain(args []string, e Env) int {
	asJSON := slices.Contains(args, "--json")
	rest := slices.DeleteFunc(slices.Clone(args), func(a string) bool { return a == "--json" })
	if len(rest) != 1 || rest[0] != "status" {
		fmt.Fprint(e.Err, recoveryUsage)
		return 2
	}
	call, err := newCaller(e)
	if err != nil {
		fmt.Fprintf(e.Err, "engine recovery status: %v\n", err)
		return 2
	}
	client, err := makeClient(e)
	if err != nil {
		fmt.Fprintln(e.Err, "engine recovery status:", err)
		return 1
	}
	ctx := e.Context
	if ctx == nil {
		ctx = context.Background()
	}
	out, err := call(ctx, client, control.Request{Op: "recovery-status"})
	if err == nil && out.Recovery == nil {
		err = fmt.Errorf("the server sent no recovery status")
	}
	if err == nil && asJSON {
		enc := json.NewEncoder(e.Out)
		enc.SetIndent("", "  ")
		err = enc.Encode(out.Recovery)
	} else if err == nil {
		err = renderRecovery(e.Out, *out.Recovery)
	}
	if err != nil {
		fmt.Fprintln(e.Err, "engine recovery status:", err)
		return 1
	}
	return 0
}

// renderRecovery prints the policy, then the active incidents, then the
// recently closed ones.
func renderRecovery(w io.Writer, s control.RecoveryStatus) error {
	if err := renderRecoveryPolicy(w, s.Policy); err != nil {
		return err
	}
	limits := map[string]int{}
	if s.Policy != nil {
		for _, l := range s.Policy.Limits {
			limits[l.Key] = l.Value
		}
	}
	budgets := map[[2]string]control.RecoveryBudget{}
	for _, b := range s.Budgets {
		budgets[[2]string{b.Class, b.Subject}] = b
	}
	t := incidentTable{limits: limits, budgets: budgets}
	if err := t.render(w, "Active incidents", "No active incidents.", s.Active, false); err != nil {
		return err
	}
	return t.render(w, fmt.Sprintf("Recently closed incidents (newest %d)", control.RecentIncidents), "No closed incidents.", s.Recent, true)
}

// renderRecoveryPolicy prints where the policy comes from, its global values
// and one row per class.
func renderRecoveryPolicy(w io.Writer, p *control.RecoveryPolicyStatus) error {
	if p == nil {
		_, err := fmt.Fprintln(w, "This server runs no coordinator, so it holds no recovery policy.")
		return err
	}
	fmt.Fprintf(w, "Recovery policy revision %s, mode %s\n", p.Revision, p.Mode)
	switch {
	case !p.Read:
		fmt.Fprintln(w, "No pass has read hosts.toml yet: legacy everywhere until a pass that coordinates work reads it.")
	case p.Error != "" && p.LastGood:
		fmt.Fprintf(w, "The [recovery] table is invalid since %s, so this is the last good policy: %s\n", p.ErrorSince.Format(time.RFC3339), oneLine(p.Error))
	case p.Error != "":
		fmt.Fprintf(w, "The [recovery] table is invalid since %s and no read was valid, so recovery is legacy everywhere: %s\n", p.ErrorSince.Format(time.RFC3339), oneLine(p.Error))
	}
	limits := make([]string, len(p.Limits))
	for i, l := range p.Limits {
		limits[i] = fmt.Sprintf("%s %d", l.Key, l.Value)
	}
	fmt.Fprintf(w, "%s\n\n", strings.Join(limits, ", "))
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "CLASS\tMODE\tACTIONS")
	for _, c := range p.Classes {
		fmt.Fprintf(tw, "%s\t%s\t%s\n", c.Class, c.Mode, strings.Join(c.Actions, ", "))
	}
	return tw.Flush()
}

// incidentTable renders incidents with the budgets they count against and
// the policy's limits on them.
type incidentTable struct {
	limits  map[string]int
	budgets map[[2]string]control.RecoveryBudget
}

func (t incidentTable) render(w io.Writer, title, none string, incidents []control.Incident, closed bool) error {
	if len(incidents) == 0 {
		_, err := fmt.Fprintf(w, "\n%s\n", none)
		return err
	}
	fmt.Fprintf(w, "\n%s\n", title)
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	header := "ID\tCLASS\tCAUSE\tTARGET\tSTATE\tOPENED\tROUNDS\tACTIONS\tBUDGET USED"
	if closed {
		header += "\tCLOSED"
	}
	fmt.Fprintln(tw, header)
	for _, inc := range incidents {
		row := fmt.Sprintf("%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s", inc.ID, inc.Class, oneLine(inc.Cause), incidentTarget(inc), inc.State,
			inc.Opened.UTC().Format(time.RFC3339), roundsText(inc.Rounds), actionsText(inc.Actions), t.budgetText(inc))
		if closed {
			row += "\t" + inc.Closed.UTC().Format(time.RFC3339) + " " + dash(oneLine(inc.Reason))
		}
		fmt.Fprintln(tw, row)
	}
	return tw.Flush()
}

// incidentTarget is the incident's item, with its generation, or its host.
func incidentTarget(inc control.Incident) string {
	target := inc.Target
	if target == "" {
		target = "host " + inc.Host
	}
	if inc.Generation != "" {
		target += " (" + inc.Generation + ")"
	}
	if inc.Parent != "" {
		target += " under " + inc.Parent
	}
	return target
}

// roundsText is the count of rounds and the last one's outcome, or that it
// runs.
func roundsText(rounds []control.RecoveryRound) string {
	if len(rounds) == 0 {
		return "0"
	}
	last := rounds[len(rounds)-1]
	outcome := "running"
	if !last.Ended.IsZero() {
		outcome = dash(oneLine(last.Outcome))
	}
	return fmt.Sprintf("%d, last %s", len(rounds), outcome)
}

// actionsText is each action with its status and, once settled, what was
// found.
func actionsText(actions []control.RecoveryAction) string {
	parts := make([]string, len(actions))
	for i, a := range actions {
		parts[i] = fmt.Sprintf("%s %s %s", a.Action, a.Target, a.Status)
		if a.Result != "" {
			parts[i] += ": " + oneLine(a.Result)
		}
	}
	return dash(strings.Join(parts, "; "))
}

// budgetText is the rounds and interventions spent on the incident's class
// and subject, against the policy's limits when it shows them. The keys are
// recovery.MaxDiagnoses and recovery.MaxInterventions, which this package
// may not import.
func (t incidentTable) budgetText(inc control.Incident) string {
	subject := inc.Target
	if subject == "" {
		subject = inc.Host
	}
	b := t.budgets[[2]string{inc.Class, subject}]
	return fmt.Sprintf("%s rounds, %s interventions", t.of(b.Rounds, "max_diagnoses"), t.of(b.Interventions, "max_interventions"))
}

func (t incidentTable) of(n int, key string) string {
	if limit, ok := t.limits[key]; ok {
		return fmt.Sprintf("%d of %d", n, limit)
	}
	return fmt.Sprint(n)
}
