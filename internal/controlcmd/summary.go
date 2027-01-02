package controlcmd

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"unicode"

	"github.com/dinoderek/engine/internal/control"
)

// summaryText keeps titles and messages on one line and out of the
// terminal's control sequences.
func summaryText(text string) string {
	return strings.Join(strings.FieldsFunc(text, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	}), " ")
}

func printSummary(w io.Writer, s *control.WorkSummary, asJSON bool) error {
	if s == nil {
		return fmt.Errorf("server returned no summary")
	}
	if asJSON {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(s)
	}
	var b strings.Builder
	b.WriteString("1. Open questions and items needing attention\n")
	if s.Unseen > 0 {
		fmt.Fprintf(&b, "   %d unseen decisions (engine decisions)\n", s.Unseen)
	}
	for _, a := range s.Approved {
		fmt.Fprintf(&b, "   %s approved on your words in the session of %s, %s: “%s” (message %d)\n", summaryText(cmp.Or(a.Name, a.Plan)), cmp.Or(a.Source, a.Initiative), a.At.UTC().Format("02 Jan 15:04 UTC"), summaryText(a.Shown), a.Message)
	}
	if len(s.Attention) == 0 && s.Unseen == 0 && len(s.Approved) == 0 && len(s.Waiting) == 0 {
		b.WriteString("   None.\n")
	}
	for _, a := range s.Attention {
		prefix := "•"
		if a.Question != 0 {
			prefix = fmt.Sprintf("#%d", a.Question)
		}
		since := ""
		if a.Stuck != "" && !a.Since.IsZero() {
			since = fmt.Sprintf(" (%s since %s)", a.Stuck, a.Since.UTC().Format("02 Jan 15:04 UTC"))
		}
		fmt.Fprintf(&b, "   %s  %s — %s%s\n", prefix, summaryText(a.Target), summaryText(a.Reason), since)
		if len(a.Choices) > 0 {
			fmt.Fprintf(&b, "      %s\n", summaryText(strings.Join(a.Choices, " / ")))
		}
		if a.Recommend != "" {
			fmt.Fprintf(&b, "      Recommended — %s\n", summaryText(a.Recommend))
		}
		if a.Next != "" {
			fmt.Fprintf(&b, "      Next — %s\n", summaryText(a.Next))
		}
	}
	if len(s.Attention) > 0 && s.Attention[0].Question > 0 {
		b.WriteString("   For details run engine inbox --operator --after <number minus one>. Answer with engine resolve <number> <decision>.\n")
	}
	if len(s.Waiting) > 0 {
		b.WriteString("   Waiting for you\n")
	}
	for _, r := range s.Waiting {
		fmt.Fprintf(&b, "   •  %s — %s (since %s)\n      Next — %s\n", roundTarget(r), summaryText(r.Text), r.Since.UTC().Format("02 Jan 15:04 UTC"), r.Next)
	}
	b.WriteString("\n2. Running tasks and plans\n")
	printPlans(&b, s.Running)
	b.WriteString("\n3. Pending plans\n")
	printPlans(&b, s.Pending)
	_, err := io.WriteString(w, b.String())
	return err
}

// roundTarget names the initiative of a round that waits.
func roundTarget(r control.WaitingRound) string {
	return r.Initiative.Name + "  " + summaryText(r.Initiative.Title)
}

// initiativeHeading is the line over the plans of one initiative.
func initiativeHeading(in *control.InitiativeRef) string {
	return "Initiative " + in.Name + "  " + summaryText(in.Title)
}

// indented is text with every line moved right.
func indented(text string) string {
	return "  " + strings.ReplaceAll(strings.TrimSuffix(text, "\n"), "\n", "\n  ") + "\n"
}

// printPlans lists the plans, those of an initiative together under its name.
func printPlans(b *strings.Builder, plans []control.SummaryPlan) {
	if len(plans) == 0 {
		printPlanRows(b, nil)
	}
	for _, g := range control.GroupPlans(plans, control.SummaryPlan.InInitiative) {
		if g.Initiative == nil {
			printPlanRows(b, g.Plans)
			continue
		}
		var rows strings.Builder
		printPlanRows(&rows, g.Plans)
		fmt.Fprintf(b, "   %s\n%s", initiativeHeading(g.Initiative), indented(rows.String()))
	}
}

func printPlanRows(b *strings.Builder, plans []control.SummaryPlan) {
	if len(plans) == 0 {
		b.WriteString("   None.\n")
	}
	for _, p := range plans {
		fmt.Fprintf(b, "   %s  %s · %s — %s", cmp.Or(p.Name, p.ID), summaryText(p.Repo), summaryText(p.Title), p.Status)
		if !p.Coordinating && len(p.Sessions) > 0 {
			b.WriteString(" · coordination stopped")
		}
		if p.OneShot {
			b.WriteString(" · one-shot")
		} else if p.Total > 0 {
			fmt.Fprintf(b, " · %d/%d tasks done", p.Done, p.Total)
		}
		b.WriteByte('\n')
		if len(p.Waiting) > 0 {
			fmt.Fprintf(b, "      %s\n", summaryText(strings.Join(p.Waiting, " · ")))
		}
		for _, row := range p.Sessions {
			label := cmp.Or(row.Name, row.ID) + "  " + summaryText(row.Title) + " — "
			if p.OneShot {
				label = ""
			}
			fmt.Fprintf(b, "      %s%s · %s on %s · since %s\n", label, row.State, summaryText(row.Observed), summaryText(row.Host), row.Started.UTC().Format("02 Jan 15:04 UTC"))
			if row.Progress != "" {
				fmt.Fprintf(b, "          %s\n", summaryText(row.Progress))
			}
			if row.PR != "" {
				fmt.Fprintf(b, "          %s\n", summaryText(row.PR))
			}
		}
	}
}
