package timings

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/gate"
)

// viewObservations exports one run's observed test cases as JSON Lines
// (docs/gate-reports.md). It is not a page of a report.
const viewObservations = "observations"

// exportVersion is the version of the three rows below.
const exportVersion = 1

// exportHeader is an export's first row: the run, each observed lane with
// its totals, and what the lanes leave out.
type exportHeader struct {
	Kind    string                  `json:"kind"`
	Version int                     `json:"version"`
	Repo    string                  `json:"repo"`
	Run     string                  `json:"run"`
	Task    string                  `json:"task"`
	Attempt string                  `json:"attempt"`
	Host    string                  `json:"host"`
	Commit  string                  `json:"commit"`
	Dirty   bool                    `json:"dirty"`
	Started time.Time               `json:"started"`
	Command string                  `json:"command"`
	Lanes   []gate.ObservationLane  `json:"lanes"`
	Limits  []gate.ObservationLimit `json:"limits"`
	Seconds float64                 `json:"seconds"`
	Result  string                  `json:"result"`
	Stored  time.Time               `json:"stored"`
	Expires time.Time               `json:"expires"`
}

// exportCase is one observed case. Seconds is null when its report gave none.
type exportCase struct {
	Kind    string   `json:"kind"`
	Lane    string   `json:"lane"`
	Group   string   `json:"group"`
	Case    string   `json:"case"`
	Ordinal int      `json:"ordinal"`
	Seconds *float64 `json:"seconds"`
	Result  string   `json:"result"`
}

// exportEnd is the last row, without which an export is cut short.
type exportEnd struct {
	Kind     string `json:"kind"`
	Cases    int    `json:"cases"`
	Complete bool   `json:"complete"`
}

// export writes the observations of opts' run to env.Out, and one line about
// them to env.Err. It writes nothing until the whole payload has been checked,
// so what fails later is only the writing, and that leaves no end row.
func export(ctx context.Context, c Caller, env Env, opts options) error {
	got, err := c.Observations(ctx, opts.repo, opts.run)
	if err != nil {
		return err
	}
	set, err := gate.DecodeObservations(got.Payload, nil)
	if err != nil {
		reason := control.ReasonObservationsInvalid
		if errors.Is(err, gate.ObservationsUnsupported) {
			reason = control.ReasonObservationsUnsupported
		}
		return &control.Problem{Reason: reason, Message: "the server's reply cannot be used: " + err.Error()}
	}
	if got.Run != opts.run || set.Run != opts.run {
		return &control.Problem{Reason: control.ReasonObservationsInvalid, Message: "the server's reply is of another run"}
	}
	if err = writeExport(env.Out, got, set); err != nil {
		return fmt.Errorf("the export is incomplete: %w", err)
	}
	fmt.Fprintln(env.Err, "engine timings:", exportNote(got, set))
	return nil
}

func writeExport(w io.Writer, got control.ObservedRun, set gate.ObservationSet) error {
	out := bufio.NewWriterSize(w, 64<<10)
	enc := json.NewEncoder(out)
	enc.SetEscapeHTML(false)
	err := enc.Encode(exportHeader{Kind: "header", Version: exportVersion, Repo: got.Repo, Run: got.Run, Task: got.Task, Attempt: got.Attempt,
		Host: got.Host, Commit: got.Commit, Dirty: got.Dirty, Started: got.Started.UTC(), Command: set.Command, Lanes: set.Lanes, Limits: set.Limits,
		Seconds: got.Seconds, Result: got.Result, Stored: got.Stored.UTC(), Expires: got.Expires.UTC()})
	if err != nil {
		return err
	}
	_, err = gate.DecodeObservations(got.Payload, func(o gate.CaseObservation) error {
		row := exportCase{Kind: "test", Lane: o.Lane, Group: o.Group.String(), Case: o.Case.String(), Ordinal: o.Ordinal, Result: o.Result}
		if o.Timed {
			row.Seconds = &o.Seconds
		}
		return enc.Encode(row)
	})
	if err != nil {
		return err
	}
	if err = enc.Encode(exportEnd{Kind: "end", Cases: set.Cases, Complete: true}); err != nil {
		return err
	}
	return out.Flush()
}

// exportNote says how much was exported, until when the server keeps it, and
// how full its cache is.
func exportNote(got control.ObservedRun, set gate.ObservationSet) string {
	note := fmt.Sprintf("%s of %s in run %s, %s kept until %s at the latest", plural(set.Cases, "case"), plural(len(set.Lanes), "lane"), got.Run,
		size(int64(len(got.Payload))), stamp(got.Expires))
	u := got.Cache
	if u == nil {
		return note + "; the size of the server's cache is unknown"
	}
	least := ""
	if u.Partial {
		least = "at least "
	}
	note += fmt.Sprintf("; the server's cache holds %s%s, %s of %s, and %s of %s for %s", least, plural(u.Files, "file"), size(u.Bytes), size(u.Limit),
		size(u.RepoBytes), size(u.RepoLimit), got.Repo)
	if !u.Oldest.IsZero() {
		note += ", the oldest from " + stamp(u.Oldest)
	}
	return note
}

// size is n bytes in KiB, or from 1 MiB in MiB.
func size(n int64) string {
	if n < 1<<20 {
		return fmt.Sprintf("%.1f KiB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
}
