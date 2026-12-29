package controlcmd

import (
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/dinoderek/engine/internal/control"
)

// settingsMain is engine report settings: it shows the settings, after
// changing one when args name it with its value. The server judges both.
func settingsMain(args []string, e Env) int {
	const command = "engine report settings"
	if slices.Contains(args, "--help") || slices.Contains(args, "-h") {
		fmt.Fprint(e.Out, reportUsage)
		return 0
	}
	asJSON := slices.Contains(args, "--json")
	words := slices.DeleteFunc(slices.Clone(args), func(a string) bool { return a == "--json" })
	if len(words) != 0 && len(words) != 2 || slices.ContainsFunc(words, func(w string) bool { return strings.HasPrefix(w, "-") }) {
		fmt.Fprint(e.Err, reportUsage)
		return 2
	}
	r := control.Request{Op: control.OpReportSettings}
	if len(words) == 2 {
		r = control.Request{Op: control.OpReportSettingsChange, Key: control.Secret(), ReportSettings: map[string]string{words[0]: words[1]}}
	}
	out, code := callServer(e, command, r)
	if code != 0 {
		return code
	}
	if err := printSettings(e.Out, out.ReportSettings, asJSON); err != nil {
		fmt.Fprintln(e.Err, command+":", err)
		return 1
	}
	return 0
}

func printSettings(w io.Writer, s *control.ReportSettings, asJSON bool) error {
	switch {
	case s == nil:
		return fmt.Errorf("the server sent no settings")
	case asJSON:
		return writeJSON(w, s)
	}
	_, err := fmt.Fprintf(w, "notifications   %s\nplan_messages   %s\nquiet           %s\nprogress_times  %s\nstatus_times    %s\npinned_status   %s\n",
		s.Notifications, s.PlanMessages, s.Quiet, s.ProgressTimes, s.StatusTimes, s.PinnedStatus)
	return err
}
