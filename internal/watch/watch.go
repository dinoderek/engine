// Package watch is `engine watch`: a watcher that runs outside the control
// server, calls it every minute, and tells the operator on Telegram when it
// stops answering and when it answers again. It only sends: polling the bot
// would take answers meant for the server's own questions.
package watch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"os"
	"path/filepath"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

// Interval is the time between calls; ProbeTimeout bounds one call; Strikes
// is how many failures in a row make the server down.
const (
	Interval     = time.Minute
	ProbeTimeout = 30 * time.Second
	Strikes      = 2
)

// StateFile is where the watcher keeps its streak, relative to the home, so
// a restart of the watcher neither forgets a failure nor repeats an alert.
const StateFile = ".local/share/engine/watch.json"

// State is the watcher's streak: failures in a row, when the first and the
// last of them happened, and whether the down message was sent. With
// recovery, it also keeps the policy revision the server last reported, the
// current outage's recovery, the ended outages not yet reported, and the
// recovery messages not yet sent.
type State struct {
	Failures int       `json:"failures"`
	Since    time.Time `json:"since,omitzero"`
	Last     time.Time `json:"last,omitzero"`
	Alerted  bool      `json:"alerted"`
	// Routine is whether the server, when it last answered, had every message
	// sent (control.ReportSettings.Routine), not only what needs the operator.
	Routine bool     `json:"routine,omitempty"`
	Policy  string   `json:"policy,omitempty"`
	Outage  *Outage  `json:"outage,omitempty"`
	Reports []Outage `json:"reports,omitempty"`
	Notices []string `json:"notices,omitempty"`
}

// ended is the state once the streak ends at now: a fresh streak, the
// outage's recovery queued for its report.
func (st State) ended(now time.Time) State {
	next := State{Routine: st.Routine, Policy: st.Policy, Reports: st.Reports, Notices: st.Notices}
	if o := st.Outage; o != nil {
		o.end(now)
		next.Reports = append(next.Reports, *o)
		if n := len(next.Reports); n > maxReports {
			next.Reports = next.Reports[n-maxReports:]
		}
	}
	return next
}

// stale is how old a lone failure may be and still count toward a streak:
// past it, as after the Mac slept, the next failure starts afresh.
const stale = 2 * Interval

// Watcher is one server's watcher. Tests replace Probe, Send, Now and
// Recovery.
type Watcher struct {
	// Host names the server's host in the messages.
	Host string
	// Probe makes one authenticated call to the server; an error is a
	// failure.
	Probe func(context.Context) error
	// Settings reads the server's report settings while it answers; nil is a
	// watcher that sends only what needs the operator.
	Settings func(context.Context) (control.ReportSettings, error)
	// Send sends one Telegram message, in HTML, to the operator's chat,
	// without a sound when silent.
	Send func(ctx context.Context, text string, silent bool) error
	Now  func() time.Time
	// StatePath is the state file.
	StatePath string
	// Logf records what went wrong, without the token; nil logs nothing.
	Logf func(string, ...any)
	// Recovery recovers a failed server during an outage; nil only alerts.
	Recovery *Recovery
}

// DownMessage is the alert after Strikes failures in a row, in Telegram
// HTML.
func DownMessage(host string, since time.Time) string {
	return fmt.Sprintf("🚨 <b>Engine server down</b> · %s since %s\n"+
		"Diagnose it: <code>engine server status</code>\nRestart it: <code>engine server restart</code>", html.EscapeString(host), stamp(since))
}

// UpMessage is the one message when the server answers again, in Telegram
// HTML.
func UpMessage(host string, since time.Time) string {
	return fmt.Sprintf("✅ <b>Engine server answers again</b> · %s, down since %s", html.EscapeString(host), stamp(since))
}

func stamp(t time.Time) string { return t.Format("2006-01-02 15:04 MST") }

// Pass calls the server once and sends what the streak calls for. A message
// that fails to send is retried on the next pass. The error is the first
// thing that went wrong besides the server itself.
func (w *Watcher) Pass(ctx context.Context) error {
	st, loadErr := w.load()
	probeCtx, cancel := context.WithTimeout(ctx, ProbeTimeout)
	down := w.Probe(probeCtx)
	cancel()
	var sendErr, setErr error
	if down == nil {
		setErr = w.readSettings(ctx, &st)
	}
	switch {
	case down == nil && st.Alerted:
		// It asks nothing of the operator, so it rings only with every message on.
		if sendErr = w.Send(ctx, UpMessage(w.Host, st.Since), !st.Routine); sendErr != nil {
			st.Failures = 0
			break
		}
		st = st.ended(w.Now())
	case down == nil:
		st = st.ended(w.Now())
	default:
		if w.Logf != nil {
			w.Logf("engine watch: the server did not answer: %v", down)
		}
		now := w.Now()
		if !st.Alerted && now.Sub(st.Last) > stale {
			st.Failures = 0
		}
		// Since stays the first outage's while its recovery is unsent.
		if st.Failures == 0 && !st.Alerted {
			st.Since = now
		}
		st.Failures++
		st.Last = now
		if st.Failures >= Strikes && !st.Alerted {
			sendErr = w.Send(ctx, DownMessage(w.Host, st.Since), false)
			st.Alerted = sendErr == nil
		}
	}
	if sendErr != nil {
		sendErr = fmt.Errorf("send the Telegram message: %w", sendErr)
	}
	// Recovery runs after the alerts, so none of its failures holds one back.
	var recErr error
	if w.Recovery != nil {
		recErr = w.recover(ctx, &st, down == nil)
	}
	return errors.Join(loadErr, setErr, sendErr, recErr, w.save(st))
}

// readSettings keeps what the operator wants sent, for the next outage. A read
// that fails keeps the last answer.
func (w *Watcher) readSettings(ctx context.Context, st *State) error {
	if w.Settings == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, ProbeTimeout)
	defer cancel()
	s, err := w.Settings(ctx)
	if err != nil {
		return fmt.Errorf("read the report settings: %w", err)
	}
	st.Routine = s.Routine()
	return nil
}

// Run calls Pass every Interval until ctx ends, logging each error. Wait
// paces it; nil waits on the clock.
func (w *Watcher) Run(ctx context.Context, wait func(context.Context, time.Duration) bool) {
	if wait == nil {
		wait = sleep
	}
	for {
		if err := w.Pass(ctx); err != nil && w.Logf != nil {
			w.Logf("engine watch: %v", err)
		}
		if !wait(ctx, Interval) {
			return
		}
	}
}

func sleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// load reads the state file. None is a fresh streak; one that does not read
// is too, with the error.
func (w *Watcher) load() (State, error) {
	data, err := os.ReadFile(w.StatePath)
	if errors.Is(err, os.ErrNotExist) {
		return State{}, nil
	}
	var st State
	if err == nil {
		err = json.Unmarshal(data, &st)
	}
	if err != nil {
		return State{}, fmt.Errorf("read the watcher's state, starting afresh: %w", err)
	}
	return st, nil
}

// save writes the state file whole, through a rename.
func (w *Watcher) save(st State) error {
	data, err := json.Marshal(st)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(w.StatePath), 0o700); err != nil {
		return err
	}
	tmp := w.StatePath + ".tmp"
	if err = os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, w.StatePath)
}
