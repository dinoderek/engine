package ui

import (
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// The stylesheet check reads app.css into rules and holds it to the style
// rules in docs/dashboard-style.md: colours only as role tokens, light and
// dark defining the same roles, legible pairs in both themes, and the
// attention role and the mono font only on their listed selectors.

// cssRule is one rule: the @media prelude around it, or the at-rule it is
// (such as @font-face), its selectors and its declarations in order.
type cssRule struct {
	media, at string
	selectors []string
	decls     [][2]string
}

// parseCSS reads a stylesheet without comments into its rules. It knows
// @media blocks, other at-rules with declarations, and plain rules.
func parseCSS(src string) ([]cssRule, error) {
	src = regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(src, "")
	return parseBlock(src, "")
}

func parseBlock(src, media string) ([]cssRule, error) {
	var rules []cssRule
	for {
		open := findTop(src, 0, "{}")
		if open < 0 {
			if strings.TrimSpace(src) != "" {
				return nil, fmt.Errorf("stylesheet: text outside any rule: %.40q", strings.TrimSpace(src))
			}
			return rules, nil
		}
		closing := matchBrace(src, open)
		if src[open] != '{' || closing < 0 {
			return nil, fmt.Errorf("stylesheet: unbalanced or unclosed braces near %.40q", strings.TrimSpace(src[:open+1]))
		}
		prelude, body := strings.Join(strings.Fields(src[:open]), " "), src[open+1:closing]
		src = src[closing+1:]
		if after, ok := strings.CutPrefix(prelude, "@media "); ok {
			inner, err := parseBlock(body, after)
			if err != nil {
				return nil, err
			}
			rules = append(rules, inner...)
			continue
		}
		r := cssRule{media: media, decls: parseDecls(body)}
		if strings.HasPrefix(prelude, "@") {
			r.at = prelude
		} else {
			r.selectors = splitTop(prelude, ',')
		}
		rules = append(rules, r)
	}
}

// findTop returns the index of the first of chars in s at or after from,
// outside quotes and parentheses, or -1.
func findTop(s string, from int, chars string) int {
	depth, quote := 0, byte(0)
	for i := from; i < len(s); i++ {
		c := s[i]
		switch {
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
		case c == '(':
			depth++
		case c == ')':
			depth--
		case depth == 0 && strings.IndexByte(chars, c) >= 0:
			return i
		}
	}
	return -1
}

// matchBrace returns the index of the brace that closes the one at open.
func matchBrace(s string, open int) int {
	depth := 0
	for i := open; i >= 0 && i < len(s); i++ {
		i = findTop(s, i, "{}")
		if i < 0 {
			return -1
		}
		if s[i] == '{' {
			depth++
			continue
		}
		if depth--; depth == 0 {
			return i
		}
	}
	return -1
}

// splitTop splits s at sep outside quotes and parentheses, trimming each part.
func splitTop(s string, sep byte) []string {
	var parts []string
	for {
		i := findTop(s, 0, string(sep))
		if i < 0 {
			break
		}
		parts = append(parts, strings.TrimSpace(s[:i]))
		s = s[i+1:]
	}
	if t := strings.TrimSpace(s); t != "" {
		parts = append(parts, t)
	}
	return parts
}

func parseDecls(body string) [][2]string {
	var decls [][2]string
	for _, d := range splitTop(body, ';') {
		if prop, value, ok := strings.Cut(d, ":"); ok {
			decls = append(decls, [2]string{strings.ToLower(strings.TrimSpace(prop)), strings.Join(strings.Fields(value), " ")})
		}
	}
	return decls
}

// styleRules are the lists the check holds a stylesheet to.
type styleRules struct {
	attention []string // selectors allowed to use the attention roles
	mono      []string // selectors allowed to use the mono font
	status    []string // roles that mark a state: each reaches 3:1 on every ground
}

// A token block is a :root rule that defines custom properties. It is dark
// under the dark colour-scheme query or when it names the dark choice.
func tokenBlock(r cssRule) bool {
	if r.at != "" || len(r.selectors) == 0 {
		return false
	}
	for _, s := range r.selectors {
		if !strings.HasPrefix(s, ":root") {
			return false
		}
	}
	return slices.ContainsFunc(r.decls, func(d [2]string) bool { return strings.HasPrefix(d[0], "--") })
}

func themeOf(r cssRule) string {
	media := strings.ReplaceAll(r.media, " ", "")
	if strings.Contains(media, "prefers-color-scheme:dark") || slices.ContainsFunc(r.selectors, func(s string) bool { return strings.Contains(s, `data-theme="dark"`) }) {
		return "dark"
	}
	return "light"
}

var hexColour = regexp.MustCompile(`^#([0-9a-fA-F]{3}|[0-9a-fA-F]{6}|[0-9a-fA-F]{8})$`)

// themeTokens returns each theme's role values. Every token block of a
// theme must agree, every value must be a hex colour, and light and dark
// must define the same roles.
func themeTokens(rules []cssRule) (map[string]map[string]string, []string) {
	themes, problems := map[string]map[string]string{}, []string(nil)
	for _, r := range rules {
		if !tokenBlock(r) {
			continue
		}
		theme := themeOf(r)
		block := map[string]string{}
		for _, d := range r.decls {
			if !strings.HasPrefix(d[0], "--") {
				continue
			}
			block[d[0]] = strings.ToLower(d[1])
			if !hexColour.MatchString(d[1]) {
				problems = append(problems, fmt.Sprintf("token %s is %q in the %s block, not a hex colour", d[0], d[1], theme))
			}
		}
		if seen, ok := themes[theme]; ok {
			problems = append(problems, disagree(theme, seen, block)...)
			continue
		}
		themes[theme] = block
	}
	for _, pair := range [][2]string{{"light", "dark"}, {"dark", "light"}} {
		if themes[pair[0]] == nil {
			problems = append(problems, "no "+pair[0]+" token block")
			continue
		}
		for _, role := range sortedKeys(themes[pair[0]]) {
			if _, ok := themes[pair[1]][role]; !ok && themes[pair[1]] != nil {
				problems = append(problems, fmt.Sprintf("role %s is in the %s block and not the %s block", role, pair[0], pair[1]))
			}
		}
	}
	return themes, problems
}

func disagree(theme string, a, b map[string]string) []string {
	var problems []string
	for _, role := range sortedKeys(merge(a, b)) {
		if a[role] != b[role] {
			problems = append(problems, fmt.Sprintf("the %s blocks disagree on %s: %q and %q", theme, role, a[role], b[role]))
		}
	}
	return problems
}

func merge(a, b map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range a {
		out[k] = v
	}
	for k, v := range b {
		out[k] = v
	}
	return out
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// checkStylesheet returns every way src breaks the style rules, each a
// message naming the rule and the selector or tokens at fault.
func checkStylesheet(src string, lists styleRules) []string {
	rules, err := parseCSS(src)
	if err != nil {
		return []string{err.Error()}
	}
	themes, problems := themeTokens(rules)
	for _, r := range rules {
		problems = append(problems, ruleProblems(r, themes["light"], lists)...)
	}
	return append(problems, contrastProblems(rules, themes, lists.status)...)
}

var (
	quoted    = regexp.MustCompile(`"[^"]*"|'[^']*'`)
	rawColour = regexp.MustCompile(`#[0-9a-fA-F]{3,8}\b|\b(?:rgba?|hsla?|hwb|lab|lch|oklab|oklch|color)\(`)
	word      = regexp.MustCompile(`[-\w]+\(?`)
	tokenUse  = regexp.MustCompile(`var\(\s*(--[-\w]+)`)
)

// ruleProblems checks one rule's declarations: raw colours outside token
// definitions, unknown tokens, and the attention and mono lists.
func ruleProblems(r cssRule, roles map[string]string, lists styleRules) []string {
	var problems []string
	where := r.at
	if where == "" {
		where = strings.Join(r.selectors, ", ")
	}
	for _, d := range r.decls {
		if tokenBlock(r) && strings.HasPrefix(d[0], "--") {
			continue
		}
		if raw := findRawColour(d[1]); raw != "" {
			problems = append(problems, fmt.Sprintf("raw colour %q outside the token blocks: %s { %s: %s }", raw, where, d[0], d[1]))
		}
		for _, m := range tokenUse.FindAllStringSubmatch(d[1], -1) {
			if _, ok := roles[m[1]]; !ok && roles != nil {
				problems = append(problems, fmt.Sprintf("unknown token %s in %s { %s }", m[1], where, d[0]))
			}
		}
		if r.at == "" && strings.Contains(d[1], "var(--attention") {
			problems = append(problems, unlisted("attention role", r.selectors, lists.attention)...)
		}
		if r.at == "" && (d[0] == "font" || d[0] == "font-family") && monoFont(d[1]) {
			problems = append(problems, unlisted("mono font", r.selectors, lists.mono)...)
		}
	}
	return problems
}

func findRawColour(value string) string {
	value = quoted.ReplaceAllString(value, `""`)
	if m := rawColour.FindString(value); m != "" {
		return m
	}
	for _, w := range word.FindAllString(value, -1) {
		if namedColours[strings.ToLower(w)] {
			return w
		}
	}
	return ""
}

func monoFont(value string) bool {
	v := strings.ToLower(value)
	return strings.Contains(v, "plex mono") || strings.Contains(v, "monospace")
}

func unlisted(what string, selectors, allowed []string) []string {
	var problems []string
	for _, s := range selectors {
		if !slices.Contains(allowed, s) {
			problems = append(problems, fmt.Sprintf("%s on %s, which is not in its list", what, s))
		}
	}
	return problems
}

// contrastProblems checks, in each theme, every text colour against the
// ground it sits on, and every status role against every ground. A rule
// that sets both a colour and a background pairs them; a colour set alone
// sits on every ground, which is any background set alone, and the body's.
func contrastProblems(rules []cssRule, themes map[string]map[string]string, status []string) []string {
	var paired []contrastPair
	var texts, grounds []string
	for _, r := range rules {
		if tokenBlock(r) || r.at != "" {
			continue
		}
		text, ground := ruleToken(r, "color"), ruleToken(r, "background", "background-color")
		body := slices.Contains(r.selectors, "body")
		switch {
		case text != "" && ground != "":
			paired = append(paired, contrastPair{text, ground, strings.Join(r.selectors, ", ")})
		case text != "":
			texts = append(texts, text)
		case ground != "":
			grounds = append(grounds, ground)
		}
		if body {
			texts, grounds = append(texts, text), append(grounds, ground)
		}
	}
	var problems []string
	for _, theme := range []string{"light", "dark"} {
		tokens := themes[theme]
		ground := opaque(tokens, grounds)
		for _, p := range paired {
			problems = append(problems, pairProblem(tokens, theme, p, 4.5, "text")...)
		}
		for _, text := range unique(texts) {
			for _, g := range ground {
				problems = append(problems, pairProblem(tokens, theme, contrastPair{fg: text, bg: g}, 4.5, "text")...)
			}
		}
		for _, role := range status {
			for _, g := range ground {
				problems = append(problems, pairProblem(tokens, theme, contrastPair{fg: role, bg: g}, 3, "status mark")...)
			}
		}
	}
	return problems
}

// ruleToken is the role a rule's first matching declaration uses, or "".
func ruleToken(r cssRule, props ...string) string {
	for _, d := range r.decls {
		if slices.Contains(props, d[0]) {
			if m := tokenUse.FindStringSubmatch(d[1]); m != nil {
				return m[1]
			}
		}
	}
	return ""
}

// opaque keeps the grounds a text can sit on: a translucent one, such as
// the scrim that dims the page, only dims what lies under it.
func opaque(tokens map[string]string, grounds []string) []string {
	var out []string
	for _, g := range unique(grounds) {
		if _, alpha, ok := parseHex(tokens[g]); ok && alpha == 1 {
			out = append(out, g)
		}
	}
	return out
}

func unique(s []string) []string {
	out := slices.Clone(s)
	slices.Sort(out)
	return slices.DeleteFunc(slices.Compact(out), func(v string) bool { return v == "" })
}

// contrastPair is a foreground role on a ground role, and the rule that
// pairs them, if one does.
type contrastPair struct{ fg, bg, where string }

func pairProblem(tokens map[string]string, theme string, p contrastPair, least float64, what string) []string {
	fg, bg, where := p.fg, p.bg, p.where
	a, alphaA, okA := parseHex(tokens[fg])
	b, alphaB, okB := parseHex(tokens[bg])
	if where != "" {
		where = " (" + where + ")"
	}
	if !okA || !okB || alphaA != 1 || alphaB != 1 {
		return []string{fmt.Sprintf("%s %s on %s in %s has no opaque colours to measure%s", what, fg, bg, theme, where)}
	}
	if ratio := contrast(a, b); ratio < least {
		return []string{fmt.Sprintf("%s %s on %s is %.2f:1 in %s, under %g:1%s", what, fg, bg, ratio, theme, least, where)}
	}
	return nil
}

// parseHex reads #rgb, #rrggbb or #rrggbbaa into channels and an alpha.
func parseHex(s string) ([3]float64, float64, bool) {
	if !hexColour.MatchString(s) {
		return [3]float64{}, 0, false
	}
	h := s[1:]
	if len(h) == 3 {
		h = string([]byte{h[0], h[0], h[1], h[1], h[2], h[2]})
	}
	alpha := 1.0
	if len(h) == 8 {
		a, _ := strconv.ParseUint(h[6:], 16, 8)
		alpha = float64(a) / 255
	}
	var rgb [3]float64
	for i := range rgb {
		v, _ := strconv.ParseUint(h[2*i:2*i+2], 16, 8)
		rgb[i] = float64(v) / 255
	}
	return rgb, alpha, true
}

// contrast is the WCAG 2 contrast ratio of two sRGB colours.
func contrast(a, b [3]float64) float64 {
	la, lb := luminance(a), luminance(b)
	return (math.Max(la, lb) + 0.05) / (math.Min(la, lb) + 0.05)
}

func luminance(c [3]float64) float64 {
	weights := [3]float64{0.2126, 0.7152, 0.0722}
	var l float64
	for i, v := range c {
		if v <= 0.04045 {
			v /= 12.92
		} else {
			v = math.Pow((v+0.055)/1.055, 2.4)
		}
		l += weights[i] * v
	}
	return l
}

// namedColours are CSS's named colours: a raw colour like any other.
var namedColours = func() map[string]bool {
	m := map[string]bool{}
	for _, n := range strings.Fields(`aliceblue antiquewhite aqua aquamarine azure beige bisque black blanchedalmond blue
		blueviolet brown burlywood cadetblue chartreuse chocolate coral cornflowerblue cornsilk crimson cyan darkblue
		darkcyan darkgoldenrod darkgray darkgreen darkgrey darkkhaki darkmagenta darkolivegreen darkorange darkorchid
		darkred darksalmon darkseagreen darkslateblue darkslategray darkslategrey darkturquoise darkviolet deeppink
		deepskyblue dimgray dimgrey dodgerblue firebrick floralwhite forestgreen fuchsia gainsboro ghostwhite gold
		goldenrod gray green greenyellow grey honeydew hotpink indianred indigo ivory khaki lavender lavenderblush
		lawngreen lemonchiffon lightblue lightcoral lightcyan lightgoldenrodyellow lightgray lightgreen lightgrey
		lightpink lightsalmon lightseagreen lightskyblue lightslategray lightslategrey lightsteelblue lightyellow lime
		limegreen linen magenta maroon mediumaquamarine mediumblue mediumorchid mediumpurple mediumseagreen
		mediumslateblue mediumspringgreen mediumturquoise mediumvioletred midnightblue mintcream mistyrose moccasin
		navajowhite navy oldlace olive olivedrab orange orangered orchid palegoldenrod palegreen paleturquoise
		palevioletred papayawhip peachpuff peru pink plum powderblue purple rebeccapurple red rosybrown royalblue
		saddlebrown salmon sandybrown seagreen seashell sienna silver skyblue slateblue slategray slategrey snow
		springgreen steelblue tan teal thistle tomato turquoise violet wheat white whitesmoke yellow yellowgreen
		canvas canvastext linktext visitedtext activetext buttonface buttontext buttonborder field fieldtext highlight
		highlighttext selecteditem selecteditemtext mark marktext graytext accentcolor accentcolortext`) {
		m[n] = true
	}
	return m
}()
