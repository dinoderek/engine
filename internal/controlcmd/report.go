package controlcmd

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

const reportUsage = "usage: engine report status [--json]\n       engine report progress [--since <when>] [--until <when>] [--json]\n" +
	"       engine report settings [<setting> <value>] [--json]\n" +
	"What was finished, what happened, and how each host's slots were used, in the last 24 hours or the period given, at most 31 days.\n" +
	"A <when> is a date (midnight UTC), an RFC 3339 time, or an age such as 7d or 12h.\n" +
	"settings shows how the reports reach Telegram, or changes one setting. Times are in the server's time zone:\n" +
	"  notifications   actions (only what needs you, and major failures) or all (the settings below then say what else is sent)\n" +
	"  plan_messages   plan (one message a plan), task (one for each task's start and finish) or off\n" +
	"  quiet           a daily span, such as 22:00-07:00, in which messages are silent and scheduled reports wait, or none\n" +
	"  progress_times  when the progress report is sent, such as 09:00 or 09:00,18:00, or none\n" +
	"  status_times    when the status report is sent, or none\n" +
	"  pinned_status   on (a status message stays pinned and current) or off\n"

// reportMain is engine report, one subcommand a report.
func reportMain(args []string, e Env) int {
	switch {
	case len(args) > 0 && args[0] == "status":
		return statusMain(args[1:], e)
	case len(args) > 0 && args[0] == "progress":
		return progressMain(args[1:], e)
	case len(args) > 0 && args[0] == "settings":
		return settingsMain(args[1:], e)
	case len(args) == 1 && (args[0] == "--help" || args[0] == "-h"):
		fmt.Fprint(e.Out, reportUsage)
		return 0
	}
	fmt.Fprint(e.Err, reportUsage)
	return 2
}

func progressMain(args []string, e Env) int {
	const command = "engine report progress"
	var since, until string
	var asJSON bool
	fs := flag.NewFlagSet(command, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&since, "since", "", "")
	fs.StringVar(&until, "until", "", "")
	fs.BoolVar(&asJSON, "json", false, "")
	if err := fs.Parse(args); errors.Is(err, flag.ErrHelp) {
		fmt.Fprint(e.Out, reportUsage)
		return 0
	} else if err != nil || fs.NArg() > 0 {
		if err != nil {
			fmt.Fprintln(e.Err, command+":", err)
		}
		fmt.Fprint(e.Err, reportUsage)
		return 2
	}
	r, now := control.Request{Op: control.OpProgress}, e.Retry.now()
	var sinceErr, untilErr error
	r.Since, sinceErr = periodTime("--since", since, now)
	r.Until, untilErr = periodTime("--until", until, now)
	if err := errors.Join(sinceErr, untilErr); err != nil {
		fmt.Fprintln(e.Err, command+":", err)
		return 2
	}
	out, code := callServer(e, command, r)
	if code != 0 {
		return code
	}
	if err := printProgress(e.Out, out.Progress, asJSON); err != nil {
		fmt.Fprintln(e.Err, command+":", err)
		return 1
	}
	return 0
}

func printProgress(w io.Writer, r *control.ProgressReport, asJSON bool) error {
	switch {
	case r == nil:
		return fmt.Errorf("the server sent no progress")
	case asJSON:
		return writeJSON(w, r)
	}
	_, err := io.WriteString(w, progressText(*r, time.Local))
	return err
}
