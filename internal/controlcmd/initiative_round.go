package controlcmd

import (
	"cmp"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/dinoderek/engine/internal/control"
)

const roundUsage = "       engine initiative round <initiative> --review   (operator only: has its session prepare a re-evaluation)\n" +
	"       engine initiative saved <initiative> [--unchanged]   (its session: the brief holds what matters; --unchanged when nothing needed saving)\n" +
	"       engine initiative ready <initiative> --kind next|review --summary <text> --doc <url>|--file <name>   (its session: invites the operator)\n" +
	"       engine initiative ready <initiative> --kind next --summary <text> --quiet   (invites no one: an approved plan goes on)\n"

// roundOps are the commands on an initiative's rounds.
var roundOps = map[string]string{"round": control.OpRound, "saved": control.OpRoundSaved, "ready": control.OpRoundReady}

// roundMain is `engine initiative round`, `saved` and `ready`.
func roundMain(args []string, e Env) int {
	r, err := parseRound(args)
	if err != nil {
		fmt.Fprintf(e.Err, "engine initiative: %v\n%s", err, initiativeUsage)
		return 2
	}
	out, code := callServer(e, "engine initiative", r)
	if code != 0 {
		return code
	}
	if err := writeJSON(e.Out, out); err != nil {
		fmt.Fprintln(e.Err, "engine initiative:", err)
		return 1
	}
	return 0
}

func parseRound(args []string) (control.Request, error) {
	verb := args[0]
	var round control.RoundRequest
	r := control.Request{Op: roundOps[verb], Round: &round}
	fs := flag.NewFlagSet("engine initiative "+verb, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&r.Key, "request-key", "", "")
	switch verb {
	case "round":
		fs.BoolFunc("review", "", func(string) error { round.Kind = control.RoundReview; return nil })
	case "saved":
		fs.BoolVar(&round.Unchanged, "unchanged", false, "")
	case "ready":
		fs.StringVar(&round.Kind, "kind", "", "")
		fs.StringVar(&round.Summary, "summary", "", "")
		fs.StringVar(&round.Document, "doc", "", "")
		fs.StringVar(&round.File, "file", "", "")
		fs.BoolVar(&round.Quiet, "quiet", false, "")
	}
	flags, pos := splitFlags(args[1:])
	if err := fs.Parse(flags); err != nil {
		return r, err
	}
	switch {
	case len(pos) != 1:
		return r, fmt.Errorf("%s names one initiative", verb)
	case verb == "round" && round.Kind == "":
		return r, fmt.Errorf("round requires --review: a plan's end makes any other round due")
	case verb == "ready" && round.Kind != control.RoundNext && round.Kind != control.RoundReview:
		return r, fmt.Errorf("--kind is next or review")
	case verb == "ready" && strings.TrimSpace(round.Summary) == "":
		return r, fmt.Errorf("ready requires --summary")
	}
	r.ID, r.Key = pos[0], cmp.Or(r.Key, control.Secret())
	return r, nil
}

// roundText is an initiative's last round as `engine initiative show` prints
// it.
func roundText(r control.Round) string {
	var b strings.Builder
	line := func(format string, args ...any) { fmt.Fprintf(&b, "   "+format+"\n", args...) }
	state := "due since " + r.Due.UTC().Format("02 Jan 15:04 UTC")
	switch {
	case !r.CalledOff.IsZero():
		state = "called off"
	case r.Quiet:
		state = "done, with no invitation"
	case !r.Cleared.IsZero():
		state = "over: " + summaryText(r.Why)
	case !r.Ready.IsZero():
		state = "waiting for you since " + r.Ready.UTC().Format("02 Jan 15:04 UTC")
	case r.Started():
		state += ", " + r.Step
	}
	line("%d · %s — %s", r.Number, r.Kind, state)
	for _, l := range [][2]string{{"Ended", strings.Join(r.Plans, ", ")}, {"Note", r.Note}, {"It waits for", r.Prompt}, {"Summary", r.Summary}, {"Document", cmp.Or(r.Document, r.File)}} {
		if l[1] != "" {
			line("%s: %s", l[0], summaryText(l[1]))
		}
	}
	return b.String()
}
