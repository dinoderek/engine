package cli

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// ledgerRoles are the colour roles, by theme, as app.css's token blocks
// set them for the roles docs/dashboard-style.md names; the scrim is
// checked only for resolving.
var ledgerRoles = map[string]map[string]string{
	"light": {"ground": "#ffffff", "wash": "#f3f5f8", "line": "#dfe2e7", "ink": "#14161a", "muted": "#5c6370",
		"accent": "#1f4fd1", "attention": "#8a5a00", "attention-ground": "#fff3d1", "done": "#1e7a48", "danger": "#b3261e",
		"phase-working": "#257de0", "phase-reviewing": "#d9581c", "phase-gating": "#009277ff", "phase-ci": "#b57c00", "phase-operator": "#d1437f"},
	"dark": {"ground": "#111318ff", "wash": "#1a1d24", "line": "#2b303a", "ink": "#e8eaee", "muted": "#9aa1ad",
		"accent": "#8fb0ff", "attention": "#f0c56a", "attention-ground": "#3a2e10", "done": "#6cc794", "danger": "#f28b7d",
		"phase-working": "#338ced", "phase-reviewing": "#e76624", "phase-gating": "#00a888", "phase-ci": "#d28e05", "phase-operator": "#e24d8b"},
}

// rgbOf turns #rrggbb into the rgb() form the browser computes colours in.
// An opaque alpha may follow, as the stylesheet writes a value of digits
// alone (#rrggbbff), so it never reads as an issue number.
func rgbOf(hex string) string {
	if !strings.HasPrefix(hex, "#") || len(hex) != 7 && (len(hex) != 9 || !strings.HasSuffix(hex, "ff")) {
		panic("not #rrggbb: " + hex)
	}
	v, err := strconv.ParseUint(hex[1:7], 16, 32)
	if err != nil {
		panic("not #rrggbb: " + hex)
	}
	return fmt.Sprintf("rgb(%d, %d, %d)", v>>16, v>>8&0xff, v&0xff)
}

// The selectors whose elements may compute to the attention roles (an open
// question, a needs-feedback row or count, stale data), and the selectors
// whose elements are set in mono (item IDs, hosts, code and paths).
var (
	attentionAllowed = []string{".status.stale", ".banner", ".question.open", ".badge.question", ".sessions-head .need", "tr.needs-feedback td"}
	monoAllowed      = []string{".id", ".host", ".markdown code", ".message-parts code", ".delivery code"}
)

// ledgerPane is one pane's ground, how many of its sides are ruled, its
// corner radius, its position, and its box against the viewport.
type ledgerPane struct {
	ID, Ground, Radius, Position string
	Sides                        int
	Box                          []float64
}

// ledgerMark is one state mark: the state it names, the shape it computes
// to, whether it is the first thing in its label and hidden from a screen
// reader, and the label's text, weight and decoration.
type ledgerMark struct {
	Kind, Shape, Label, Weight, Line string
	First, Hidden                    bool
}

// ledgerAudit is what one view computes to, read element by element.
type ledgerAudit struct {
	Roles                                                      map[string]string
	Unresolved, Contrast, Marks, Amber, Fonts, Bold, Elsewhere []string
	Attention, Loaded, Titles                                  []string
	Texts, Operator, Others                                    int
	Panes                                                      []ledgerPane
	States                                                     []ledgerMark
}

// auditScript reads the page being shown. Text is every visible element
// with its own text, every field, every ::before label and every empty
// field's placeholder; its ground is its own and its ancestors'
// backgrounds, composed. Shapes are read from a mark's box and borders: a
// dash is at most 4px tall, a filled shape's borders meet in the middle, a
// ring is thick from 2px.
const auditScript = `(async (roles, attention, mono) => {
	await document.fonts.ready;
	const rgba = (c) => { const m = c.match(/rgba?\(([^)]+)\)/); if (!m) return null;
		const p = m[1].split(/[\s,\/]+/).filter(Boolean).map(Number); return [p[0], p[1], p[2], p.length > 3 ? p[3] : 1]; };
	const lum = (c) => { const f = (v) => { v /= 255; return v <= 0.03928 ? v / 12.92 : Math.pow((v + 0.055) / 1.055, 2.4); };
		return 0.2126 * f(c[0]) + 0.7152 * f(c[1]) + 0.0722 * f(c[2]); };
	const ratio = (a, b) => { const x = lum(a), y = lum(b); return (Math.max(x, y) + 0.05) / (Math.min(x, y) + 0.05); };
	const groundOf = (n) => { const layers = [];
		for (let e = n; e; e = e.parentElement) { const c = rgba(getComputedStyle(e).backgroundColor); if (c && c[3] > 0) { layers.push(c); if (c[3] >= 1) break; } }
		let out = [255, 255, 255];
		for (const c of layers.reverse()) out = out.map((v, i) => c[3] * c[i] + (1 - c[3]) * v);
		return out; };
	const visible = (n) => n.getClientRects().length > 0 && getComputedStyle(n).visibility !== 'hidden' && !n.closest('.visually-hidden');
	const name = (n) => n.localName + (n.id ? '#' + n.id : '') + (n.classList.length ? '.' + [...n.classList].join('.') : '') +
		' "' + (n.innerText || n.value || '').trim().slice(0, 24) + '"';
	const role = (r) => { const p = document.createElement('span'); p.style.color = 'var(--' + r + ', rgb(1, 2, 3))';
		document.body.append(p); const c = getComputedStyle(p).color; p.remove(); return c; };
	const out = { Roles: {}, Unresolved: [], Contrast: [], Marks: [], Amber: [], Fonts: [], Bold: [], Attention: [], Titles: [], Texts: 0, Operator: 0, Others: 0, Panes: [], States: [] };
	for (const r of Object.keys(roles).concat(['scrim'])) { out.Roles[r] = role(r); if (out.Roles[r] === 'rgb(1, 2, 3)') out.Unresolved.push(r); }
	const amber = [out.Roles.attention, out.Roles['attention-ground']];
	const all = [...document.querySelectorAll('body *')].filter(visible);
	const own = (n) => [...n.childNodes].some((c) => c.nodeType === 3 && c.textContent.trim()) || n.matches('input:not([type=hidden]), select, textarea');
	const isMono = (family) => family.startsWith('"IBM Plex Mono"');
	const checkText = (n, c, what) => {
		out.Texts++;
		const fg = rgba(c.color), bg = groundOf(n), k = ratio(fg, bg);
		if (k < 4.5) out.Contrast.push(what + ' ' + k.toFixed(2) + ':1, ' + c.color + ' on rgb(' + bg.map(Math.round).join(', ') + ')');
		const allowed = n.closest(mono.join(', ')) !== null;
		if (isMono(c.fontFamily) !== allowed || (!allowed && !c.fontFamily.startsWith('Inter,'))) out.Fonts.push(what + ' in ' + c.fontFamily);
	};
	for (const n of all) {
		const c = getComputedStyle(n), before = getComputedStyle(n, '::before');
		if (own(n)) checkText(n, c, name(n));
		if (/^["']/.test(before.content)) checkText(n, before, name(n) + '::before');
		if (n.matches('input[placeholder], textarea[placeholder]') && !n.value) checkText(n, getComputedStyle(n, '::placeholder'), name(n) + '::placeholder');
		const used = [c.backgroundColor].concat(own(n) ? [c.color] : [],
			['Top', 'Right', 'Bottom', 'Left'].filter((s) => parseFloat(c['border' + s + 'Width']) > 0).map((s) => c['border' + s + 'Color']));
		if (used.some((u) => amber.includes(u))) {
			const by = attention.find((s) => n.closest(s) !== null);
			if (by) { if (!out.Attention.includes(by)) out.Attention.push(by); } else out.Amber.push(name(n));
		}
		if (n.closest('#messages') && own(n) && Number(c.fontWeight) >= 600 && !n.matches('.author.operator')) out.Bold.push(name(n) + ' at ' + c.fontWeight);
	}
	for (const a of document.querySelectorAll('#messages .author')) {
		const c = getComputedStyle(a), bold = Number(c.fontWeight) >= 600;
		if (a.classList.contains('operator')) { out.Operator++; if (!bold || c.color !== out.Roles.ink) out.Bold.push('the operator ' + name(a) + ' at ' + c.fontWeight + ' in ' + c.color); }
		else { out.Others++; if (bold || c.color !== out.Roles.muted) out.Bold.push('the author ' + name(a) + ' at ' + c.fontWeight + ' in ' + c.color); }
	}
	for (const t of all.filter((n) => n.matches('h2, .card-title'))) {
		const c = getComputedStyle(t); if (c.fontWeight !== '600' || !c.fontFamily.startsWith('Inter,')) out.Titles.push(name(t) + ' ' + c.fontWeight + ' ' + c.fontFamily);
	}
	const shape = (m) => { const c = getComputedStyle(m), r = m.getBoundingClientRect(), w = parseFloat(c.borderTopWidth);
		if (r.height <= 4) return 'dash';
		const round = c.borderTopLeftRadius === '50%%' || parseFloat(c.borderTopLeftRadius) >= r.width / 2;
		if (w * 2 >= r.width) return round ? 'filled dot' : 'filled square';
		return (w >= 2 ? 'thick ' : 'thin ') + (round ? 'ring' : 'frame'); };
	for (const m of all.filter((n) => n.matches('.mark'))) {
		const label = m.parentElement, c = getComputedStyle(label), k = ratio(rgba(getComputedStyle(m).borderTopColor), groundOf(label));
		if (k < 3) out.Marks.push(name(label) + ' mark ' + k.toFixed(2) + ':1');
		out.States.push({ Kind: m.className.replace('mark mark-', ''), Shape: shape(m), First: label.firstChild === m, Hidden: m.getAttribute('aria-hidden') === 'true',
			Label: label.innerText.trim(), Weight: c.fontWeight, Line: c.textDecorationLine });
	}
	for (const p of ['inbox', 'list', 'pane', 'sessions', 'panel'].map((id) => document.getElementById(id)).filter(visible)) {
		const c = getComputedStyle(p), r = p.getBoundingClientRect();
		out.Panes.push({ ID: p.id, Ground: c.backgroundColor, Radius: c.borderTopLeftRadius, Position: c.position,
			Sides: ['Top', 'Right', 'Bottom', 'Left'].filter((s) => parseFloat(c['border' + s + 'Width']) > 0).length,
			Box: [r.left, r.top, r.width, r.height, window.innerWidth, window.innerHeight] });
	}
	out.Loaded = [...document.fonts].filter((f) => f.status === 'loaded').map((f) => f.family.replace(/"/g, ''));
	out.Elsewhere = performance.getEntriesByType('resource').map((e) => e.name).filter((u) => new URL(u).origin !== location.origin);
	return out;
})(%s, %s, %s)`

// audit reads the page being shown against the theme's roles.
func audit(b *browser, theme string) ledgerAudit {
	b.t.Helper()
	args := make([]string, 3)
	for i, v := range []any{ledgerRoles[theme], attentionAllowed, monoAllowed} {
		raw, err := json.Marshal(v)
		if err != nil {
			b.t.Fatal(err)
		}
		args[i] = string(raw)
	}
	var a ledgerAudit
	b.value(fmt.Sprintf(auditScript, args[0], args[1], args[2]), &a)
	return a
}
