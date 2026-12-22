package gatecmd

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"strings"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/gate"
	"github.com/dinoderek/engine/internal/gatewrite"
)

// SubmitLimit bounds each submit of a record, and MaxResend the unsent
// records one engine gate record sends, oldest first; the rest wait for
// the next.
const (
	SubmitLimit = 5 * time.Second
	MaxResend   = 20
	// ObservationLimit bounds the one try at sending a run's observations,
	// and maxDropped the bytes of a refusal the warning line quotes.
	ObservationLimit = 2 * time.Second
	maxDropped       = 160
)

// Fates of a submitted record: the server took it; it did not, and the
// record is kept to send again; or it refused it for good, and the record
// is dropped.
const (
	sent = iota
	keep
	drop
)

// recorder is one engine gate record: where it runs, the server it sends
// to, the unsent records it keeps, and its warnings, which it prints as
// one line.
type recorder struct {
	env      Env
	root     string
	server   server
	unsent   *gatewrite.Unsent
	warnings []string
	resent   int
	repeat   string
	observed *gatewrite.Observations
}

// record is engine gate record: it sends the records kept unsent, builds
// the worktree's last gate run's record, submits it, and prints its
// reference, load and drift, keeping a record the server did not take.
// It exits 0 whatever happens, and prints at most one warning line.
func record(env Env, id *string) int {
	r := &recorder{env: env}
	defer r.flush()
	root, ok := repoRoot(env.Dir)
	if !ok {
		r.warn("%s is not inside a repository; nothing recorded", env.Dir)
		return 0
	}
	r.root = root
	if id != nil {
		if err := r.capture(*id); err != nil {
			r.warn("nothing recorded: %v", err)
		}
		return 0
	}
	r.open()
	stopped := r.resend()
	rec, ok := r.build()
	if !ok {
		return 0
	}
	data, err := gate.Encode(rec)
	if err != nil {
		r.warn("encode the record: %v", err)
		return 0
	}
	r.send(rec.Run.Run, data, stopped)
	return 0
}

// send submits the record of run, or keeps it unsent when stopped, and
// reports whether the server took it.
func (r *recorder) send(run string, data []byte, stopped bool) bool {
	if stopped {
		r.keep(run, data, errors.New("the server did not take the runs before it"))
		return false
	}
	resp, err := r.submit(data)
	switch r.fate(err) {
	case sent:
		r.clearRepeat()
		fmt.Fprintln(r.env.Out, r.line(run, resp.Gate))
		return true
	case keep:
		r.keep(run, data, err)
	default:
		r.clearRepeat()
		r.warn("the server refused run %s for good, so it is dropped: %v", run, err)
	}
	return false
}

// open finds the server and the unsent records, and deletes those kept too
// long or past their number.
func (r *recorder) open() {
	r.server = serverOf(r.env, r.root)
	data, err := gatewrite.DataDir(r.env.Getenv, r.env.Home)
	if err != nil {
		r.warn("no engine data directory to keep unsent records in: %v", err)
		return
	}
	u := gatewrite.UnsentIn(data)
	r.unsent = &u
	if _, err := u.Prune(r.now()); err != nil {
		r.warn("delete old unsent records: %v", err)
	}
}

// pending are the unsent records this command may send, oldest first: with
// the operator's credential, every one on the host; with a session's, only
// those of its own run, which the server stores under its task and
// attempt, and none outside its run's worktree or when its run is not
// known.
func (r *recorder) pending() []string {
	var runs []string
	var err error
	switch {
	case r.unsent == nil:
		return nil
	case !r.server.session:
		runs, err = r.unsent.Runs()
	case r.server.ownRun(r.root):
		runs, err = r.unsent.Of(r.root, r.server.run.Spawned, time.Time{})
	}
	if err != nil {
		r.warn("read the unsent records: %v", err)
	}
	return runs
}

// resend sends the pending unsent records, oldest first, deleting each the
// server takes or refuses for good. It goes on past a 500, which may be the
// record's own, and one timeout, and stops at a second timeout, at a
// refused credential, and when the server, or the proxy before it, cannot
// reach it (any other failure, a 502, 503 or 504 included); it reports whether the run's own record should
// then be kept untried.
func (r *recorder) resend() bool {
	timeouts := 0
	runs := r.pending()
	if len(runs) > MaxResend {
		runs = runs[:MaxResend]
	}
	for _, run := range runs {
		if run == r.repeat {
			continue
		}
		data, err := r.unsent.Read(run)
		if errors.Is(err, fs.ErrNotExist) {
			continue // another engine gate record sent it meanwhile
		}
		if err != nil {
			r.warn("read unsent run %s: %v", run, err)
			continue
		}
		_, err = r.submit(data)
		switch r.fate(err) {
		case sent:
			r.resent++
		case drop:
			r.warn("the server refused unsent run %s for good, so it is dropped: %v", run, err)
		default:
			if errors.Is(err, context.DeadlineExceeded) {
				r.warn("the server took too long for unsent run %s, kept to send again", run)
				if timeouts++; timeouts < 2 {
					continue
				}
				return false
			}
			if serverFailed(err) {
				r.warn("the server failed on unsent run %s, kept to send again: %v", run, err)
				continue
			}
			r.warn("the server did not take the unsent runs: %v", err)
			return true
		}
		if err := r.unsent.Delete(run); err != nil {
			r.warn("delete unsent run %s: %v", run, err)
		}
	}
	return false
}

// submit sends one encoded record, within SubmitLimit.
func (r *recorder) submit(data []byte) (control.Response, error) {
	if r.server.err != nil {
		return control.Response{}, r.server.err
	}
	ctx, cancel := context.WithTimeout(context.Background(), cmp.Or(r.env.SubmitLimit, SubmitLimit))
	defer cancel()
	return r.server.client.Call(ctx, control.Request{Op: "gate-submit", Body: string(data)})
}

// keep keeps the record of run, which the server did not take because of
// err, to send again.
func (r *recorder) keep(run string, data []byte, err error) {
	if r.unsent == nil {
		r.warn("the server did not take run %s, and it cannot be kept: %v", run, err)
		return
	}
	if kerr := r.unsent.Keep(run, r.root, data); kerr != nil {
		r.warn("the server did not take run %s (%v), and keeping it failed: %v", run, err, kerr)
		return
	}
	r.warn("the server did not take run %s, kept in %s to send again: %v", run, r.unsent.Dir, err)
}

// fate is what becomes of a record whose submit returned err. A refusal
// for good (4xx) drops it, except one of the credential: a 401, or a 403
// of a session's credential, which may have ended. Anything else the
// server did not take keeps it.
func (r *recorder) fate(err error) int {
	var p *control.Problem
	switch {
	case err == nil:
		return sent
	case !errors.As(err, &p) || p.Status < 400 || p.Status >= 500:
		return keep
	case p.Status == http.StatusUnauthorized || p.Status == http.StatusForbidden && r.server.session:
		return keep
	default:
		return drop
	}
}

// serverFailed reports whether err is the server's failure on this record
// (500), which another record may not meet.
func serverFailed(err error) bool {
	var p *control.Problem
	return errors.As(err, &p) && p.Status == http.StatusInternalServerError
}

// line is the printed line: the run's reference, its load, its drift, and how many unsent runs went before it.
func (r *recorder) line(run string, stored *control.StoredGateRun) string {
	judged := "drift unavailable"
	if stored != nil {
		run = stored.Run.Run
		if j := stored.Judgement; j != nil {
			judged = j.Text(stored.Load, stored.Overlaps)
		}
	}
	line := fmt.Sprintf("gate run %s: %s", run, judged)
	if r.resent > 0 {
		line += fmt.Sprintf("; %d unsent run(s) sent first", r.resent)
	}
	return line
}

func (r *recorder) warn(format string, args ...any) {
	r.warnings = append(r.warnings, fmt.Sprintf(format, args...))
}

// flush prints the warnings, if any, as one line.
func (r *recorder) flush() {
	if len(r.warnings) > 0 {
		line := strings.Join(r.warnings, "; ")
		line = strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ").Replace(line)
		fmt.Fprintln(r.env.Err, "engine gate record: "+line)
	}
}

func (r *recorder) now() time.Time {
	if r.env.Now != nil {
		return r.env.Now()
	}
	return time.Now()
}
