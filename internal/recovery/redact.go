package recovery

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Redacted replaces what Redact removes.
const Redacted = "[redacted]"

// secretPatterns match credentials as they appear in logs and screens:
// private key blocks, provider tokens, bearer and basic headers, URL
// credentials, a secret-named option's or key's value, and paths to
// credential files.
var secretPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?(?:-----END [A-Z0-9 ]*PRIVATE KEY-----|\z)`),
	regexp.MustCompile(`(?s)\A.*?-----END [A-Z0-9 ]*PRIVATE KEY-----`),
	regexp.MustCompile(`\b(?:gh[pousr]_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,})`),
	regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{16,}`),
	regexp.MustCompile(`\b(?:AKIA|ASIA)[A-Z0-9]{16}\b`),
	regexp.MustCompile(`\bxox[abprs]-[A-Za-z0-9-]{10,}`),
	regexp.MustCompile(`\bglpat-[A-Za-z0-9_-]{20,}`),
	regexp.MustCompile(`\bAIza[A-Za-z0-9_-]{30,}`),
	regexp.MustCompile(`\b[0-9]{8,10}:[A-Za-z0-9_-]{35}\b`),
	regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}`),
	regexp.MustCompile(`(?i)\b(?:bearer|basic|token)\s+[A-Za-z0-9._~+/=-]{16,}`),
	regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.-]*://[^/\s:@]+:[^/\s@]+@`),
	regexp.MustCompile(`(?i)--?[a-z0-9-]*(?:api[_-]?key|token|secret|passw(?:or)?d)[a-z0-9-]*[ =]+` + secretValue),
	regexp.MustCompile(`(?i)\b[A-Za-z0-9_.-]*(?:api[_-]?key|token|secret|passw(?:or)?d|credential|auth)[A-Za-z0-9_.-]*["']?\s*[:=]\s*` + secretValue),
	regexp.MustCompile(`(?i)(?:~|\$HOME|/)[^\s"'<>:]*/(?:\.ssh/[^\s"'<>]+|\.netrc|\.git-credentials|[^\s"'<>/]*(?:api-key|apikey|token|secret|credential|password)[^\s"'<>/]*|[^\s"'<>/]+\.(?:pem|key|p12))`),
}

// secretValue is a secret's value: quoted through its closing quote, or
// else one word.
const secretValue = `(?:"(?:[^"\\\n]|\\.)*"?|'(?:[^'\\\n]|\\.)*'?|[^\s"',;]+)`

// Redact is s without the credentials secretPatterns match: tokens, keys,
// secret values and credential file paths, each replaced by Redacted. It
// errs toward removing: evidence never needs a secret.
func Redact(s string) string {
	for _, re := range secretPatterns {
		s = re.ReplaceAllString(s, Redacted)
	}
	return s
}

// Clip is s, redacted, cut to at most max bytes on a rune boundary, its end
// replaced by Cut.
func Clip(s string, max int) string {
	s = Redact(s)
	if len(s) <= max {
		return s
	}
	return s[:cutAt(s, max-len(Cut), false)] + Cut
}

// ClipTail is Clip keeping the end of s, the newest lines of a log or
// screen, its start replaced by Cut.
func ClipTail(s string, max int) string { return tail(Redact(s), max) }

// tail is s cut to its last max bytes, marked, on a rune boundary.
func tail(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return Cut + s[cutAt(s, len(s)-(max-len(Cut)), true):]
}

// Cut marks where Clip or ClipTail cut text.
const Cut = "[…cut]"

// cutAt moves byte offset i onto a rune boundary, forward when up, else
// back, within s.
func cutAt(s string, i int, up bool) int {
	i = min(max(i, 0), len(s))
	for i > 0 && i < len(s) && !utf8.RuneStart(s[i]) {
		if up {
			i++
		} else {
			i--
		}
	}
	return i
}

// plain reports whether s holds no control or format characters, such as
// bidirectional overrides, which no answer field needs.
func plain(s string) bool {
	return !strings.ContainsFunc(s, func(r rune) bool { return unicode.In(r, unicode.Cc, unicode.Cf) })
}
