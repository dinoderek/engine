package ui

import (
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
)

func TestReportSettingsRouteReadsAndChangesThem(t *testing.T) {
	t.Parallel()
	now := control.ReportSettings{Notifications: "actions", PlanMessages: "plan", Quiet: "none", ProgressTimes: "09:00", StatusTimes: "none", PinnedStatus: "on"}
	c := &recorder{reply: func(r control.Request) (control.Response, error) {
		switch r.ReportSettings["quiet"] {
		case "late":
			return control.Response{}, &control.Problem{Status: 400, Message: "quiet is HH:MM-HH:MM or none"}
		case "nothing":
			return control.Response{}, nil
		}
		return control.Response{ReportSettings: &now}, nil
	}}
	h := newWriter(c)
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest("GET", "http://"+dashHost+"/api/report-settings", nil))
	if rr.Code != 200 || !strings.Contains(rr.Body.String(), `"progress_times":"09:00"`) {
		t.Fatalf("read: %d %s", rr.Code, rr.Body)
	}
	const path, body = "/api/report-settings", `{"key":"save","settings":{"quiet":"22:00-07:00","pinned_status":"off"}}`
	jsonBody := "application/json"
	for name, bad := range map[string]struct {
		a      attempt
		body   string
		status int
	}{
		"another origin": {attempt{dashHost, "https://elsewhere.test", jsonBody}, body, http.StatusForbidden},
		"no origin":      {attempt{dashHost, "", jsonBody}, body, http.StatusForbidden},
		"a form post":    {attempt{dashHost, "https://" + dashHost, "text/plain"}, body, http.StatusUnsupportedMediaType},
		"no key":         {attempt{dashHost, "https://" + dashHost, jsonBody}, `{"settings":{"quiet":"none"}}`, http.StatusBadRequest},
		"another field":  {attempt{dashHost, "https://" + dashHost, jsonBody}, `{"key":"k","settings":{},"body":"x"}`, http.StatusBadRequest},
		"a wrong type":   {attempt{dashHost, "https://" + dashHost, jsonBody}, `{"key":"k","settings":{"quiet":5}}`, http.StatusBadRequest},
	} {
		if res, _ := post(t, h, bad.a, path, bad.body); res.StatusCode != bad.status {
			t.Errorf("%s: %d, want %d", name, res.StatusCode, bad.status)
		}
	}
	res, env := send(t, h, path, body)
	if raw, _ := json.Marshal(env.Data); res.StatusCode != 200 || !strings.Contains(string(raw), `"pinned_status":"on"`) {
		t.Fatalf("write: %d %+v", res.StatusCode, env)
	}
	if res, env = send(t, h, path, `{"key":"b","settings":{"quiet":"late"}}`); res.StatusCode != http.StatusBadRequest || !strings.Contains(env.Error, "HH:MM-HH:MM") {
		t.Errorf("a refused value: %d %+v", res.StatusCode, env)
	}
	got := c.sent()
	if len(got) != 3 || got[0].Op != control.OpReportSettings || got[1].Op != control.OpReportSettingsChange || got[1].Key != "save" ||
		!maps.Equal(got[1].ReportSettings, map[string]string{"quiet": "22:00-07:00", "pinned_status": "off"}) {
		t.Errorf("forwarded %+v", got)
	}
}
