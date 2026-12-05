package cli

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// roleColours are the role values the browser should compute in each
// theme, as rgb() strings: the page ground, its text, and the primary
// button's ground and text.
var roleColours = map[string]struct{ ground, ink string }{
	"light": {rgbOf(ledgerRoles["light"]["ground"]), rgbOf(ledgerRoles["light"]["ink"])},
	"dark":  {rgbOf(ledgerRoles["dark"]["ground"]), rgbOf(ledgerRoles["dark"]["ink"])},
}

type pageLook struct {
	Ground, Text, Body, ID      string
	PrimaryGround, PrimaryText  string
	Fonts, Requests, Elsewhere  []string
	PrimaryFamily, StatusFamily string
}

// ledgerLook checks the page in light and in dark, set by the device's
// colour scheme: the ground, body text and primary button take their role
// colours, body text is set in Inter and an item ID in IBM Plex Mono, both
// served by the dashboard, and no request leaves the page's origin. The
// root's data-theme choice overrides the device's scheme.
func ledgerLook(t *testing.T, b *browser, shots string) {
	b.waitFor("the plan list's IDs", "document.querySelector('#plans .id') !== null")
	defer b.do("Emulation.setEmulatedMedia", map[string]any{"features": []map[string]string{{"name": "prefers-color-scheme", "value": ""}}})
	for _, theme := range []string{"light", "dark"} {
		b.do("Emulation.setEmulatedMedia", map[string]any{"features": []map[string]string{{"name": "prefers-color-scheme", "value": theme}}})
		b.waitFor(theme+" colours", fmt.Sprintf("getComputedStyle(document.body).backgroundColor === %q", roleColours[theme].ground))
		var look pageLook
		b.value(`(async () => {
			await document.fonts.ready;
			const button = document.createElement('button');
			button.className = 'act primary';
			button.textContent = 'Approve';
			document.body.append(button);
			const body = getComputedStyle(document.body), primary = getComputedStyle(button);
			const look = { Ground: body.backgroundColor, Text: body.color, Body: body.fontFamily,
				ID: getComputedStyle(document.querySelector('#plans .id')).fontFamily,
				PrimaryGround: primary.backgroundColor, PrimaryText: primary.color, PrimaryFamily: primary.fontFamily,
				StatusFamily: getComputedStyle(document.getElementById('status')).fontFamily,
				Fonts: [...document.fonts].filter((f) => f.status === 'loaded').map((f) => f.family.replace(/"/g, '')),
				Requests: performance.getEntriesByType('resource').map((e) => new URL(e.name).pathname),
				Elsewhere: performance.getEntriesByType('resource').map((e) => e.name).filter((u) => new URL(u).origin !== location.origin) };
			button.remove();
			return look;
		})()`, &look)
		want := roleColours[theme]
		if look.Ground != want.ground || look.Text != want.ink || look.PrimaryGround != want.ink || look.PrimaryText != want.ground {
			t.Errorf("%s: ground %s, text %s, primary button %s on %s; want ground %s and ink %s, the button inverted",
				theme, look.Ground, look.Text, look.PrimaryText, look.PrimaryGround, want.ground, want.ink)
		}
		if !strings.HasPrefix(look.Body, "Inter,") || !strings.HasPrefix(look.PrimaryFamily, "Inter,") || !strings.HasPrefix(look.StatusFamily, "Inter,") || !strings.HasPrefix(look.ID, `"IBM Plex Mono",`) {
			t.Errorf("%s: body in %s, button in %s, status in %s, an ID in %s; want Inter and IBM Plex Mono", theme, look.Body, look.PrimaryFamily, look.StatusFamily, look.ID)
		}
		if !slices.Contains(look.Fonts, "Inter") || !slices.Contains(look.Fonts, "IBM Plex Mono") {
			t.Errorf("%s: loaded fonts %v, want Inter and IBM Plex Mono", theme, look.Fonts)
		}
		if !slices.Contains(look.Requests, "/fonts/InterVariable.woff2") || !slices.Contains(look.Requests, "/fonts/IBMPlexMono-Regular.woff2") {
			t.Errorf("%s: the fonts did not come from the dashboard: %v", theme, look.Requests)
		}
		if len(look.Elsewhere) > 0 {
			t.Errorf("%s: requests left the page's origin: %v", theme, look.Elsewhere)
		}
		b.screenshot(shots, "plans-"+theme)
		// The root's choice outranks the device: light on a dark device,
		// dark on a light one.
		other := map[string]string{"light": "dark", "dark": "light"}[theme]
		b.do("Runtime.evaluate", map[string]any{"expression": fmt.Sprintf("document.documentElement.dataset.theme = %q", other)})
		b.waitFor(fmt.Sprintf("the %s choice on a %s device", other, theme), fmt.Sprintf("getComputedStyle(document.body).backgroundColor === %q && getComputedStyle(document.body).color === %q", roleColours[other].ground, roleColours[other].ink))
		b.do("Runtime.evaluate", map[string]any{"expression": "delete document.documentElement.dataset.theme"})
	}
}

// atBody records the theme on the root and the page ground when the body
// is first inserted. Nothing paints before the body exists, so a theme set
// by then is in place for the first paint; a deferred script runs later.
const atBody = `new MutationObserver((_, seen) => {
	if (!document.body || window.atBody) return;
	seen.disconnect();
	window.atBody = { Theme: document.documentElement.getAttribute('data-theme') || '',
		Ground: getComputedStyle(document.body).backgroundColor };
}).observe(document, { childList: true, subtree: true });`

// scheme emulates the device's colour scheme; "" restores the real one.
func scheme(b *browser, value string) {
	b.do("Emulation.setEmulatedMedia", map[string]any{"features": []map[string]string{{"name": "prefers-color-scheme", "value": value}}})
}

// reload loads the page again and waits for its scripts to run.
func reload(b *browser) {
	b.do("Runtime.evaluate", map[string]any{"expression": "window.beforeReload = true"})
	b.do("Page.reload", nil)
	b.waitFor("the page to load again", "!window.beforeReload && document.readyState === 'complete' && window.engine && window.engine.panel")
}

type themeLook struct {
	Label, Theme, Stored, Ground string
	Colours                      []string
	AtBody                       struct{ Theme, Ground string }
}

func lookOfTheme(b *browser) themeLook {
	b.t.Helper()
	var look themeLook
	b.value(`({ Label: document.getElementById('theme').innerText.trim(),
		Theme: document.documentElement.getAttribute('data-theme') || '',
		Stored: localStorage.getItem('engine.theme') || '',
		Ground: getComputedStyle(document.body).backgroundColor,
		Colours: [...document.querySelectorAll('meta[name="theme-color"]')].map((m) => m.content),
		AtBody: window.atBody || {} })`, &look)
	return look
}

// themeControl cycles the top bar's theme control from the keyboard on a
// light device. A stored dark choice paints the dark ground from the first
// paint after a reload; system then follows the device both ways; and the
// control stays a 44px target at the width of a phone.
func themeControl(t *testing.T, b *browser, shots string) {
	var script struct {
		Identifier string `json:"identifier"`
	}
	if err := b.call(false, "Page.addScriptToEvaluateOnNewDocument", map[string]any{"source": atBody}, &script); err != nil {
		t.Fatal(err)
	}
	defer b.do("Page.removeScriptToEvaluateOnNewDocument", map[string]any{"identifier": script.Identifier})
	scheme(b, "light")
	defer scheme(b, "")
	light, dark := roleColours["light"].ground, roleColours["dark"].ground
	if look := lookOfTheme(b); look.Label != "System" || look.Theme != "" || look.Ground != light {
		t.Errorf("before a choice: %+v, want System on the light device", look)
	}
	b.tabTo("#theme", 10)
	b.press("Enter")
	if look := lookOfTheme(b); look.Label != "Light" || look.Theme != "light" || look.Stored != "light" || look.Ground != light {
		t.Errorf("after one press: %+v, want Light, stored", look)
	}
	b.press("Enter")
	reload(b)
	look := lookOfTheme(b)
	if look.AtBody.Theme != "dark" || look.AtBody.Ground != dark || look.Label != "Dark" || look.Stored != "dark" || look.Ground != dark {
		t.Errorf("a stored dark choice after a reload: %+v, want dark before the body, so at the first paint", look)
	}
	if strings.Join(look.Colours, " ") != "#111318ff #111318ff" {
		t.Errorf("the browser's theme colours %v, want the dark ground under both schemes", look.Colours)
	}
	b.screenshot(shots, "theme-dark-choice")
	b.tabTo("#theme", 10)
	b.press("Enter")
	for _, device := range []string{"dark", "light"} {
		scheme(b, device)
		b.waitFor("system on a "+device+" device", fmt.Sprintf("getComputedStyle(document.body).backgroundColor === %q", roleColours[device].ground))
	}
	if look := lookOfTheme(b); look.Label != "System" || look.Theme != "" || look.Stored != "" {
		t.Errorf("back to system: %+v, want no stored choice", look)
	}
	b.viewport(390, 844, true)
	defer b.viewport(1280, 900, false)
	var box struct{ Height, Right, Width float64 }
	b.value(`(() => { const r = document.getElementById('theme').getBoundingClientRect(); return { Height: r.height, Right: r.right, Width: window.innerWidth }; })()`, &box)
	if box.Height < 44 || box.Right > box.Width {
		t.Errorf("the theme control on a phone: %+v, want at least 44px tall and on screen", box)
	}
	b.screenshot(shots, "theme-narrow")
}
