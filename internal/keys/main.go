package keys

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
)

// Usage is engine key's usage text.
const Usage = `usage: engine key <command>

commands:
  provision <name> [--harness <name>] --stdin
            read the key from stdin and store it as the harness's own login
            in the key's home on this host; a failed rotation keeps the
            login already there
  status    each key declared for this host: ready, or why not; reads only
            local files and the harness's offline login status
  smoke <name> [--harness <name>]
            make one minimal real request on the key, and say whether the
            API accepted it
`

// args are a key command's arguments.
type args struct {
	name, harness string
	stdin         bool
}

// Main runs engine key with args, the words after "key", and returns the
// exit code: 2 for a command line it cannot run, 1 for a refusal, a failure
// or a key that is not ready.
func Main(argv []string, d Deps) int {
	if len(argv) == 0 {
		fmt.Fprint(d.Err, Usage)
		return 2
	}
	cmd, rest := argv[0], argv[1:]
	if cmd == "help" || cmd == "-h" || cmd == "--help" {
		fmt.Fprint(d.Out, Usage)
		return 0
	}
	run, ok := map[string]func(Deps, args) int{"provision": provision, "status": status, "smoke": smoke}[cmd]
	if !ok {
		fmt.Fprintf(d.Err, "engine key: unknown command %q\n\n%s", cmd, Usage)
		return 2
	}
	a, err := parse(cmd, rest)
	if err != nil {
		fmt.Fprintf(d.Err, "engine key %s: %v\n\n%s", cmd, err, Usage)
		return 2
	}
	return run(d, a)
}

// parse reads a command's name, --harness and --stdin. Only provision reads
// stdin, and must be told to; status takes nothing.
func parse(cmd string, argv []string) (args, error) {
	var a args
	var names []string
	for i := 0; i < len(argv); i++ {
		arg := argv[i]
		value, inline := strings.CutPrefix(arg, "--harness=")
		switch {
		case arg == "--stdin" && cmd == "provision":
			a.stdin = true
		case inline && value != "" && cmd != "status":
			a.harness = value
		case arg == "--harness" && cmd != "status" && i+1 < len(argv) && argv[i+1] != "":
			i++
			a.harness = argv[i]
		case strings.HasPrefix(arg, "-"):
			return a, fmt.Errorf("unknown flag %s", arg)
		default:
			names = append(names, arg)
		}
	}
	switch {
	case cmd == "status" && len(names) > 0:
		return a, fmt.Errorf("takes no key name, got %s", strings.Join(names, " "))
	case cmd != "status" && len(names) != 1:
		return a, fmt.Errorf("takes one key name, got %d", len(names))
	case cmd == "provision" && !a.stdin:
		return a, fmt.Errorf("reads the key from stdin only: pass --stdin")
	}
	if len(names) == 1 {
		a.name = names[0]
	}
	return a, nil
}

// find resolves the key named in a, or reports why not and returns false.
func find(d Deps, cmd string, a args) (target, bool) {
	l, err := open(d)
	if err == nil {
		var t target
		if t, err = l.resolve(d, a.name, a.harness); err == nil {
			return t, true
		}
	}
	fmt.Fprintf(d.Err, "engine key %s: %v\n", cmd, err)
	return target{}, false
}

// provision is engine key provision: refusals come before stdin is read.
func provision(d Deps, a args) int {
	t, ok := find(d, "provision", a)
	if !ok {
		return 1
	}
	if device(d.In) {
		fmt.Fprintln(d.Err, "engine key provision: stdin is a terminal or device: pipe the key in, from a secret manager or a variable read with read -s")
		return 1
	}
	rotated, err := t.enroll(context.Background(), d.UID, d.In)
	switch {
	case err != nil && rotated:
		fmt.Fprintf(d.Err, "engine key provision: %s (%s): %v; the login already there is unchanged\n", t.name, t.harness, err)
		return 1
	case err != nil:
		fmt.Fprintf(d.Err, "engine key provision: %s (%s): %v\n", t.name, t.harness, err)
		return 1
	case rotated:
		fmt.Fprintf(d.Out, "%s (%s): rotated the login in %s\n", t.name, t.harness, t.at.home)
	default:
		fmt.Fprintf(d.Out, "%s (%s): enrolled the login in %s\n", t.name, t.harness, t.at.home)
	}
	return 0
}

// device reports whether in is a terminal or another device, which the
// harness's login would refuse or read nothing from.
func device(in io.Reader) bool {
	f, ok := in.(*os.File)
	if !ok {
		return false
	}
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

// status is engine key status: one line per declared key and harness.
func status(d Deps, _ args) int {
	list, err := Status(context.Background(), d)
	if err != nil {
		fmt.Fprintf(d.Err, "engine key status: %v\n", err)
		return 1
	}
	if len(list) == 0 {
		fmt.Fprintln(d.Out, "no api key is declared for this host")
		return 0
	}
	code := 0
	for _, r := range list {
		if r.Err == nil {
			fmt.Fprintf(d.Out, "%s (%s): ready\n", r.Name, r.Harness)
			continue
		}
		code = 1
		fmt.Fprintf(d.Out, "%s (%s): not ready: %v%s\n", r.Name, r.Harness, r.Err, hint(r))
	}
	return code
}

// hint is the command that fixes a key with no login yet.
func hint(r Readiness) string {
	if !missing(r.Err) {
		return ""
	}
	return fmt.Sprintf("; enroll it: engine key provision %s --harness %s --stdin", r.Name, r.Harness)
}

// smoke is engine key smoke.
func smoke(d Deps, a args) int {
	t, ok := find(d, "smoke", a)
	if !ok {
		return 1
	}
	ready, err := t.smoke(context.Background(), d.UID)
	switch {
	case ready != nil:
		fmt.Fprintf(d.Out, "%s (%s): not ready, so no request was made: %v%s\n", t.name, t.harness, ready, hint(Readiness{Err: ready, Name: t.name, Harness: t.harness}))
		return 1
	case err != nil:
		fmt.Fprintf(d.Out, "%s (%s): smoke failed: %v\n", t.name, t.harness, err)
		return 1
	}
	fmt.Fprintf(d.Out, "%s (%s): smoke passed: the API accepted the key\n", t.name, t.harness)
	return 0
}
