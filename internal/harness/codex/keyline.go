package codex

import (
	"fmt"
	"slices"
	"strings"
)

// workspaceWrite is the sandbox mode a keyed session's permissions profile
// keeps.
const workspaceWrite = "workspace-write"

// keyBlocked are the launch line's flags a keyed session refuses: each
// turns the sandbox off, or brings another login, provider or profile.
var keyBlocked = []string{"--dangerously-bypass-approvals-and-sandbox", "--yolo", "--full-auto", "--oss",
	"--local-provider", "-p", "--profile"}

// keyBlockedConfig are the -c keys a keyed session refuses, by name or as a
// table's prefix (ending in a dot): each replaces the login, the provider,
// its endpoint or the permissions profile that hides the key.
var keyBlockedConfig = []string{"default_permissions", "permissions.", "model_provider", "model_providers.",
	"openai_base_url", "chatgpt_base_url", "forced_login_method", "forced_chatgpt_workspace_id",
	"cli_auth_credentials_store", "profile", "profiles."}

// word is one shell word of a line: its unquoted text, and where it sits.
type word struct {
	text       string
	start, end int
}

// keyLine is line without its workspace-write sandbox mode (--sandbox, -s
// or -c sandbox_mode), which would override the key's permissions profile,
// or an error naming the first thing a keyed session cannot keep.
func keyLine(line string) (string, error) {
	words, err := shellWords(line)
	if err != nil {
		return "", fmt.Errorf("hosts.toml's codex launch line: %w", err)
	}
	var kept []string
	for i := 0; i < len(words); i++ {
		flag, value, n := option(words, i)
		drop, err := keyOption(flag, value)
		if err != nil {
			return "", fmt.Errorf("hosts.toml's codex launch line has %s, which a session on an API key cannot run with: %w",
				line[words[i].start:words[i+n-1].end], err)
		}
		if !drop {
			kept = append(kept, line[words[i].start:words[i].end])
			continue
		}
		i += n - 1
	}
	return strings.Join(kept, " "), nil
}

// option reads the option at words[i]: its flag, its value (for --sandbox,
// -s, -c and --config, attached or the next word) and how many words it
// takes. Any other word is its own flag, with no value.
func option(words []word, i int) (flag, value string, n int) {
	w := words[i].text
	for _, f := range []string{"--sandbox", "--config"} {
		if v, ok := strings.CutPrefix(w, f+"="); ok {
			return f, v, 1
		}
	}
	for _, f := range []string{"-s", "-c"} {
		if v, ok := strings.CutPrefix(w, f); ok && v != "" && !strings.HasPrefix(w, "--") {
			return f, v, 1
		}
	}
	if slices.Contains([]string{"--sandbox", "-s", "--config", "-c"}, w) && i+1 < len(words) {
		return w, words[i+1].text, 2
	}
	return w, "", 1
}

// keyOption decides one option: drop is a workspace-write sandbox mode,
// which the permissions profile keeps; an error is one a keyed session
// cannot keep.
func keyOption(flag, value string) (drop bool, err error) {
	if slices.Contains(keyBlocked, flag) {
		return false, fmt.Errorf("it turns the sandbox off or brings its own login, provider or profile")
	}
	mode := value
	switch flag {
	case "--sandbox", "-s":
	case "--config", "-c":
		key, v, _ := strings.Cut(value, "=")
		key = strings.TrimSpace(key)
		for _, b := range keyBlockedConfig {
			if key == b || strings.HasSuffix(b, ".") && strings.HasPrefix(key, b) {
				return false, fmt.Errorf("it overrides %s, which the key's home sets", key)
			}
		}
		if key != "sandbox_mode" {
			return false, nil
		}
		mode = strings.Trim(strings.TrimSpace(v), `"'`)
	default:
		return false, nil
	}
	if mode != workspaceWrite {
		return false, fmt.Errorf("its sandbox mode is %q, and only %s hides the key", mode, workspaceWrite)
	}
	return true, nil
}

// shellWords splits line as sh would into words, keeping each one's span:
// single quotes, double quotes with backslash escapes, and backslash
// escapes outside quotes. It expands nothing.
func shellWords(line string) ([]word, error) {
	var words []word
	var cur strings.Builder
	start, quote := -1, byte(0)
	for i := 0; i < len(line); i++ {
		c := line[i]
		switch {
		case quote == '\'' && c == '\'', quote == '"' && c == '"':
			quote = 0
		case quote == '\'':
			cur.WriteByte(c)
		case c == '\\' && i+1 < len(line) && (quote == 0 || strings.IndexByte(`"\$`+"`", line[i+1]) >= 0):
			i++
			cur.WriteByte(line[i])
		case quote == 0 && (c == ' ' || c == '\t' || c == '\n'):
			if start >= 0 {
				words = append(words, word{cur.String(), start, i})
				cur.Reset()
				start = -1
			}
			continue
		case quote == 0 && (c == '\'' || c == '"'):
			quote = c
		default:
			cur.WriteByte(c)
		}
		if start < 0 {
			start = i
		}
	}
	if quote != 0 {
		return nil, fmt.Errorf("unterminated %c quote", quote)
	}
	if start >= 0 {
		words = append(words, word{cur.String(), start, len(line)})
	}
	return words, nil
}
