package control

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDecisionHistoryCrossesHTTPPages(t *testing.T) {
	t.Parallel()
	s := service(t)
	it, a, _ := repairing(t, s)
	configureWait(t, s, it.Repo, Setting{Mode: "on", Wait: "0"})
	ask := suggestion(it.ID)
	ask.Body = strings.Repeat("界", 3900)
	ask.Undo = strings.Repeat("x", 3900)
	const count = 120
	for range count {
		call(t, s, a, ask)
	}
	token := Secret()
	server := httptest.NewServer(Handler(s, token, t.Logf))
	defer server.Close()
	c := Client{URL: server.URL, Token: token}
	r := Request{Op: "decisions", Since: s.now(), Item: Item{Repo: it.Repo}}
	if page := call(t, s, op, r); page.DecisionBefore == 0 {
		t.Fatal("expected multiple pages")
	}
	out, err := c.Call(t.Context(), r)
	if err != nil || len(out.Decisions) != count {
		t.Fatal(err, len(out.Decisions))
	}
	seen := Request{Op: "decisions-seen"}
	for i, d := range out.Decisions {
		if i > 0 && out.Decisions[i-1].ID <= d.ID {
			t.Fatal("order", i)
		}
		seen.SeenDecisions = append(seen.SeenDecisions, d.ID)
	}
	call(t, s, op, seen)
	if n := call(t, s, op, Request{Op: "summary"}).Summary.Unseen; n != 0 {
		t.Fatal(n)
	}
}
