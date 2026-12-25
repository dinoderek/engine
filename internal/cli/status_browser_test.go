package cli

import (
	"fmt"
	"github.com/dinoderek/engine/internal/control"
	"testing"
)

func TestNowPageInBrowser(t *testing.T) {
	t.Parallel()
	path, ok := findBrowser()
	if !ok {
		t.Skip("no Chromium-family browser is installed")
	}
	s := newControlStack(t)
	seedProgress(t, s)
	d := startDashboard(t, s)
	b := launchBrowser(t, path)
	b.viewport(1280, 900, false)
	b.navigate(d.base + "/#/now")
	defer scheme(b, "")
	const ready = "document.getElementById('now-results').innerText.includes('Reading the queue')"
	for _, phone := range []bool{false, true} {
		if phone {
			b.viewport(390, 844, true)
		}
		for _, theme := range []string{"light", "dark"} {
			scheme(b, theme)
			at := fmt.Sprintf("now %s phone=%v", theme, phone)
			b.waitFor(at, fmt.Sprintf("%s && getComputedStyle(document.body).backgroundColor === %q", ready, rgbOf(ledgerRoles[theme]["ground"])))
			report(t, ledgerProblems(at, theme, phone, ledgerView{name: "now"}, audit(b, theme)))
			if phone {
				fitsAPhone(t, b, at)
			}
		}
	}
	if err := s.service.Store.Write(t.Context(), func(tx *control.Tx) error {
		tx.AppendUpdate(control.Actor{Name: "operator", Role: "operator"}, control.Request{ID: "t115"}, control.KindStep, "Testing refresh", s.clock.now())
		return tx.Err()
	}); err != nil {
		t.Fatal(err)
	}
	refresh := func() {
		b.do("Runtime.evaluate", map[string]any{"expression": "document.dispatchEvent(new Event('visibilitychange'))"})
	}
	refresh()
	const updated = "document.getElementById('now-results').innerText.includes('Testing refresh')"
	b.waitFor("new step", updated)
	tapUntil(b, `[data-key="now-t115"]`, "task panel", "location.hash === '#/now?panel=t115' && document.getElementById('panel-title').innerText.includes('Show it on the page')")
	b.navigate(d.base + "/#/now")
	s.stop()
	refresh()
	b.waitFor("stale report", updated+" && document.getElementById('now-note').innerText.includes('Stale')")
}
