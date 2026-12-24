package cli

import (
	"fmt"
	"testing"
)

func decisionsOnPhone(t *testing.T, b *browser, s *controlStack, w *world) {
	t.Helper()
	id := w.links.ID
	engineJSON(t, s, "unattended", id, "on", "--wait", "0")
	got := engineJSON(t, s, "ask", id, "Use a short link?", "--choice", "Short", "--choice", "Long", "--recommend", "0", "--class", "product", "--undo", "Edit link")
	if len(got.Updates) != 2 {
		t.Fatal(got)
	}
	listed := engineJSON(t, s, "decisions", "--repo", w.links.Repo, "--since", "2000-01-01T00:00:00Z")
	if len(listed.Decisions) == 0 || listed.Decisions[0].ID != got.Updates[1].ID {
		t.Fatal(listed)
	}
	b.viewport(390, 844, true)
	b.do("Runtime.evaluate", map[string]any{"expression": "location.hash='#/decisions'"})
	b.waitFor("decision", `document.querySelector('#decision-list textarea') && document.querySelector('#decision-list').innerText.includes('Edit link')`)
	if r := tapTargets(b); r.Inner < r.Wide || len(r.Small) > 0 {
		t.Fatal(r)
	}
	b.do("Runtime.evaluate", map[string]any{"expression": "document.querySelector('#decision-list textarea').value='Use long links'"})
	tap(b, "#decision-list button")
	b.waitFor("overturn", `document.querySelector('#decision-list strong')?.innerText.includes('Use long links')`)
	if d := engineJSON(t, s, "decisions").Decisions[0]; d.Overturn == nil {
		t.Fatal(d)
	}
	engineJSON(t, s, "unattended", id, "off")
	ask := engineJSON(t, s, "ask", id, "Style?", "--class", "product")
	d := engineJSON(t, s, "decide", fmt.Sprint(ask.Updates[0].ID), "Short", "--why", "Readable", "--undo", "Edit")
	engineJSON(t, s, "overturn", fmt.Sprint(d.Updates[0].ID), "Long")
}
