package controlcmd

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/queueview"
)

const queueUsage = "usage: engine queue [--host <name>] [--json] [--watch]\n" +
	"What holds each host's slots and what waits for them: sessions, finalisation turns, merges, integrations,\n" +
	"and the tasks that are ready or blocked. It shows what the server knows and asks no host.\n" +
	"  --host   only that host, the tasks it could run, and work on no host\n" +
	"  --watch  a new snapshot every 10 seconds until interrupted; with --json, one object a line\n"

// watchEvery is how long a watch waits between snapshots: shorter than a
// coordinator pass, as records change between passes.
const watchEvery = 10 * time.Second

// queueMain is engine queue.
func queueMain(args []string, e Env) int {
	const command = "engine queue"
	var host string
	var asJSON, watch bool
	fs := flag.NewFlagSet(command, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.Func("host", "", func(v string) error {
		if host = v; v == "" {
			return errors.New("it names a host")
		}
		return nil
	})
	fs.BoolVar(&asJSON, "json", false, "")
	fs.BoolVar(&watch, "watch", false, "")
	if err := fs.Parse(args); errors.Is(err, flag.ErrHelp) {
		fmt.Fprint(e.Out, queueUsage)
		return 0
	} else if err != nil || fs.NArg() > 0 {
		if err != nil {
			fmt.Fprintln(e.Err, command+":", err)
		}
		fmt.Fprint(e.Err, queueUsage)
		return 2
	}
	r := control.Request{Op: control.OpFleetQueue, ID: host}
	if watch {
		return watchQueue(e, command, r, asJSON)
	}
	out, code := callServer(e, command, r)
	if code != 0 {
		return code
	}
	if err := printQueue(e.Out, out.FleetQueue, asJSON, false); err != nil {
		fmt.Fprintln(e.Err, command+":", err)
		return 1
	}
	return 0
}

// watchQueue prints a snapshot every watchEvery until it is interrupted, which
// is its normal end. The first snapshot must succeed; after it, a server that
// does not answer is reported once and asked again, and a refusal ends the
// watch.
func watchQueue(e Env, command string, r control.Request, asJSON bool) int {
	call, err := newCaller(e)
	if err != nil {
		fmt.Fprintf(e.Err, "%s: %v\n", command, err)
		return 2
	}
	client, err := makeClient(e)
	if err != nil {
		fmt.Fprintln(e.Err, command+":", err)
		return 1
	}
	ctx := e.Context
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	for shown, failing := false, false; ; {
		out, err := call(ctx, client, r)
		switch {
		case ctx.Err() != nil:
			return 0
		case err != nil && (!shown || !transient(err)):
			fmt.Fprintln(e.Err, command+":", err)
			return 1
		case err != nil:
			if !failing {
				fmt.Fprintf(e.Err, "%s: %v; the last snapshot stands, and the server is asked again\n", command, err)
			}
			failing = true
		default:
			if shown && !asJSON {
				fmt.Fprintln(e.Out)
			}
			if err := printQueue(e.Out, out.FleetQueue, asJSON, true); err != nil {
				fmt.Fprintln(e.Err, command+":", err)
				return 1
			}
			shown, failing = true, false
		}
		if e.Retry.sleep(ctx, watchEvery) != nil {
			return 0
		}
	}
}

// printQueue prints q as text or JSON; compact puts the JSON on one line.
func printQueue(w io.Writer, q *control.FleetQueue, asJSON, compact bool) error {
	switch {
	case q == nil:
		return errors.New("the server sent no queue")
	case asJSON && compact:
		return json.NewEncoder(w).Encode(q)
	case asJSON:
		return writeJSON(w, q)
	}
	_, err := io.WriteString(w, queueview.Text(*q, time.Local))
	return err
}
