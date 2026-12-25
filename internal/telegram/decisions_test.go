package telegram

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

// digestRig is a paired loop whose clock and decisions the test drives, in a
// zone where the server's morning is not UTC's.
type digestRig struct {
	t    *testing.T
	l    *Loop
	f    *botServer
	plan string
	now  time.Time
}

func newDigestRig(t *testing.T) *digestRig {
	t.Helper()
	l, f, plan := testLoop(t)
	r := &digestRig{t: t, l: l, f: f, plan: plan, now: time.Date(2026, 11, 7, 8, 0, 0, 0, time.FixedZone("server", 5*3600))}
	r.l.Service.Now = func() time.Time { return r.now }
	r.l.Service.StatusPass = func() control.StatusPass {
		return control.StatusPass{Fleet: control.HostStatus{At: r.now}}
	}
	r.set("pinned_status", "off")
	r.set("progress_times", "none")
	return r
}

func (r *digestRig) set(key, value string) {
	r.t.Helper()
	command(r.t, r.l.Service, control.Request{Op: control.OpReportSettingsChange, ReportSettings: map[string]string{key: value}})
}

// decide records a decision on a new question and is its number.
func (r *digestRig) decide(question, choice, undo string) int {
	r.t.Helper()
	q := command(r.t, r.l.Service, control.Request{Op: "ask", ID: r.plan, Body: question, Choices: []string{"yes", "no"}, Class: "product"}).Updates[0]
	return command(r.t, r.l.Service, control.Request{Op: "decide", ReplyTo: q.ID, Body: choice, DecisionWhy: "simple", Undo: undo}).Updates[0].ID
}

func (r *digestRig) at(day, hour, minute int) {
	r.now = time.Date(2026, 11, day, hour, minute, 0, 0, r.now.Location())
}

// digests runs a pass and returns the digests of decisions sent so far.
func (r *digestRig) digests() []string {
	r.t.Helper()
	if err := r.l.Reports(r.t.Context(), r.now); err != nil {
		r.t.Fatal(err)
	}
	return r.sent()
}

func (r *digestRig) sent() []string {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	var out []string
	for _, call := range r.f.calls["sendMessage"] {
		if text := plain(call["text"].(string)); strings.Contains(text, "taken for you") {
			if call["disable_notification"] != true {
				r.t.Error("the digest is audible")
			}
			out = append(out, text)
		}
	}
	return out
}

func TestTheDailyDigestOfDecisions(t *testing.T) {
	t.Parallel()
	r := newDigestRig(t)
	r.at(5, 12, 0)
	r.decide("Too old?", "yes", "edit")
	r.at(6, 23, 0)
	first := r.decide("Keep the <flag>?", "no", "revert one line")
	r.at(7, 8, 59)
	if got := r.digests(); len(got) != 0 {
		t.Fatalf("sent before nine: %q", got)
	}
	r.at(7, 9, 0)
	got := r.digests()
	if len(got) != 1 {
		t.Fatalf("at nine: %q", got)
	}
	for _, want := range []string{"1 decision taken for you", fmt.Sprintf("%d · %s Plan", first, r.plan), "Keep the <flag>?", "Decided: no (your assistant)",
		"To undo: revert one line", "engine overturn <number>", "https://dashboard.test"} {
		if !strings.Contains(got[0], want) {
			t.Errorf("no %q in:\n%s", want, got[0])
		}
	}
	if strings.Contains(got[0], "Too old?") {
		t.Error("the first digest covers more than a day")
	}
	r.at(7, 15, 0)
	second := r.decide("Rename it?", "yes", "edit")
	if got = r.digests(); len(got) != 1 {
		t.Fatalf("a second one that day: %q", got)
	}
	r.at(8, 11, 0) // the server was down at nine
	if got = r.digests(); len(got) != 2 || !strings.Contains(got[1], fmt.Sprint(second)) || strings.Contains(got[1], fmt.Sprintf("%d ·", first)) {
		t.Fatalf("the next day: %q", got)
	}
}

// A day with no decision, or only ones the operator already overturned,
// sends nothing; later ones wait for the next morning.
func TestNoDigestWithoutDecisions(t *testing.T) {
	t.Parallel()
	r := newDigestRig(t)
	r.at(7, 9, 0)
	if got := r.digests(); len(got) != 0 {
		t.Fatalf("with no decision: %q", got)
	}
	r.at(7, 10, 0)
	id := r.decide("Keep it?", "no", "edit")
	command(t, r.l.Service, control.Request{Op: "overturn", ReplyTo: id, Body: "Keep it"})
	if got := r.digests(); len(got) != 0 {
		t.Fatalf("the same day: %q", got)
	}
	r.at(8, 9, 0)
	if got := r.digests(); len(got) != 0 {
		t.Fatalf("with only an overturned one: %q", got)
	}
}

// A first digest with nothing from its day still starts the record there:
// the next one lists only what is new.
func TestAnEmptyFirstDigestLeavesOldDecisionsOut(t *testing.T) {
	t.Parallel()
	r := newDigestRig(t)
	r.at(3, 12, 0)
	r.decide("Too old?", "yes", "edit")
	r.at(7, 9, 0)
	if got := r.digests(); len(got) != 0 {
		t.Fatalf("with only an old one: %q", got)
	}
	r.at(7, 12, 0)
	r.decide("Rename it?", "yes", "edit")
	r.at(8, 9, 0)
	if got := r.digests(); len(got) != 1 || !strings.Contains(got[0], "Rename it?") || strings.Contains(got[0], "Too old?") {
		t.Fatalf("the next day: %q", got)
	}
}

func TestADigestOverTheLimitSaysWhatItLeavesOut(t *testing.T) {
	t.Parallel()
	r := newDigestRig(t)
	long := strings.Repeat("many `words` & more ", 40)
	var ids []int
	for range 30 {
		ids = append(ids, r.decide(long, long, long))
	}
	r.at(7, 9, 0)
	got := r.digests()
	if len(got) != 1 || units(got[0]) > MessageLimit {
		t.Fatalf("%d digests, the first %d characters", len(got), units(got[0]))
	}
	shown := strings.Count(got[0], "To undo:")
	if shown < 3 || !strings.Contains(got[0], fmt.Sprintf("%d more: engine decisions", 30-shown)) || !strings.Contains(got[0], fmt.Sprintf("%d ·", ids[29])) {
		t.Errorf("%d shown in:\n%s", shown, got[0])
	}
	if !strings.Contains(got[0], "engine overturn") || !strings.Contains(got[0], "30 decisions") {
		t.Error("the digest lost its title or footer")
	}
}

// A refusal, and a call that never connected, are retried the same day.
func TestADigestKnownUnsentIsRetried(t *testing.T) {
	t.Parallel()
	r := newDigestRig(t)
	r.decide("Keep it?", "no", "edit")
	r.at(7, 9, 0)
	base := r.l.Bot.BaseURL
	busy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = fmt.Fprint(w, `{"ok":false,"error_code":429}`)
	}))
	defer busy.Close()
	r.l.Bot.BaseURL = busy.URL
	if err := r.l.Reports(t.Context(), r.now); err == nil {
		t.Fatal("a refused send passed")
	}
	gone := httptest.NewServer(http.NotFoundHandler())
	gone.Close()
	r.l.Bot.BaseURL = gone.URL
	if err := r.l.Reports(t.Context(), r.now); err == nil || strings.Contains(err.Error(), "token") {
		t.Fatalf("with Telegram unreachable: %v", err)
	}
	r.l.Bot.BaseURL = base
	if got := r.digests(); len(got) != 1 || strings.Contains(got[0], "may not have arrived") {
		t.Fatalf("after the retries: %q", got)
	}
	if got := r.digests(); len(got) != 1 {
		t.Fatalf("sent again: %q", got)
	}
}

// A send whose reply is lost may have arrived, as may one a restart cut off:
// neither is ever sent again, and the next digest says one may be missing.
func TestADigestThatMayHaveArrivedIsNotSentTwice(t *testing.T) {
	t.Parallel()
	for name, reply := range map[string]http.HandlerFunc{
		"no reply": func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) },
		"a gateway's": func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = fmt.Fprint(w, `{"ok":false,"error_code":502}`)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			unknownDigest(t, reply)
		})
	}
}

// unknownDigest sends a digest that gets reply, which does not say whether
// it arrived, and follows the next days'.
func unknownDigest(t *testing.T, reply http.HandlerFunc) {
	t.Helper()
	r := newDigestRig(t)
	first := r.decide("Keep it?", "no", "edit")
	r.at(7, 9, 0)
	base := r.l.Bot.BaseURL
	var lost atomic.Int32
	drop := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		lost.Add(1)
		reply(w, q)
	}))
	defer drop.Close()
	r.l.Bot.BaseURL = drop.URL
	if err := r.l.Reports(t.Context(), r.now); err == nil {
		t.Fatal("a lost reply passed")
	}
	r.l.Bot.BaseURL = base
	// A new loop on the same store is the server restarted.
	r.l = &Loop{Service: r.l.Service, Bot: r.l.Bot, Chat: r.l.Chat, Dashboard: r.l.Dashboard}
	if got := r.digests(); len(got) != 0 || lost.Load() != 1 {
		t.Fatalf("sent again: %q, %d lost", got, lost.Load())
	}
	r.at(8, 9, 0)
	if got := r.digests(); len(got) != 0 {
		t.Fatalf("with nothing new: %q", got)
	}
	r.decide("Rename it?", "yes", "edit")
	r.at(9, 9, 0)
	got := r.digests()
	if len(got) != 1 || strings.Contains(got[0], fmt.Sprintf("%d ·", first)) || !strings.Contains(got[0], "may not have arrived") {
		t.Fatalf("the next digest: %q", got)
	}
	r.decide("Move it?", "yes", "edit")
	r.at(10, 9, 0)
	if got = r.digests(); len(got) != 2 || strings.Contains(got[1], "may not have arrived") {
		t.Fatalf("the one after: %q", got)
	}
}
