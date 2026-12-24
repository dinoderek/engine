package ui

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

func TestTheProgressRouteForwardsItsPeriod(t *testing.T) {
	report := control.ProgressReport{Totals: control.ProgressTotals{Finished: 3}}
	since, until := time.Date(2026, 11, 6, 9, 0, 0, 0, time.UTC), time.Date(2026, 11, 7, 9, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		target string
		want   control.Request
	}{
		{"/api/progress", control.Request{Op: control.OpProgress}},
		{"/api/progress?since=2026-11-06T10:00:00%2B01:00&until=2026-11-07T09:00:00.000Z", control.Request{Op: control.OpProgress, Since: since, Until: until}},
		{"/api/progress?since=2026-11-06", control.Request{Op: control.OpProgress, Since: since.Truncate(24 * time.Hour)}},
	} {
		stub := &reviewReadStub{out: control.Response{Progress: &report}}
		res, body := newDashboard(stub).get(t, "GET", "localhost", tc.target)
		if res.StatusCode != 200 || !strings.Contains(body, `"finished":3`) || !reflect.DeepEqual(stub.calls, []control.Request{tc.want}) {
			t.Errorf("%s: %d %s, forwarded %+v", tc.target, res.StatusCode, body, stub.calls)
		}
	}
	stub := &reviewReadStub{out: control.Response{Progress: &report}}
	before := time.Now()
	newDashboard(stub).get(t, "GET", "localhost", "/api/progress?since=6h")
	if len(stub.calls) != 1 || stub.calls[0].Since.IsZero() || stub.calls[0].Since.After(before) {
		t.Errorf("an age was forwarded as %+v", stub.calls)
	}
}

func TestTheProgressRouteReportsFailures(t *testing.T) {
	for _, tc := range []struct {
		target string
		err    error
		code   int
	}{
		{"/api/progress?since=soon", nil, 400},
		{"/api/progress?until=7", nil, 400},
		{"/api/progress", nil, 502}, // an answer without a report
		{"/api/progress", &control.Problem{Status: 400, Message: "too long"}, 400},
		{"/api/progress", errors.New("offline"), 502},
	} {
		res, body := newDashboard(&reviewReadStub{err: tc.err}).get(t, "GET", "localhost", tc.target)
		if res.StatusCode != tc.code || !strings.Contains(body, `"error":`) {
			t.Errorf("%s with %v: %d %s, want %d", tc.target, tc.err, res.StatusCode, body, tc.code)
		}
	}
}
