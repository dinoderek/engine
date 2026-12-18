package ui

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// shippedStyle holds the lists the shipped stylesheet is checked against.
// A rule that styles with the attention roles, or sets the mono font, names
// its selector here; docs/dashboard-style.md says what each list admits.
var shippedStyle = styleRules{
	attention: []string{
		".status.stale", ".banner", // stale data
		".question.open", ".badge.question", // an open question
		".sessions-head .need", "tr.needs-feedback td", // needs feedback
	},
	mono:   []string{".id", ".host", ".markdown code", ".message-parts code", ".delivery code"},
	status: []string{"--accent", "--attention", "--done", "--danger", "--muted"},
}

func shippedCSS(t *testing.T) string {
	t.Helper()
	b, err := fs.ReadFile(static, "static/app.css")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestShippedStylesheetPassesTheCheck(t *testing.T) {
	if problems := checkStylesheet(shippedCSS(t), shippedStyle); len(problems) > 0 {
		t.Fatalf("app.css breaks the style rules:\n%s", strings.Join(problems, "\n"))
	}
}

// Every selector on the shipped lists is one app.css uses: dropping any of
// them from its list fails the check on that selector.
func TestShippedListsAreExact(t *testing.T) {
	for _, list := range []struct {
		what string
		sels []string
		set  func(*styleRules, []string)
	}{
		{"attention role", shippedStyle.attention, func(r *styleRules, s []string) { r.attention = s }},
		{"mono font", shippedStyle.mono, func(r *styleRules, s []string) { r.mono = s }},
	} {
		for _, sel := range list.sels {
			lists := shippedStyle
			list.set(&lists, slices.DeleteFunc(slices.Clone(list.sels), func(s string) bool { return s == sel }))
			want := list.what + " on " + sel + ", which is not in its list"
			if problems := checkStylesheet(shippedCSS(t), lists); !slices.Contains(problems, want) {
				t.Errorf("without %s on its list, problems %q, want %q", sel, problems, want)
			}
		}
	}
}

// The Details disclosure of a message's parts is a 44px tap target on a
// phone, inside the same query that sizes every other control.
func TestDetailsSummaryIsAPhoneTapTarget(t *testing.T) {
	css := shippedCSS(t)
	blocks := regexp.MustCompile(`(?s)@media \(max-width: 800px\) \{.*?\n\}\n`).FindAllString(css, -1)
	if len(blocks) == 0 {
		t.Fatal("app.css has no phone media query")
	}
	phone := strings.Join(blocks, "\n")
	rule := regexp.MustCompile(`\.message-parts summary \{[^}]*\}`).FindAllString(phone, -1)
	if joined := strings.Join(rule, " "); !strings.Contains(joined, "min-height: 44px") || !strings.Contains(joined, "min-width: 44px") {
		t.Fatalf("the phone rules give the Details summary %q, want a 44px minimum height and width", rule)
	}
}

// The theme script sets the stored choice before the first paint: the page
// loads it in <head>, ahead of the deferred scripts, neither deferred nor async.
func TestThemeScriptRunsBeforeTheBody(t *testing.T) {
	page, _ := fs.ReadFile(static, "static/index.html")
	head, _, _ := strings.Cut(string(page), "</head>")
	tag := regexp.MustCompile(`<script[^>]*src="/theme.js"[^>]*>`).FindString(head)
	if tag != `<script src="/theme.js"></script>` && tag != `<script src="/theme.js">` {
		t.Fatalf("index.html loads theme.js as %q in <head>, want a plain script tag", tag)
	}
	if first := strings.Index(head, "<script"); first != strings.Index(head, tag) {
		t.Errorf("theme.js must be the first script in <head>")
	}
	if !strings.Contains(string(page), `<button type="button" class="theme" id="theme">`) {
		t.Errorf("index.html has no theme control in the top bar")
	}
}

// goodCSS is a small stylesheet that keeps every rule; each case below
// breaks one.
const goodCSS = `:root { color-scheme: light; --ground: #ffffff; --ink: #14161a; --muted: #5c6370; --done: #1e7a48; --attention: #8a5a00; --attention-ground: #fff3d1; --scrim: #14161a73; }
@media (prefers-color-scheme: dark) {
  :root:not([data-theme="light"]) { color-scheme: dark; --ground: #10121a; --ink: #e8eaee; --muted: #9aa1ad; --done: #6cc794; --attention: #f0c56a; --attention-ground: #3a2e10; --scrim: #000000a6; }
}
:root[data-theme="dark"] { color-scheme: dark; --ground: #10121a; --ink: #e8eaee; --muted: #9aa1ad; --done: #6cc794; --attention: #f0c56a; --attention-ground: #3a2e10; --scrim: #000000a6; }
@font-face { font-family: "IBM Plex Mono"; src: url("/fonts/IBMPlexMono-Regular.woff2") format("woff2"); }
/* A comment with a { brace and #fff. */
body { background: var(--ground); color: var(--ink); font: 14px/22px Inter, sans-serif; }
.muted, td[data-label]::before { color: var(--muted); content: attr(data-label) ": "; }
.dot { border: 2px solid var(--done); }
.back { background: var(--scrim); }
.stale { color: var(--attention); background: var(--attention-ground); }
.id { font: 12px/18px "IBM Plex Mono", monospace; border-color: transparent; }
@media (max-width: 800px) { .muted { font-size: 16px; } }
`

var goodLists = styleRules{attention: []string{".stale"}, mono: []string{".id"}, status: []string{"--done", "--muted"}}

func TestStylesheetCheckFailsOnEachViolation(t *testing.T) {
	if problems := checkStylesheet(goodCSS, goodLists); len(problems) > 0 {
		t.Fatalf("the good stylesheet fails: %v", problems)
	}
	for _, tc := range []struct{ name, from, to, want string }{
		{"a raw hex colour", "", ".x { color: #12345a; }", `raw colour "#12345a" outside the token blocks: .x { color: #12345a }`},
		{"a raw colour function", "", ".x { background: rgb(0 0 0 / 50%); }", `raw colour "rgb(" outside the token blocks`},
		{"a named colour", "", ".x { border: 1px solid Red; }", `raw colour "Red" outside the token blocks`},
		{"a role only in light", "--done: #6cc794; --attention: #f0c56a; --attention-ground: #3a2e10; --scrim: #000000a6; }\n}", "--attention: #f0c56a; --attention-ground: #3a2e10; --scrim: #000000a6; }\n}", "role --done is in the light block and not the dark block"},
		{"a role only in dark", "--ink: #14161a; ", "", "role --ink is in the dark block and not the light block"},
		{"dark blocks that disagree", `:root[data-theme="dark"] { color-scheme: dark; --ground: #10121a;`, `:root[data-theme="dark"] { color-scheme: dark; --ground: #0a0a0a;`, `the dark blocks disagree on --ground: "#10121a" and "#0a0a0a"`},
		{"no dark block", "", "", "no dark token block"},
		{"a token that is not hex", "--ink: #14161a;", "--ink: rgb(20 22 26);", `token --ink is "rgb(20 22 26)" in the light block, not a hex colour`},
		{"an unknown token", "", ".x { color: var(--nope); }", "unknown token --nope in .x { color }"},
		{"text under 4.5:1", "--muted: #5c6370;", "--muted: #9aa1ad;", "text --muted on --ground is 2.60:1 in light, under 4.5:1"},
		{"a paired text under 4.5:1", "--attention: #8a5a00;", "--attention: #d09a30;", "text --attention on --attention-ground is 2.28:1 in light, under 4.5:1 (.stale)"},
		{"a status mark under 3:1", "--done: #6cc794; --attention: #f0c56a;", "--done: #1a1f2a; --attention: #f0c56a;", "status mark --done on --ground is 1.13:1 in dark, under 3:1"},
		{"a ground set alone", "", ".row { background: var(--ink); }", "text --muted on --ink is 3.00:1 in light, under 4.5:1"},
		{"the attention role off its list", "", ".y { border-left: 4px solid var(--attention); }", "attention role on .y, which is not in its list"},
		{"the mono font off its list", "", ".z, .id { font-family: \"IBM Plex Mono\", monospace; }", "mono font on .z, which is not in its list"},
		{"a generic monospace off its list", "", "pre { font: 12px ui-monospace, monospace; }", "mono font on pre, which is not in its list"},
		{"an unclosed rule", "", ".x { color: var(--ink);", "stylesheet: unbalanced or unclosed braces"},
		{"a stray brace", "", "}", "stylesheet: unbalanced or unclosed braces"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			css := goodCSS + tc.to
			if tc.from != "" {
				css = strings.Replace(goodCSS, tc.from, tc.to, 1)
			}
			if tc.name == "no dark block" {
				css = regexp.MustCompile(`(?s)@media \(prefers-color-scheme: dark\).*?\n}\n:root\[data-theme="dark"\][^\n]*\n`).ReplaceAllString(goodCSS, "")
			}
			if css == goodCSS {
				t.Fatal("the case changed nothing")
			}
			problems := checkStylesheet(css, goodLists)
			if !strings.Contains(strings.Join(problems, "\n"), tc.want) {
				t.Fatalf("problems %q, want one containing %q", problems, tc.want)
			}
		})
	}
}

func TestContrastMatchesWCAG(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		want float64
	}{{"#000000ff", "#ffffff", 21}, {"#fff", "#fff", 1}, {"#767676ff", "#ffffff", 4.54}} {
		a, _, okA := parseHex(tc.a)
		b, _, okB := parseHex(tc.b)
		if got := contrast(a, b); !okA || !okB || got < tc.want-0.01 || got > tc.want+0.01 {
			t.Errorf("contrast(%s, %s) = %.3f, want %.2f", tc.a, tc.b, got, tc.want)
		}
	}
	if _, alpha, ok := parseHex("#0000007f"); !ok || alpha < 0.49 || alpha > 0.5 {
		t.Errorf("alpha of #0000007f = %v %v", alpha, ok)
	}
}

// The browser's theme colours are the grounds of the two token blocks, and
// the installed app's are the light ground and accent.
func TestThemeColoursMatchTheTokens(t *testing.T) {
	rules, err := parseCSS(shippedCSS(t))
	if err != nil {
		t.Fatal(err)
	}
	themes, problems := themeTokens(rules)
	if len(problems) > 0 {
		t.Fatal(problems)
	}
	page, _ := fs.ReadFile(static, "static/index.html")
	metas := regexp.MustCompile(`<meta name="theme-color" content="([^"]+)" media="\(prefers-color-scheme: (light|dark)\)">`).FindAllStringSubmatch(string(page), -1)
	if len(metas) != 2 || strings.Count(string(page), `name="theme-color"`) != 2 {
		t.Fatalf("index.html theme colours %q, want one for light and one for dark", metas)
	}
	for _, m := range metas {
		if want := themes[m[2]]["--ground"]; m[1] != want {
			t.Errorf("%s theme colour %s, want the %s ground %s", m[2], m[1], m[2], want)
		}
	}
	raw, _ := fs.ReadFile(static, "static/manifest.webmanifest")
	var manifest struct {
		Background string `json:"background_color"`
		Theme      string `json:"theme_color"`
	}
	if err := json.Unmarshal(raw, &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest.Background != themes["light"]["--ground"] || manifest.Theme != themes["light"]["--accent"] {
		t.Errorf("manifest colours %+v, want the light ground and accent", manifest)
	}
}

// fontFiles pins each bundled font by its SHA-256: Inter 4.1's variable
// upright file and IBM Plex Mono 2.5.0's Regular, both from their releases.
var fontFiles = map[string]string{
	"/fonts/InterVariable.woff2":       "693b77d4f32ee9b8bfc995589b5fad5e99adf2832738661f5402f9978429a8e3",
	"/fonts/IBMPlexMono-Regular.woff2": "ba204497f16b6d334cee9d1e963a831b73e3a56e1d6300a8489d18df7214b350",
}

func TestFontsAreServedPinnedAndLicensed(t *testing.T) {
	d := newDashboard(newFakeControl(t).client())
	for route, sum := range fontFiles {
		res, body := d.get(t, "GET", "127.0.0.1:7332", route)
		got := sha256.Sum256([]byte(body))
		if res.StatusCode != 200 || res.Header.Get("Content-Type") != "font/woff2" || hex.EncodeToString(got[:]) != sum {
			t.Errorf("GET %s = %d %s, sha256 %x, want 200 font/woff2 %s", route, res.StatusCode, res.Header.Get("Content-Type"), got, sum)
		}
		name := strings.TrimSuffix(strings.TrimPrefix(route, "/fonts/"), ".woff2")
		licence, err := fs.ReadFile(static, "static/fonts/"+strings.TrimSuffix(name, "-Regular")+"-OFL.txt")
		if err != nil || !strings.Contains(string(licence), "SIL OPEN FONT LICENSE Version 1.1") {
			t.Errorf("%s has no SIL Open Font License beside it: %v", route, err)
		}
	}
	files, err := fs.ReadDir(static, "static/fonts")
	if err != nil || len(files) != 2*len(fontFiles) {
		t.Errorf("static/fonts holds %d files (%v), want each pinned font and its licence", len(files), err)
	}
}
