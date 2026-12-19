package ui

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

type reviewReadStub struct {
	calls []control.Request
	out   control.Response
	err   error
}

func (s *reviewReadStub) Call(_ context.Context, r control.Request) (control.Response, error) {
	s.calls = append(s.calls, r)
	return s.out, s.err
}

func TestDashboardReviewReads(t *testing.T) {
	now := time.Date(2026, 11, 20, 12, 30, 0, 0, time.UTC)
	round := control.ReviewRound{Round: 1, Report: "**Reviewed** <b>text</b>", Verdict: control.VerdictApproved}
	audit := control.ReviewAudit{Status: control.AuditUncovered}
	timeline := control.Timeline{Task: "t9", Events: []control.TimelineEvent{{Kind: "review", At: now}},
		Phases: []control.TimelinePhase{{Phase: "gap", From: now, To: now.Add(time.Minute)}}}
	filter := control.ReviewFilter{Repo: "r2", Plan: "p3", Model: "test-model", Since: now.Truncate(24 * time.Hour), Until: now.Truncate(24*time.Hour).AddDate(0, 0, 1)}
	metrics := control.ReviewMetrics{Tasks: 3, Rounds: 5, Filter: filter}
	for _, tc := range []struct {
		target string
		req    control.Request
		out    control.Response
		want   []string
	}{
		{"/api/tasks/t9/reviews", control.Request{Op: "reviews", ID: "t9"},
			control.Response{Reviews: []control.ReviewRound{round}, Audits: []control.ReviewAudit{audit}},
			[]string{"<strong>Reviewed</strong> &lt;b&gt;text&lt;/b&gt;", "APPROVED", "uncovered"}},
		{"/api/tasks/t9/timeline", control.Request{Op: "timeline", ID: "t9"}, control.Response{Timeline: &timeline},
			[]string{`"kind":"review"`, `"phase":"gap"`}},
		{"/api/review-metrics?repo=r2&plan=p3&model=test-model&since=2026-11-20&until=2026-11-21",
			control.Request{Op: "review-metrics", Filter: &filter}, control.Response{Metrics: &metrics},
			[]string{`"tasks":3`, `"rounds":5`}},
		{"/api/tasks/t9/reviews", control.Request{Op: "reviews", ID: "t9"}, control.Response{}, []string{`"rounds":[]`}},
	} {
		stub := &reviewReadStub{out: tc.out}
		d := newDashboard(stub)
		res, body := d.get(t, "GET", "localhost", tc.target)
		var env struct{ Data json.RawMessage }
		if err := json.Unmarshal([]byte(body), &env); err != nil {
			t.Fatal(err)
		}
		decoded := strings.NewReplacer(`\u003c`, "<", `\u003e`, ">", `\u0026`, "&").Replace(string(env.Data))
		for _, want := range tc.want {
			if res.StatusCode != 200 || !strings.Contains(decoded, want) {
				t.Errorf("%s: got %d %s, want %q", tc.target, res.StatusCode, decoded, want)
			}
		}
		if !reflect.DeepEqual(stub.calls, []control.Request{tc.req}) {
			t.Errorf("forwarded %+v, want %+v", stub.calls, tc.req)
		}
	}
}

func TestDashboardReviewReadErrors(t *testing.T) {
	for _, tc := range []struct {
		target string
		outErr error
		code   int
	}{
		{"/api/tasks/t9/timeline", nil, 502},
		{"/api/review-metrics", nil, 502},
		{"/api/tasks/t9/reviews", &control.Problem{Status: 404, Message: "unknown task"}, 404},
		{"/api/tasks/t9/timeline", errors.New("offline"), 502},
	} {
		res, body := newDashboard(&reviewReadStub{err: tc.outErr}).get(t, "GET", "localhost", tc.target)
		if res.StatusCode != tc.code || !strings.Contains(body, `"error":`) {
			t.Errorf("%s: got %d %s, want error %d", tc.target, res.StatusCode, body, tc.code)
		}
	}
}

func TestDashboardReviewRoutesRefuseWritesAndArchiveReads(t *testing.T) {
	stub := &reviewReadStub{}
	h := handler(newUpstream(stub, time.Now, nil), nil)
	for _, tc := range []struct {
		method, path string
		code         int
	}{
		{"POST", "/api/tasks/t9/reviews", 405},
		{"POST", "/api/tasks/t9/timeline", 405},
		{"POST", "/api/review-metrics", 405},
		{"GET", "/api/tasks/t9/archive", 404},
		{"GET", "/api/tasks/p9/reviews", 404},
		{"GET", "/api/tasks/p9/timeline", 404},
		{"GET", "/api/review-metrics?since=invalid", 400},
		{"GET", "/api/review-metrics?since=2026-11-21&until=2026-11-20", 400},
	} {
		req := httptest.NewRequest(tc.method, "http://localhost"+tc.path, strings.NewReader(`{"op":"review-submit"}`))
		req.Header.Set("Origin", "http://localhost")
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != tc.code {
			t.Errorf("%s %s returned %d, want %d", tc.method, tc.path, w.Code, tc.code)
		}
	}
	for _, op := range []string{"review-submit", "review-dispose", "archive-list", "archive-get", "archive-put"} {
		up := newUpstream(stub, time.Now, nil)
		if _, err := up.call(context.Background(), control.Request{Op: op, ID: "t9"}); err == nil {
			t.Errorf("dashboard allowed %s", op)
		}
	}
	if len(stub.calls) != 0 {
		t.Errorf("refused requests reached the control server: %+v", stub.calls)
	}
}
