package cli

import (
	"crypto/sha256"
	"fmt"
	"slices"

	"github.com/dinoderek/engine/internal/control"
)

// initiative opens an initiative from the list, follows it to a plan and
// back, comments to its session and downloads a file that is a page.
func (c *changer) initiative() {
	c.t.Helper()
	b := c.b
	goal := c.create(control.Item{Kind: "initiative", Word: "speed", Repo: c.repo.ID, Title: "Twice as fast", Body: "# Goal\n\nServe a page in 10 ms.\n"})
	plan := c.create(control.Item{Kind: "plan", Repo: c.repo.ID, Title: "Measure first", Body: "Draft.\n", Initiative: &control.InitiativeLink{ID: goal.ID}})
	page := []byte("<!doctype html><title>Taken over</title><script>document.title = 'Taken over'</script>")
	c.call(control.Request{Op: control.OpFilePut, ID: goal.ID, File: &control.InitiativeFileRequest{Name: "notes/a-rather-long-name-for-a-report-that-has-to-wrap.html",
		Size: int64(len(page)), Hash: fmt.Sprintf("%x", sha256.Sum256(page)), Upload: "one", Data: page}})
	c.call(control.Request{Op: control.OpRound, ID: goal.ID, Round: &control.RoundRequest{Kind: control.RoundReview}})

	tapUntil(b, "#tab-initiatives", "the list", fmt.Sprintf(`document.querySelector('[data-key="initiative-%s"]') !== null`, goal.ID))
	c.fits("the initiatives")
	onPage := "!document.getElementById('initiatives').hidden && document.getElementById('initiatives-title').innerText === 'Twice as fast' && document.getElementById('initiative-body').innerText.includes('Serve a page in 10 ms.')"
	tapUntil(b, fmt.Sprintf(`[data-key="initiative-%s"]`, goal.ID), "the page of one", onPage)
	b.waitFor("its round, plan and file", "['Round 1', 'Measure first', 'has-to-wrap.html'].every((s) => document.getElementById('initiative-body').innerText.includes(s))")
	c.fits("an initiative")

	tapUntil(b, fmt.Sprintf(`[data-key="initiative-plan-%s"]`, plan.ID), "its plan", fmt.Sprintf(`location.hash.startsWith('#/plans/%s') && document.querySelector('[data-key="plan-initiative"]') !== null`, plan.ID))
	c.fits("a plan of an initiative")
	tapUntil(b, `[data-key="plan-initiative"]`, "the initiative again", onPage)

	typeInto(b, "#initiative-comment", "Mind the cost")
	tapUntil(b, "#initiative-send", "the comment in the thread", "document.getElementById('initiative-messages').innerText.includes('Mind the cost') && document.getElementById('initiative-comment').value === ''")
	if said := c.updates(goal.ID); !slices.ContainsFunc(said, func(u control.Update) bool {
		return u.Kind == "say" && u.Author == "operator" && u.Body == "Mind the cost"
	}) {
		c.t.Errorf("the comment is not in the thread: %+v", said)
	}
	c.fits("a comment")

	b.do("Browser.setDownloadBehavior", map[string]any{"behavior": "deny"})
	tap(b, `#initiative-body a[download]`)
	// Opened without the link's own attribute, it still is not a page.
	b.do("Runtime.evaluate", map[string]any{"expression": "{ const a = document.querySelector('#initiative-body a[download]'); a.removeAttribute('download'); a.click(); }"})
	b.waitFor("the page left as it was", onPage+" && document.title !== 'Taken over'")
	c.open("#/inbox")
	b.waitFor("the inbox", "!document.getElementById('inbox').hidden")
}
