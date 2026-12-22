package control

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/gate"
)

func readOf(repo, run string) Request {
	return Request{Op: OpObservationRead, ID: repo, Body: run}
}

// denied sends r as a and wants a refusal with want's status and reason,
// whose message it returns.
func denied(t *testing.T, s Service, a Actor, r Request, want Problem) string {
	t.Helper()
	r.Key = Secret()
	out, err := s.Execute(a, r)
	var p *Problem
	if !errors.As(err, &p) || p.Status != want.Status || p.Reason != want.Reason || out.Observed != nil {
		t.Fatalf("%q of %q: got %v, want HTTP %d %s", r.Body, r.ID, err, want.Status, want.Reason)
	}
	return p.Message
}

// attached is a run the worker submitted, failed when its lane did, with n
// observations kept of it.
func (w observedWorld) attached(t *testing.T, run string, n int) ObservationUpload {
	t.Helper()
	up := w.submitted(t, run, n)
	call(t, w.Service, w.worker, uploadOf(up))
	return up
}

// path is the file kept for run.
func (w observedWorld) path(t *testing.T, run string) string {
	t.Helper()
	var stored StoredGateRun
	if err := w.Store.Read(bg, func(tx *Tx) error {
		stored, _ = tx.GateRunOf(w.repo.ID, run)
		return tx.Err()
	}); err != nil {
		t.Fatal(err)
	}
	entry, _ := cachedRunOf(w.repo.ID, run, stored.Stored, 0)
	return filepath.Join(w.Store.ObservationDir(), entry.name)
}

// The operator reads a run's payload as kept, with the run's own facts and
// what the cache holds, by the repository's ID or slug. The attempt having
// ended and the run having failed do not matter, and the read changes neither
// the database nor the cache, not even what a crash left there.
func TestTheOperatorReadsObservationsBack(t *testing.T) {
	t.Parallel()
	w := newObservedWorld(t)
	stored := *w.now
	rec := gateRecord("failed", stored.Add(-time.Minute))
	rec.Run.Result, rec.Lanes[1].Result, rec.Run.Dirty = gate.Fail, gate.Fail, true
	call(t, w.Service, w.worker, Request{Op: "gate-submit", Body: encoded(t, rec)})
	up := ObservationUpload{Repo: "owner/demo", Run: "failed", Attempt: w.worker.Attempt, Host: rec.Run.Host, Started: rec.Run.Started, Payload: payload(t, "failed", 3)}
	call(t, w.Service, w.worker, uploadOf(up))
	*w.now = stored.Add(time.Minute)
	w.attached(t, "later", 1)
	w.end(t)
	dir := w.Store.ObservationDir()
	if err := os.WriteFile(filepath.Join(dir, ".staged-"+strings.Repeat("a", 32)), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "not-ours"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	before, names := rows(t, w.Service), fmt.Sprint(kept(t, w.Service))
	*w.now = stored.Add(13 * day)
	for _, repo := range []string{w.repo.ID, "owner/demo"} {
		got := call(t, w.Service, op, readOf(repo, "failed")).Observed
		if got == nil || !bytes.Equal(got.Payload, up.Payload) {
			t.Fatalf("%s: read %+v", repo, got)
		}
		want := ObservationUsage{Files: 3, Bytes: 3 * oneBlock, Limit: 1 << 30, RepoBytes: 2 * oneBlock, RepoLimit: 512 << 20, Oldest: stored}
		if got.Cache == nil || *got.Cache != want {
			t.Errorf("%s: the cache holds %+v, want %+v", repo, got.Cache, want)
		}
		got.Payload, got.Cache = nil, nil
		if facts := Encode(got); facts != Encode(ObservedRun{Repo: w.repo.ID, Run: "failed", Task: w.task.ID, Attempt: w.worker.Attempt, Host: "mac", Commit: "c27abec",
			Dirty: true, Started: rec.Run.Started, Seconds: 84.2, Result: gate.Fail, Stored: stored, Expires: stored.Add(14 * day)}) {
			t.Errorf("%s: facts %s", repo, facts)
		}
	}
	if after := rows(t, w.Service); after != before || fmt.Sprint(kept(t, w.Service)) != names {
		t.Errorf("the read changed the store or the cache: %v, want %s", kept(t, w.Service), names)
	}
}

// Only the operator reads, and only a stored run of the repository named:
// an execution is refused its own run.
func TestObservationsAreReadByTheOperatorAlone(t *testing.T) {
	t.Parallel()
	w := newObservedWorld(t)
	w.attached(t, "run-1", 1)
	second := *call(t, w.Service, op, Request{Op: "create", Item: Item{Kind: "repo", Title: "Second", Slug: "owner/second", Remote: "git@example.test:owner/second.git"}}).Item
	extra, limited := readOf("r1", "run-1"), readOf("r1", "run-1")
	extra.State, limited.Limit = "x", 5
	for name, c := range map[string]struct {
		as     Actor
		r      Request
		status int
	}{
		"its own execution":     {w.worker, readOf("r1", "run-1"), 403},
		"the coordinator":       {Actor{Name: "coordinator", Role: "coordinator"}, readOf("r1", "run-1"), 403},
		"an unknown repository": {op, readOf("owner/none", "run-1"), 404},
		"another repository":    {op, readOf(second.ID, "run-1"), 404},
		"no repository's ID":    {op, readOf(w.task.ID, "run-1"), 404},
		"an unknown run":        {op, readOf("r1", "run-2"), 404},
		"no repository":         {op, readOf("", "run-1"), 400},
		"no run":                {op, readOf("r1", ""), 400},
		"a long run":            {op, readOf("r1", strings.Repeat("x", 201)), 400},
		"another field":         {op, extra, 400},
		"a limit":               {op, limited, 400},
	} {
		t.Run(name, func(t *testing.T) { denied(t, w.Service, c.as, c.r, Problem{Status: c.status}) })
	}
	c, _ := gateServer(t, w.Service)
	for token, status := range map[string]int{w.token: 403, Secret(): 401} {
		_, err := Client{URL: c.URL, Token: token}.Observations(context.Background(), "r1", "run-1")
		if p, ok := errors.AsType[*Problem](err); !ok || p.Status != status {
			t.Errorf("over HTTP: %v, want HTTP %d", err, status)
		}
	}
}

// A run without observations says so, never that it had no tests, and names
// a cause only when the run's own record shows it.
func TestMissingObservationsAreUnavailable(t *testing.T) {
	t.Parallel()
	w := newObservedWorld(t)
	none := func(run, says string) {
		t.Helper()
		if got := denied(t, w.Service, op, readOf("r1", run), Problem{Status: 404, Reason: ReasonObservationsUnavailable}); !strings.Contains(got, says) {
			t.Errorf("%s: %q lacks %q", run, got, says)
		}
	}
	const unknown = "holds no observations of this run, which does not mean"
	stored := *w.now
	w.submitted(t, "never", 1)
	none("never", unknown) // there is no directory at all
	call(t, w.Service, op, Request{Op: "gate-submit", Body: encoded(t, gateRecord("operators", stored.Add(-2*time.Minute)))})
	none("operators", "no execution submitted this run")
	w.attached(t, "run-1", 1)
	none("never", unknown)
	path := w.path(t, "run-1")
	*w.now = stored.Add(14*day - time.Nanosecond)
	call(t, w.Service, op, readOf("r1", "run-1"))
	*w.now = stored.Add(14 * day)
	none("run-1", "stored over 14 days ago")
	if _, err := os.Stat(path); err != nil {
		t.Errorf("the read swept the expired file: %v", err)
	}
	*w.now = stored
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	none("run-1", unknown)
}

// What is kept but not the run's whole payload is refused, and the log alone
// says more.
func TestDamagedObservationsAreRefused(t *testing.T) {
	t.Parallel()
	w := newObservedWorld(t)
	var logged strings.Builder
	w.Logf = func(f string, args ...any) { fmt.Fprintf(&logged, f+"\n", args...) }
	good := w.attached(t, "run-1", 3).Payload
	path := w.path(t, "run-1")
	for name, c := range map[string]struct {
		data   []byte
		mode   os.FileMode
		status int
		reason string
	}{
		"empty":           {nil, 0o600, 500, ReasonObservationsInvalid},
		"truncated":       {good[:len(good)-9], 0o600, 500, ReasonObservationsInvalid},
		"a flipped byte":  {append(bytes.Clone(good[:len(good)/2]), append([]byte{good[len(good)/2] ^ 1}, good[len(good)/2+1:]...)...), 0o600, 500, ReasonObservationsInvalid},
		"another run":     {payload(t, "run-2", 3), 0o600, 500, ReasonObservationsInvalid},
		"another lane":    {regzipped(t, good, func(s string) string { return strings.Replace(s, `"lint"`, `"race"`, 1) }), 0o600, 500, ReasonObservationsInvalid},
		"no end":          {regzipped(t, good, func(s string) string { return s[:strings.Index(s, `{"kind":"end"`)] }), 0o600, 500, ReasonObservationsInvalid},
		"a later version": {regzipped(t, good, func(s string) string { return strings.Replace(s, `"version":1`, `"version":2`, 1) }), 0o600, 501, ReasonObservationsUnsupported},
		"open to others":  {good, 0o644, 503, ReasonObservationsUnavailable},
		"too large":       {make([]byte, gate.MaxObservationCompressed+1), 0o600, 503, ReasonObservationsUnavailable},
	} {
		if err := errors.Join(os.Remove(path), os.WriteFile(path, c.data, 0o600), os.Chmod(path, c.mode)); err != nil {
			t.Fatal(err)
		}
		if got := denied(t, w.Service, op, readOf("r1", "run-1"), Problem{Status: c.status, Reason: c.reason}); strings.Contains(got, w.Store.ObservationDir()) || strings.Contains(got, "lint") {
			t.Errorf("%s: the refusal says %q", name, got)
		}
	}
	for _, says := range []string{"observations of gate run run-1 are not its own or not whole", "read observations of gate run run-1: not a private"} {
		if !strings.Contains(logged.String(), says) {
			t.Errorf("the log lacks %q:\n%s", says, logged.String())
		}
	}
	if err := errors.Join(os.Remove(path), os.WriteFile(path, good, 0o600)); err != nil {
		t.Fatal(err)
	}
	call(t, w.Service, op, readOf("r1", "run-1"))
}

// A read racing evictions gets the whole payload or none.
func TestAReadRacingEvictionIsWholeOrNothing(t *testing.T) {
	t.Parallel()
	w := newObservedWorld(t)
	lim := defaultObservationLimits
	lim.files = 1
	w.observationCaps = &lim
	first, second := w.submitted(t, "run-1", 500), w.submitted(t, "run-2", 500)
	call(t, w.Service, w.worker, uploadOf(first))
	stop := make(chan struct{})
	var writer sync.WaitGroup
	writer.Go(func() {
		for {
			select {
			case <-stop:
				return
			default:
			}
			for _, up := range []ObservationUpload{second, first} { // each evicts the other
				if _, err := w.Execute(w.worker, uploadOf(up)); err != nil {
					t.Error(err)
				}
			}
		}
	})
	for range 200 {
		out, err := w.Execute(op, readOf("r1", "run-1"))
		if p, ok := errors.AsType[*Problem](err); err != nil && (!ok || p.Reason != ReasonObservationsUnavailable || p.Status != 404) {
			t.Errorf("read: %v", err)
		}
		if err == nil && !bytes.Equal(out.Observed.Payload, first.Payload) {
			t.Errorf("read %d bytes of %d", len(out.Observed.Payload), len(first.Payload))
		}
	}
	close(stop)
	writer.Wait()
}

// Over HTTP a payload past the ordinary reply limit arrives whole, through
// this read's client method alone.
func TestTheReadsReplyLimitIsItsOwn(t *testing.T) {
	t.Parallel()
	w := newObservedWorld(t)
	up := w.attached(t, "big", 63_000)
	if len(up.Payload) <= maxBody {
		t.Fatalf("%d bytes do not pass the ordinary limit", len(up.Payload))
	}
	c, _ := gateServer(t, w.Service)
	got, err := c.Observations(context.Background(), "owner/demo", "big")
	if err != nil || !bytes.Equal(got.Payload, up.Payload) {
		t.Fatalf("read %d bytes of %d: %v", len(got.Payload), len(up.Payload), err)
	}
	if _, err = c.Call(context.Background(), readOf("r1", "big")); err == nil {
		t.Error("an ordinary call read a reply over its limit")
	}
}

// The server checks and sends two at once and refuses the next, while other
// operations go on; a place is given back when its reply has been sent.
func TestReadsAreBoundedInFlight(t *testing.T) {
	t.Parallel()
	w := newObservedWorld(t)
	w.attached(t, "run-1", 1)
	token := Secret()
	handler := Handler(w.Service, token, t.Logf)
	ask := func(r Request, out http.ResponseWriter) {
		req := httptest.NewRequest(http.MethodPost, "/v1/command", strings.NewReader(Encode(r)))
		req.Header.Set("Authorization", "Bearer "+token)
		handler.ServeHTTP(out, req)
	}
	status := func(r Request) int {
		rec := httptest.NewRecorder()
		ask(r, rec)
		return rec.Code
	}
	release := make(chan struct{})
	var held sync.WaitGroup
	for range maxObservationReads {
		slow := &heldReply{ResponseRecorder: httptest.NewRecorder(), writing: make(chan struct{}), release: release}
		held.Go(func() { ask(readOf("r1", "run-1"), slow) })
		<-slow.writing
	}
	if got := status(readOf("r1", "run-1")); got != 503 {
		t.Errorf("one more read: HTTP %d, want 503", got)
	}
	if got := status(Request{Op: "list"}); got != 200 {
		t.Errorf("another operation: HTTP %d", got)
	}
	close(release)
	held.Wait()
	if got := status(readOf("r1", "run-1")); got != 200 {
		t.Errorf("after they were sent: HTTP %d", got)
	}
}

// heldReply is a client that takes no reply until release closes.
type heldReply struct {
	*httptest.ResponseRecorder
	writing, release chan struct{}
	once             sync.Once
}

func (h *heldReply) Write(b []byte) (int, error) {
	h.once.Do(func() { close(h.writing) })
	<-h.release
	return h.ResponseRecorder.Write(b)
}

// The client tells an older server, a reply that was cut short and one that
// holds nothing apart from a run with nothing kept.
func TestTheClientNamesWhatItCannotRead(t *testing.T) {
	t.Parallel()
	w := newObservedWorld(t)
	w.attached(t, "run-1", 1)
	c, server := gateServer(t, w.Service)
	// older passes requests on under a name no server knows, as one without
	// the operation takes it.
	older := httptest.NewServer(http.HandlerFunc(func(out http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		body = bytes.Replace(body, []byte(OpObservationRead), []byte("gate-observations-later"), 1)
		req := httptest.NewRequest(http.MethodPost, "/v1/command", bytes.NewReader(body))
		req.Header = r.Header
		server.Config.Handler.ServeHTTP(out, req)
	}))
	t.Cleanup(older.Close)
	_, err := Client{URL: older.URL, Token: c.Token}.Observations(context.Background(), "r1", "run-1")
	if p, ok := errors.AsType[*Problem](err); !ok || p.Reason != ReasonObservationsUnsupported || !strings.Contains(p.Message, "older than this command") {
		t.Errorf("an older server: %v", err)
	}
	whole := Encode(call(t, w.Service, op, readOf("r1", "run-1")))
	for says, body := range map[string]string{"unexpected EOF": whole[:len(whole)-10], "holds no observations": `{}`} {
		short := httptest.NewServer(http.HandlerFunc(func(out http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(out, body) }))
		t.Cleanup(short.Close)
		if _, err := (Client{URL: short.URL}).Observations(context.Background(), "r1", "run-1"); err == nil || !strings.Contains(err.Error(), says) {
			t.Errorf("want %q: %v", says, err)
		}
	}
	if _, err := (Client{URL: "ftp://x"}).Observations(context.Background(), "r1", "run-1"); err == nil {
		t.Error("an unsupported URL was used")
	}
}

// A cache too full to look over once says so, and one it cannot look over
// costs the read nothing but that.
func TestTheUsageIsBounded(t *testing.T) {
	t.Parallel()
	c := newCache(t)
	mustKeep(t, c, admit("r1", "a", time.Hour))
	for i := range observationScan {
		if err := os.WriteFile(filepath.Join(c.dir, fmt.Sprintf("other-%d", i)), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if u, err := c.usage("r1", small); err != nil || !u.Partial {
		t.Errorf("over the scan's bound: %+v, %v", u, err)
	}
	if _, err := newCache(t).usage("r1", small); err == nil {
		t.Error("no directory has a usage")
	}
	var u ObservationUsage
	if err := json.Unmarshal([]byte(Encode(ObservationUsage{})), &u); err != nil || strings.Contains(Encode(u), "oldest") {
		t.Errorf("an empty cache names an oldest run: %s", Encode(u))
	}
}
