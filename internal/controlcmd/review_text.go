package controlcmd

import (
	"cmp"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

// stamp is a time as the review and timeline text prints it.
func stamp(t time.Time) string { return t.UTC().Format(time.RFC3339) }

// short is a commit's first seven characters.
func short(sha string) string { return sha[:min(7, len(sha))] }

// renderReviews prints a task's rounds, in order, then its delivery audits.
func renderReviews(w io.Writer, rounds []control.ReviewRound, audits []control.ReviewAudit) error {
	var b strings.Builder
	if len(rounds) == 0 {
		b.WriteString("No review rounds.\n")
	}
	for _, r := range rounds {
		writeRound(&b, r)
	}
	if len(audits) == 0 {
		b.WriteString("No delivery audits.\n")
	} else {
		b.WriteString("Delivery audits\n")
	}
	for _, a := range audits {
		writeAudit(&b, a)
	}
	_, err := io.WriteString(w, b.String())
	return err
}

func writeRound(b *strings.Builder, r control.ReviewRound) {
	fmt.Fprintf(b, "Round %d %s (%s): %s\n", r.Round, r.ID, r.Reason, r.Verdict)
	fmt.Fprintf(b, "  reviewer  %s\n", strings.TrimSpace(strings.Join([]string{r.Harness, r.Model, r.Effort}, " ")))
	fmt.Fprintf(b, "  reviewed  %s..%s by %s\n", short(r.Base), short(r.Head), r.Attempt)
	fmt.Fprintf(b, "  time      %s to %s (%s)\n", stamp(r.Started), stamp(r.Finished), max(0, r.Finished.Sub(r.Started)).Round(time.Second))
	if r.FindingsState == control.FindingsUnparsed {
		fmt.Fprintf(b, "  findings  unparsed: %s\n", r.FindingsProblem)
	} else {
		fmt.Fprintf(b, "  findings  %d\n", len(r.Findings))
	}
	for _, f := range r.Findings {
		where := findingWhere(f.File, f.Line, f.Location)
		fmt.Fprintf(b, "    %s %s %s: %s\n      fix: %s\n", f.ID, f.Classification, where, f.Explanation, f.Fix)
		if d := f.Disposition; d != nil {
			fmt.Fprintf(b, "      %s%s%s\n", d.Disposition, prefixed(": ", d.Reason), prefixed(" (first raised as ", d.Earlier, ")"))
		}
	}
	if d := r.Disposition; d != nil && d.Attestation != nil {
		fmt.Fprintf(b, "  attested  %d commits\n", len(d.Attestation.Commits))
		for _, c := range d.Attestation.Commits {
			fmt.Fprintf(b, "    %s %s%s", short(c.SHA), c.Covers, prefixed(" ", c.Finding))
			if c.Round > 0 {
				fmt.Fprintf(b, " round %d", c.Round)
			}
			b.WriteString("\n")
		}
	}
	if r.Next != nil {
		fmt.Fprintf(b, "  next      round %d %s (%s)\n", r.Next.Round, r.Next.ID, r.Next.Reason)
	}
}

func writeAudit(b *strings.Builder, a control.ReviewAudit) {
	fmt.Fprintf(b, "  %s %s, validated %s", a.Outcome, stamp(a.At), short(a.ValidatedHead))
	if a.DeliveredHead != "" {
		fmt.Fprintf(b, ", delivered %s", short(a.DeliveredHead))
	}
	fmt.Fprintf(b, ": %s%s\n", a.Status, prefixed(" (", a.Failure, ")"))
	for _, c := range a.Commits {
		fmt.Fprintf(b, "    %s %s\n", short(c.SHA), cmp.Or(c.Covers, "uncovered"))
	}
}

// findingWhere is where a finding is: its file and line, or its location.
func findingWhere(file string, line int, location string) string {
	where := file
	if line > 0 {
		where += fmt.Sprintf(":%d", line)
	}
	return strings.TrimSpace(strings.Join(slices.DeleteFunc([]string{where, location}, func(s string) bool { return s == "" }), " "))
}

// prefixed is v between before and after, or nothing when v is empty.
func prefixed(before, v string, after ...string) string {
	if v == "" {
		return ""
	}
	return before + v + strings.Join(after, "")
}

// renderTimeline prints a task's phases, then its events.
func renderTimeline(w io.Writer, tl control.Timeline) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	if len(tl.Events) == 0 {
		fmt.Fprintln(tw, "No timeline events.")
	}
	if len(tl.Phases) > 0 {
		fmt.Fprintln(tw, "Phases")
	}
	for _, p := range tl.Phases {
		fmt.Fprintf(tw, "  %s\t%s\t%s\t%s%s\n", p.Phase, stamp(p.From), stamp(p.To), p.To.Sub(p.From).Round(time.Second), openMark(p.Open))
	}
	if len(tl.Events) > 0 {
		fmt.Fprintln(tw, "Events")
	}
	for _, e := range tl.Events {
		end := ""
		if !e.End.IsZero() {
			end = " to " + stamp(e.End)
		}
		fmt.Fprintf(tw, "  %s\t%s\t%s\t%s\t%s%s%s\n", stamp(e.At), e.Phase, e.Source, e.Kind, e.Detail, end, openMark(e.Open))
	}
	return tw.Flush()
}

func openMark(open bool) string {
	if open {
		return " (open)"
	}
	return ""
}

// renderMetrics prints review metrics, one per line.
func renderMetrics(w io.Writer, m control.ReviewMetrics) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintf(tw, "Selection\t%s\n", describeFilter(m.Filter))
	fmt.Fprintf(tw, "Tasks reviewed\t%d\n", m.Tasks)
	fmt.Fprintf(tw, "Rounds\t%d (%d with unparsed findings)\n", m.Rounds, m.UnparsedRounds)
	fmt.Fprintf(tw, "Rounds per task\t%s\n", stat(m.RoundsPerTask, func(v float64) string { return fmt.Sprintf("%.2f", v) }))
	fmt.Fprintf(tw, "First-round approval\t%s\n", share(m.FirstRoundApproved, m.Tasks))
	fmt.Fprintf(tw, "Approval within two rounds\t%s\n", share(m.ApprovedWithinTwo, m.Tasks))
	fmt.Fprintf(tw, "Tasks with 3+ rounds\t%d\n", m.ThreePlusRounds)
	fmt.Fprintf(tw, "Review time per task\t%s\n", stat(m.ReviewSeconds, seconds))
	fmt.Fprintf(tw, "First approval to delivery\t%s\n", stat(m.ApprovalToDeliverySeconds, seconds))
	fmt.Fprintf(tw, "Must-fix findings\t%d, %.2f per parsed round\n", m.MustFix, m.MustFixPerRound)
	fmt.Fprintf(tw, "Optional findings\t%d, %.2f per parsed round\n", m.Optional, m.OptionalPerRound)
	fmt.Fprintf(tw, "Findings first raised after round 1\t%d\n", m.LaterFindings)
	fmt.Fprintf(tw, "Optional findings by disposition\t%s\n", counts(m.OptionalDispositions))
	fmt.Fprintf(tw, "Reviews after approval\t%d%s\n", m.ReviewsAfterApproval, prefixed(" (", counts(m.AfterApprovalReasons), ")"))
	fmt.Fprintf(tw, "Review hard stops\t%d\n", m.Escalations)
	fmt.Fprintf(tw, "Declined or disputed, never escalated\t%d\n", m.Unescalated)
	a := m.Audits
	fmt.Fprintf(tw, "Delivered heads\tcovered %d, uncovered %d, no review %d, no approval %d, unsettled %d\n",
		a.Covered, a.Uncovered, a.NoReview, a.NoApproval, a.Unsettled)
	return tw.Flush()
}

// describeFilter is the selection a filter makes, in words.
func describeFilter(f control.ReviewFilter) string {
	var parts []string
	for _, p := range [][2]string{{"repo", f.Repo}, {"plan", f.Plan}, {"task", f.Task}, {"model", f.Model}} {
		parts = append(parts, prefixed(p[0]+" ", p[1]))
	}
	if !f.Since.IsZero() {
		parts = append(parts, "since "+stamp(f.Since))
	}
	if !f.Until.IsZero() {
		parts = append(parts, "until "+stamp(f.Until))
	}
	parts = slices.DeleteFunc(parts, func(s string) bool { return s == "" })
	if len(parts) == 0 {
		return "every record"
	}
	return strings.Join(parts, ", ")
}

// stat is a Stat's mean and median over its tasks, each formatted by f.
func stat(s control.Stat, f func(float64) string) string {
	if s.N == 0 {
		return "none"
	}
	return fmt.Sprintf("mean %s, median %s over %d tasks (total %s)", f(s.Mean), f(s.Median), s.N, f(s.Total))
}

func seconds(v float64) string {
	return time.Duration(v * float64(time.Second)).Round(time.Second).String()
}

// share is n of all, with its percentage.
func share(n, all int) string {
	if all == 0 {
		return "none"
	}
	return fmt.Sprintf("%d of %d (%.0f%%)", n, all, 100*float64(n)/float64(all))
}

// counts is a count per name, by name.
func counts(m map[string]int) string {
	var parts []string
	for _, k := range slices.Sorted(maps.Keys(m)) {
		parts = append(parts, fmt.Sprintf("%s %d", k, m[k]))
	}
	return strings.Join(parts, ", ")
}
