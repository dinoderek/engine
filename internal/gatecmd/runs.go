package gatecmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/gate"
)

// runsLimit bounds the wait for the server's reply.
const runsLimit = time.Minute

// runs is engine gate runs: the repo's stored gate runs, newest first, one
// line each or, with --json, as the server sends them.
func runs(args []string, env Env) int {
	repo, asJSON, limit, err := runsArgs(args)
	if err != nil {
		fmt.Fprintf(env.Err, "engine gate runs: %v\n%s", err, usage)
		return 2
	}
	client, err := env.Connect()
	if err != nil {
		fmt.Fprintln(env.Err, "engine gate runs:", err)
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), runsLimit)
	defer cancel()
	resp, err := client.Call(ctx, control.Request{Op: "gate-runs", ID: repo, Limit: limit})
	if err == nil {
		err = printRuns(env, repo, resp.GateRuns, asJSON)
	}
	if err == nil && resp.GateRunsCut {
		fmt.Fprintf(env.Err, "engine gate runs: the %d newest runs fill the reply; older ones are left out\n", len(resp.GateRuns))
	}
	if err != nil {
		fmt.Fprintln(env.Err, "engine gate runs:", err)
		return 1
	}
	return 0
}

// runsArgs reads the repo and the --json and --limit flags.
func runsArgs(args []string) (repo string, asJSON bool, limit int, err error) {
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case a == "--json":
			asJSON = true
		case a == "--limit":
			if i+1 >= len(args) {
				return "", false, 0, errors.New("--limit needs a number")
			}
			i++
			if limit, err = strconv.Atoi(args[i]); err != nil || limit < 1 {
				return "", false, 0, fmt.Errorf("--limit %s is not a number above 0", args[i])
			}
		case strings.HasPrefix(a, "-"):
			return "", false, 0, fmt.Errorf("unknown flag %s", a)
		case repo != "":
			return "", false, 0, errors.New("one repo only")
		default:
			repo = a
		}
	}
	if repo == "" {
		return "", false, 0, errors.New("a repo is required")
	}
	return repo, asJSON, limit, nil
}

// printRuns writes the runs as JSON, or a line each: start, run, host,
// result, verdict, seconds, arrival, each lane's level and seconds, each
// total coverage, and the drift.
func printRuns(env Env, repo string, runs []control.StoredGateRun, asJSON bool) error {
	if asJSON {
		enc := json.NewEncoder(env.Out)
		enc.SetIndent("", "  ")
		return enc.Encode(append([]control.StoredGateRun{}, runs...))
	}
	if len(runs) == 0 {
		_, err := fmt.Fprintf(env.Out, "no gate runs of %s are stored\n", repo)
		return err
	}
	tw := tabwriter.NewWriter(env.Out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "STARTED\tRUN\tHOST\tRESULT\tVERDICT\tSECONDS\tARRIVAL\tLANES\tCOVERAGE\tDRIFT")
	for _, r := range runs {
		verdict, drift := "-", "-"
		if r.Judgement != nil {
			verdict, drift = r.Judgement.Verdict, driftText(r.Judgement.Drift)
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%.1f\t%s\t%s\t%s\t%s\n", r.Run.Started.UTC().Format(time.RFC3339), r.Run.Run, r.Run.Host,
			r.Run.Result, verdict, r.Run.Seconds, r.Arrival, lanesText(r.Lanes), coverageText(r.Coverage), drift)
	}
	return tw.Flush()
}

// lanesText is each lane as "<name> <level> <result> <seconds>s".
func lanesText(lanes []gate.Lane) string {
	parts := make([]string, len(lanes))
	for i, l := range lanes {
		parts[i] = fmt.Sprintf("%s %s %s %.1fs", l.Name, l.Level, l.Result, l.Seconds)
	}
	return orDash(strings.Join(parts, ", "))
}

// coverageText is each total coverage row as "<lane> <percent>% <unit>".
func coverageText(rows []gate.Coverage) string {
	var parts []string
	for _, c := range rows {
		if c.Scope != gate.ScopeTotal {
			continue
		}
		pct := 0.0
		if c.Total > 0 {
			pct = 100 * float64(c.Covered) / float64(c.Total)
		}
		parts = append(parts, fmt.Sprintf("%s %.1f%% %s", c.Lane, pct, c.Unit))
	}
	return orDash(strings.Join(parts, ", "))
}

// driftText is each drift as "<kind> [<lane>/<name>] <change>%": the
// run's names nothing, a lane's its name, a package's or test's its lane
// and name.
func driftText(drift []gate.Drift) string {
	parts := make([]string, len(drift))
	for i, d := range drift {
		fields := []string{d.Kind}
		switch {
		case d.Lane != "":
			fields = append(fields, d.Lane+"/"+d.Name)
		case d.Name != "":
			fields = append(fields, d.Name)
		}
		parts[i] = strings.Join(append(fields, fmt.Sprintf("%+.0f%%", 100*d.Change())), " ")
	}
	return orDash(strings.Join(parts, ", "))
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
