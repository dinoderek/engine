// Package timings is the engine timings command: the operator's reports of
// a repository's stored gate runs (recent runs, the slowest measurements,
// one measurement's trend, stragglers and coverage) and every repository's
// gate adoption, read from the control server and printed as text or JSON.
package timings

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/gate"
	"github.com/dinoderek/engine/internal/ghrepo"
)

const usage = `usage: engine timings <repo> [runs|slow|trend <key>|stragglers|coverage|adoption]
                      [--limit <n>] [--host <name>] [--default-branch <name>] [--cursor <next>] [--json]
       engine timings --adoption [--limit <n>] [--cursor <next>] [--json]

A repository's stored gate runs, named by ID or owner/name slug:
  runs         the newest runs (the default view): result, lanes, drift, load, overlaps
  slow         the 15 slowest lanes, packages and tests by median seconds
  trend <key>  one measurement in each run, oldest first; take <key> from slow
  stragglers   passing measurements far above their earlier lower quartile
  coverage     default-branch coverage and each task's change against it
  adoption     the repository's latest completed plan: lane levels and arrivals
--adoption reports every repository's.

--limit selects the newest 1-100 runs, repositories or tasks (default 20).
--host selects one host's runs, for runs, slow, trend and stragglers only.
--default-branch names coverage's default branch instead of asking gh.
--cursor continues from the command a page ends with.
Exits 0 on success, an empty report included, 1 when the server cannot be
read, 2 for a usage error.
`

// limit bounds the whole command, gh included.
const limit = time.Minute

// maxPages bounds how many adoption pages a single repository's adoption
// reads while looking for it.
const maxPages = 1000

// Caller is the operator's client of the control server.
type Caller interface {
	Call(context.Context, control.Request) (control.Response, error)
}

// Env is where the command reads and writes.
type Env struct {
	Out, Err io.Writer
	Connect  func() (Caller, error)
	// Branches resolves coverage's default branch.
	Branches *ghrepo.Resolver
}

// Reply is a report page as the server sent it, with where coverage's
// default branch came from, or why it is unknown.
type Reply struct {
	*control.GateReport
	DefaultBranchSource string `json:"default_branch_source,omitempty"`
	DefaultBranchError  string `json:"default_branch_error,omitempty"`
}

// options are the command's validated arguments.
type options struct {
	repo, view, key      string
	host, branch, cursor string
	limit                int
	asJSON, all          bool
}

// Main runs engine timings with args and returns its exit code.
func Main(args []string, env Env) int {
	if len(args) == 1 && slices.Contains([]string{"help", "-h", "--help"}, args[0]) {
		fmt.Fprint(env.Out, usage)
		return 0
	}
	opts, err := parse(args)
	if err != nil {
		fmt.Fprintf(env.Err, "engine timings: %v\n%s", err, usage)
		return 2
	}
	client, err := env.Connect()
	if err != nil {
		fmt.Fprintln(env.Err, "engine timings:", err)
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	reply, err := read(ctx, client, env.Branches, opts)
	if err == nil && reply.DefaultBranchError != "" {
		fmt.Fprintf(env.Err, "engine timings: the default branch is unknown, so coverage has no chart or baselines: %s; name it with --default-branch\n", reply.DefaultBranchError)
	}
	if err == nil {
		err = write(env.Out, reply, opts)
	}
	if err == nil {
		return 0
	}
	fmt.Fprintln(env.Err, "engine timings:", err)
	var p *control.Problem
	if errors.As(err, &p) && p.Status == 400 {
		return 2
	}
	return 1
}

// write prints reply as JSON or as text.
func write(w io.Writer, reply Reply, opts options) error {
	if !opts.asJSON {
		return render(w, reply, opts)
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(reply)
}

// parse validates args: a repo and its view, or --adoption alone, and the
// flags each view takes.
func parse(args []string) (options, error) {
	opts, pos, err := flags(args)
	if err != nil {
		return opts, err
	}
	if opts.all {
		if len(pos) > 0 || opts.host != "" || opts.branch != "" {
			return opts, errors.New("--adoption takes no repo, view, --host or --default-branch")
		}
		opts.view = control.ReportAdoption
		return opts, nil
	}
	if len(pos) == 0 {
		return opts, errors.New("a repo is required")
	}
	opts.repo, opts.view = pos[0], control.ReportRuns
	if len(pos) > 1 {
		opts.view = pos[1]
	}
	if err := check(opts, pos[min(2, len(pos)):]); err != nil {
		return opts, err
	}
	if opts.view == control.ReportTrend {
		opts.key = pos[2]
	}
	return opts, nil
}

// check validates the view and what it takes: trend's key, coverage's
// branch, the timing views' host.
func check(opts options, rest []string) error {
	views := []string{control.ReportRuns, control.ReportSlow, control.ReportTrend, control.ReportStragglers, control.ReportCoverage, control.ReportAdoption}
	timing := slices.Contains(views[:4], opts.view)
	switch {
	case !slices.Contains(views, opts.view):
		return fmt.Errorf("unknown view %q: one of %s", opts.view, strings.Join(views, ", "))
	case opts.view == control.ReportTrend && len(rest) != 1:
		return errors.New("trend takes one measurement key, as slow prints it")
	case opts.view != control.ReportTrend && len(rest) > 0:
		return fmt.Errorf("%s takes no argument %q", opts.view, rest[0])
	case opts.host != "" && !timing:
		return errors.New("--host selects runs for runs, slow, trend and stragglers only")
	case opts.branch != "" && opts.view != control.ReportCoverage:
		return errors.New("--default-branch is for coverage only")
	case opts.view == control.ReportAdoption && (opts.limit != 0 || opts.cursor != ""):
		return errors.New("one repository's adoption takes no --limit or --cursor; --adoption pages every repository's")
	}
	if opts.view == control.ReportTrend {
		if _, err := gate.ParseKey(rest[0]); err != nil {
			return fmt.Errorf("invalid measurement key %q: %w", rest[0], err)
		}
	}
	return nil
}

// flags reads the flags, returning the positional arguments in order.
func flags(args []string) (options, []string, error) {
	var opts options
	var pos []string
	values := map[string]*string{"--host": &opts.host, "--default-branch": &opts.branch, "--cursor": &opts.cursor}
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--json":
			opts.asJSON = true
		case a == "--adoption":
			opts.all = true
		case a == "--limit" || values[a] != nil:
			if i+1 >= len(args) || args[i+1] == "" {
				return opts, nil, fmt.Errorf("%s needs a value", a)
			}
			i++
			if a != "--limit" {
				*values[a] = args[i]
				continue
			}
			n, err := strconv.Atoi(args[i])
			if err != nil || n < 1 || n > control.MaxGateReportLimit {
				return opts, nil, fmt.Errorf("--limit %s is not a number from 1 to %d", args[i], control.MaxGateReportLimit)
			}
			opts.limit = n
		case strings.HasPrefix(a, "-"):
			return opts, nil, fmt.Errorf("unknown flag %s", a)
		default:
			pos = append(pos, a)
		}
	}
	return opts, pos, nil
}
