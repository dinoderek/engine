package cli

import (
	"fmt"
	"os"
	"testing"

	"github.com/dinoderek/engine/internal/control"
)

// The form on the Now page shows the report settings, saves the changed
// ones, says why the server refused one, and works on a phone.
func TestReportSettingsFormInBrowser(t *testing.T) {
	t.Parallel()
	path, ok := findBrowser()
	if !ok {
		t.Skip("no Chromium-family browser is installed")
	}
	s := newControlStack(t)
	seedProgress(t, s)
	d := startDashboard(t, s)
	b := launchBrowser(t, path)
	shots := os.Getenv(screenshotsVar)
	if shots == "" {
		shots = t.TempDir()
	}
	stored := func() (out control.ReportSettings) {
		t.Helper()
		if err := s.service.Store.Read(t.Context(), func(tx *control.Tx) error { out = tx.ReportSettings(); return nil }); err != nil {
			t.Fatal(err)
		}
		return out
	}
	set := func(name, value string) {
		b.do("Runtime.evaluate", map[string]any{"expression": fmt.Sprintf("document.querySelector('#settings-form [name=%s]').value = %q", name, value)})
	}
	const field = "document.querySelector('#settings-form [name=%s]').value === %q"
	said := func(what, words string) {
		t.Helper()
		b.waitFor(what, fmt.Sprintf("document.getElementById('settings-status').innerText.includes(%q) && !document.getElementById('settings-fields').disabled", words))
	}
	b.viewport(1280, 900, false)
	b.navigate(d.base + "/#/now")
	tapUntil(b, "#report-settings summary", "the form", "!document.getElementById('settings-form').hidden && document.getElementById('report-settings').open")
	b.waitFor("the defaults", fmt.Sprintf(field+" && "+field+" && "+field+" && "+field, "notifications", "actions", "progress_times", "09:00", "quiet", "none", "pinned_status", "on"))

	again := func(fetch string) {
		b.do("Runtime.evaluate", map[string]any{"expression": "window.served = window.served || window.fetch; window.fetch = " + fetch + "; document.dispatchEvent(new Event('visibilitychange'))"})
	}
	again("() => Promise.reject(new Error('offline'))")
	// The same refresh reads the report above the form. Its error and
	// recovery move the button, so wait for both reads before aiming a tap.
	b.waitFor("both failed reads", `document.getElementById('settings-status').innerText.includes('offline') &&
		document.getElementById('now-note').innerText.includes('offline')`)
	again("window.served")
	b.waitFor("both reads to recover", `document.getElementById('settings-status').innerText === '' &&
		document.getElementById('now-note').innerText === '' && document.querySelector('#now-results .id')?.offsetParent`)
	// The report IDs load the mono font on first display.
	b.value("document.fonts.ready.then(() => true)", new(bool))

	set("progress_times", "18:00, 09:00")
	set("pinned_status", "off")
	set("notifications", "all")
	tap(b, "#settings-fields button")
	said("the save", "Settings saved.")
	b.waitFor("the times as kept", fmt.Sprintf(field, "progress_times", "09:00,18:00"))
	if got := stored(); got.ProgressTimes != "09:00,18:00" || got.PinnedStatus != "off" || got.Quiet != "none" || !got.Routine() {
		t.Fatalf("stored %+v", got)
	}

	b.do("Runtime.evaluate", map[string]any{"expression": "document.getElementById('report-settings').scrollIntoView()"})
	b.screenshot(shots, "report-settings-desktop")
	set("quiet", "late")
	tap(b, "#settings-fields button")
	said("the refusal", "quiet")
	b.waitFor("the value as typed", fmt.Sprintf(field, "quiet", "late"))
	if got := stored(); got.Quiet != "none" {
		t.Fatalf("a refused value was stored: %+v", got)
	}

	b.viewport(390, 844, true)
	b.waitFor("an ID on the page", "[...document.querySelectorAll('.id')].some((n) => n.offsetParent)")
	for _, theme := range []string{"light", "dark"} {
		scheme(b, theme)
		at := "report settings, " + theme
		b.waitFor(at, fmt.Sprintf("getComputedStyle(document.body).backgroundColor === %q", rgbOf(ledgerRoles[theme]["ground"])))
		report(t, ledgerProblems(at, theme, true, ledgerView{name: "now"}, audit(b, theme)))
		fitsAPhone(t, b, at)
		b.do("Runtime.evaluate", map[string]any{"expression": "document.getElementById('report-settings').scrollIntoView()"})
		b.screenshot(shots, "report-settings-phone-"+theme)
	}
	scheme(b, "")
	set("quiet", "22:00-07:00")
	set("notifications", "actions")
	tap(b, "#settings-fields button")
	said("the save on a phone", "Settings saved.")
	if got := stored(); got.Quiet != "22:00-07:00" || got.ProgressTimes != "09:00,18:00" || got.Routine() {
		t.Fatalf("stored %+v", got)
	}
}
