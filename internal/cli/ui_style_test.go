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
	"light": {"rgb(255, 255, 255)", "rgb(20, 22, 26)"},
	"dark":  {"rgb(17, 19, 24)", "rgb(232, 234, 238)"},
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
