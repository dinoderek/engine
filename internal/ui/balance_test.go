package ui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
)

func TestBalanceRouteReadsAndWritesTheOperatorSetting(t *testing.T) {
	t.Parallel()
	c := &recorder{reply: func(r control.Request) (control.Response, error) {
		return control.Response{Balance: &control.BackendBalance{Version: 2, Effective: map[string]int{"codex": 1}}}, nil
	}}
	h := newWriter(c)
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest("GET", "http://"+dashHost+"/api/balance", nil))
	if rr.Code != 200 || !strings.Contains(rr.Body.String(), `"effective":{"codex":"1"}`) {
		t.Fatalf("read: %d %s", rr.Code, rr.Body)
	}
	body := `{"key":"save","version":2,"balance":{"mode":"temporary","hours":12,"weights":{"codex":1}}}`
	foreign := attempt{host: dashHost, origin: "https://elsewhere.test", kind: "application/json"}
	if res, _ := post(t, h, foreign, "/api/balance", body); res.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-origin balance write returned %d", res.StatusCode)
	}
	res, env := send(t, h, "/api/balance", body)
	encoded, err := json.Marshal(env.Data)
	if res.StatusCode != 200 || err != nil || !strings.Contains(string(encoded), `"effective":{"codex":"1"}`) {
		t.Fatalf("write: %d %+v (%v)", res.StatusCode, env, err)
	}
	got := c.sent()
	if len(got) != 2 || got[0].Op != "balance-show" {
		t.Fatalf("forwarded %+v", got)
	}
	change := got[1]
	if change.Op != "balance-change" || change.Key != "save" || change.Version != 2 || change.Balance == nil ||
		change.Balance.Mode != "temporary" || change.Balance.Hours != 12 || change.Balance.Weights["codex"] != 1 {
		t.Fatalf("balance write forwarded %+v", change)
	}
}
