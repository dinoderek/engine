package telegram

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// through has the next sends answered by reply, until the returned restore.
func (r *digestRig) through(reply http.HandlerFunc) (restore func()) {
	base := r.l.Bot.BaseURL
	server := httptest.NewServer(reply)
	r.l.Bot.BaseURL = server.URL
	return func() { server.Close(); r.l.Bot.BaseURL = base }
}

func refuses(code int) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(code)
		_, _ = fmt.Fprintf(w, `{"ok":false,"error_code":%d}`, code)
	}
}

func TestARefusedReportIsRetriedWithItsDecisions(t *testing.T) {
	t.Parallel()
	r := newReportRig(t, "09:00")
	r.happens("One")
	r.decide("Keep it?", "no", "edit")
	r.at(7, 9, 0)
	restore := r.through(refuses(http.StatusTooManyRequests))
	if err := r.l.Reports(t.Context(), r.now); err == nil {
		t.Fatal("a refused send passed")
	}
	restore()
	r.at(7, 9, 1)
	n := r.expect("the retry", 0, "One | 1 decision taken for you | Keep it?")
	r.expect("after it", n)
}

// A report whose reply is lost may have arrived: it is not sent again, the
// next covers its time too, and says that decisions may be missing.
func TestAReportThatMayHaveArrivedIsNotRepeated(t *testing.T) {
	t.Parallel()
	r := newReportRig(t, "09:00")
	r.happens("One")
	r.decide("Keep it?", "no", "edit")
	r.at(7, 9, 0)
	restore := r.through(func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) })
	if err := r.l.Reports(t.Context(), r.now); err == nil {
		t.Fatal("a lost reply passed")
	}
	restore()
	r.restart()
	n := r.expect("the next pass", 0)
	r.at(7, 12, 0)
	r.happens("Two")
	r.decide("Rename it?", "yes", "edit")
	r.at(8, 9, 0)
	n = r.expect("the next day", n, "One | Two | 1 decision taken for you | Rename it? | may not have arrived")
	r.happens("Three")
	r.decide("Move it?", "yes", "edit")
	r.at(9, 9, 0)
	if r.expect("the day after", n, "Last 24 h | Three | Move it?"); strings.Contains(r.reports()[n].text, "may not have arrived") {
		t.Error("it still says a digest may be missing")
	}
}

// The decisions alone are refused after their report went: they are owed
// still, and the report is not repeated.
func TestDecisionsRefusedAloneAreRetriedAlone(t *testing.T) {
	t.Parallel()
	r := newReportRig(t, "09:00")
	r.decide("Keep it?", "no", "edit")
	r.at(7, 9, 0)
	restore := r.through(refuses(http.StatusBadRequest))
	if err := r.l.Reports(t.Context(), r.now); err == nil {
		t.Fatal("a refused send passed")
	}
	restore()
	r.happens("One")
	n := r.expect("the retry", 0, "1 decision taken for you | Keep it?")
	r.expect("after it", n)
}

// stopping cancels a context as each reply arrives.
type stopping struct {
	next   http.RoundTripper
	cancel func()
}

func (s stopping) RoundTrip(q *http.Request) (*http.Response, error) {
	resp, err := s.next.RoundTrip(q)
	if err == nil {
		var body []byte
		body, err = io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		resp.Body = io.NopCloser(bytes.NewReader(body))
	}
	s.cancel()
	return resp, err
}

// A server stopped as Telegram's reply arrives still keeps what it said: a
// refused report is owed, and one that arrived is known to have.
func TestAStopDuringASendKeepsItsOutcome(t *testing.T) {
	t.Parallel()
	for _, refused := range []bool{true, false} {
		r := newReportRig(t, "09:00")
		r.happens("One")
		r.decide("Keep it?", "no", "edit")
		r.at(7, 9, 0)
		restore := func() {}
		if refused {
			restore = r.through(refuses(http.StatusTooManyRequests))
		}
		ctx, cancel := context.WithCancel(t.Context())
		client := r.l.Bot.HTTP
		r.l.Bot.HTTP = &http.Client{Transport: stopping{client.Transport, cancel}}
		if err := r.l.Reports(ctx, r.now); refused && err == nil {
			t.Fatal("a refused send passed")
		}
		restore()
		r.l.Bot.HTTP = client
		r.restart()
		if refused {
			r.expect("the retry", 0, "One | Keep it?")
			continue
		}
		n := r.expect("after the restart", 1)
		r.decide("Rename it?", "yes", "edit")
		r.at(8, 9, 0)
		if r.expect("the next day", n, "Rename it?"); strings.Contains(r.reports()[n].text, "may not have arrived") {
			t.Error("a digest that arrived is said to be missing")
		}
	}
}

// A connection that never opens before the call times out is one Telegram
// never got, so the report is retried.
func TestAConnectionThatTimesOutNeverReachedTelegram(t *testing.T) {
	t.Parallel()
	hangs := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}}
	b := Bot{Token: "SECRET", BaseURL: "http://telegram.test", HTTP: &http.Client{Transport: hangs, Timeout: 20 * time.Millisecond}}
	if err := b.call(t.Context(), "sendMessage", nil, nil); !errors.Is(err, errUnreached) {
		t.Errorf("got %v", err)
	}
}
