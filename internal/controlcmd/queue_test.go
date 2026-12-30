package controlcmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

// queueFixture is the snapshot that the shared renderer's golden page shows.
func queueFixture(t *testing.T) (q control.FleetQueue) {
	t.Helper()
	raw, err := os.ReadFile("../queueview/testdata/queue.json")
	if err == nil {
		err = json.Unmarshal(raw, &q)
	}
	if err != nil {
		t.Fatal(err)
	}
	return q
}

// queueServer answers fleet-queue reads with queueFixture, after the given
// statuses, and keeps the hosts asked for.
func queueServer(t *testing.T, statuses ...int) (Env, *[]string) {
	t.Helper()
	var asked []string
	q := queueFixture(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req control.Request
		_ = json.NewDecoder(r.Body).Decode(&req)
		asked = append(asked, req.Op+" "+req.ID)
		status := 200
		if len(statuses) > 0 {
			status, statuses = statuses[0], statuses[1:]
		}
		if status != 200 {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"error":"no such thing"}`))
			return
		}
		_ = json.NewEncoder(w).Encode(control.Response{FleetQueue: &q})
	}))
	t.Cleanup(server.Close)
	return Env{In: strings.NewReader(""), Out: &bytes.Buffer{}, Err: &bytes.Buffer{}, Home: t.TempDir(), Getenv: func(string) string { return "" },
		Client: &control.Client{URL: server.URL, Token: control.Secret()}}, &asked
}

func printed(e Env) (out, errs string) {
	return e.Out.(*bytes.Buffer).String(), e.Err.(*bytes.Buffer).String()
}

func TestQueueCommand(t *testing.T) {
	t.Parallel()
	e, asked := queueServer(t)
	code := Main([]string{"queue", "--host", "mac", "--json"}, e)
	out, errs := printed(e)
	var got control.FleetQueue
	if err := json.Unmarshal([]byte(out), &got); code != 0 || err != nil || !reflect.DeepEqual(got, queueFixture(t)) || (*asked)[0] != "fleet-queue mac" {
		t.Fatalf("exit %d, %v, asked %v, %s", code, err, *asked, errs)
	}
	e, _ = queueServer(t)
	if code = Main([]string{"queue"}, e); code != 0 || !strings.HasPrefix(e.Out.(*bytes.Buffer).String(), "Queue · ") {
		t.Fatalf("exit %d, %s", code, e.Out)
	}
	e, _ = queueServer(t, 404)
	code = Main([]string{"queue", "--host", "nowhere"}, e)
	if out, errs = printed(e); code != 1 || out != "" || !strings.Contains(errs, "no such thing") {
		t.Fatalf("an unknown host: exit %d, %q, %q", code, out, errs)
	}
	for _, args := range [][]string{{"queue", "extra"}, {"queue", "--host"}, {"queue", "--host", ""}, {"queue", "--every", "1s"}} {
		e, asked = queueServer(t)
		if code = Main(args, e); code != 2 || len(*asked) != 0 || !strings.Contains(e.Err.(*bytes.Buffer).String(), "usage: engine queue") {
			t.Errorf("%v: exit %d, %s", args, code, e.Err)
		}
	}
	e, _ = queueServer(t)
	if code = Main([]string{"queue", "--help"}, e); code != 0 || !strings.Contains(e.Out.(*bytes.Buffer).String(), "--watch") {
		t.Errorf("--help: exit %d, %s", code, e.Out)
	}
}

// watching runs a watch that is interrupted at its nth wait.
func watching(t *testing.T, e Env, n int, args ...string) (code int, waits []time.Duration) {
	t.Helper()
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	e.Context, e.Retry = ctx, &Retry{Now: func() time.Time { return now }, Sleep: func(ctx context.Context, d time.Duration) error {
		if waits = append(waits, d); len(waits) == n {
			stop()
		}
		return ctx.Err()
	}}
	return Main(append([]string{"queue", "--watch"}, args...), e), waits
}

// A watch waits between snapshots, prints one JSON object a line, and its
// interruption is a clean end.
func TestQueueWatch(t *testing.T) {
	t.Parallel()
	e, asked := queueServer(t)
	code, waits := watching(t, e, 3, "--json")
	out, errs := printed(e)
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if code != 0 || errs != "" || len(lines) != 3 || len(*asked) != 3 || !reflect.DeepEqual(waits, []time.Duration{watchEvery, watchEvery, watchEvery}) {
		t.Fatalf("exit %d, %d lines, waits %v, %s", code, len(lines), waits, errs)
	}
	for _, line := range lines {
		var q control.FleetQueue
		if err := json.Unmarshal([]byte(line), &q); err != nil || !reflect.DeepEqual(q, queueFixture(t)) {
			t.Fatalf("%v in %s", err, line)
		}
	}
	e, _ = queueServer(t)
	if code, _ = watching(t, e, 2); code != 0 || strings.Count(e.Out.(*bytes.Buffer).String(), "Queue · ") != 2 {
		t.Fatalf("text: exit %d, %s", code, e.Out)
	}
}

func TestQueueWatchFailures(t *testing.T) {
	t.Parallel()
	e, _ := queueServer(t, 200, 503, 503, 503, 503) // each call tries twice
	code, waits := watching(t, e, 4, "--json")
	out, errs := printed(e)
	if code != 0 || len(waits) != 4 || strings.Count(out, "\n") != 2 || strings.Count(errs, "last snapshot stands") != 1 {
		t.Fatalf("a server that comes back: exit %d, waits %v, %d lines, %s", code, waits, strings.Count(out, "\n"), errs)
	}
	for name, c := range map[string]struct {
		statuses []int
		waits    int
	}{"at first": {[]int{403}, 0}, "down at first": {[]int{503, 503}, 0}, "later": {[]int{200, 404}, 1}} {
		e, _ = queueServer(t, c.statuses...)
		if code, waits = watching(t, e, 9); code != 1 || len(waits) != c.waits {
			t.Errorf("%s: exit %d after %d waits", name, code, len(waits))
		}
	}
	e, _ = queueServer(t)

	e.Out = brokenWriter{}
	if code, _ = watching(t, e, 9); code != 1 {
		t.Errorf("a closed output: exit %d", code)
	}
}

type brokenWriter struct{}

func (brokenWriter) Write([]byte) (int, error) { return 0, errors.New("closed") }
