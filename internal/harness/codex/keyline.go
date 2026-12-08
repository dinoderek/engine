package codex

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// workspaceWrite is the sandbox mode a keyed session's permissions profile
// keeps.
const workspaceWrite = "workspace-write"

// keyFlags are the options a keyed launch line may have, by every name, as
// what each is; anything else on the line refuses the launch. Every one but
// the last two takes a value.
var keyFlags = map[string]string{
	"-m": "model", "--model": "model",
	"-a": "approval", "--ask-for-approval": "approval",
	"-c": "config", "--config": "config",
	"-s": "sandbox", "--sandbox": "sandbox",
	"--search": "search", "--no-alt-screen": "no-alt-screen",
}

// keyConfig are the -c keys a keyed line may set, whole or as a table
// whose name ends in a dot. None reaches the login, the provider or the
// permissions profile; sandbox_mode may only be workspace-write, which the
// line loses.
var keyConfig = []string{"model", "model_reasoning_effort", "model_reasoning_summary", "model_verbosity",
	"approvals_reviewer", "approval_policy", "sandbox_mode", "sandbox_workspace_write.network_access", "notice."}

// keyConfigName is a -c key spelled plainly: no quoted part, which could
// name any key.
var keyConfigName = regexp.MustCompile(`^[a-z0-9_]+(\.[a-z0-9_]+)*$`)

// word is one shell word of a line: its unquoted text, and where it sits.
type word struct {
	text       string
	start, end int
}

// keyOpt is one option of a keyed line: what it is, its value, and the
// words it takes.
type keyOpt struct {
	kind, value string
	n           int
}

// keyLine is line without its workspace-write sandbox mode (--sandbox, -s
// or -c sandbox_mode), which would override the key's permissions profile,
// or an error naming the first word a keyed session cannot keep.
func keyLine(line string) (string, error) {
	kept, _, err := keyOptions(line)
	return strings.Join(kept, " "), err
}

// keyLineConfig is the -c values line keeps for a keyed session, for the
// isolation probe to run under.
func keyLineConfig(line string) ([]string, error) {
	_, config, err := keyOptions(line)
	return config, err
}

// keyOptions reads line: the words it keeps as written, and the values of
// its kept -c options.
func keyOptions(line string) (kept, config []string, err error) {
	words, err := shellWords(line)
	if err != nil {
		return nil, nil, fmt.Errorf("hosts.toml's codex launch line: %w", err)
	}
	if len(words) > 0 {
		kept = append(kept, line[words[0].start:words[0].end])
	}
	for i := 1; i < len(words); {
		o, err := keyOption(words, i)
		if err == nil {
			err = o.check()
		}
		if err != nil {
			last := min(i+max(o.n, 1), len(words)) - 1
			return nil, nil, fmt.Errorf("hosts.toml's codex launch line has %s, which a session on an API key cannot run with: %w",
				line[words[i].start:words[last].end], err)
		}
		if !o.dropped() {
			kept = append(kept, line[words[i].start:words[i+o.n-1].end])
			if o.kind == "config" {
				config = append(config, o.value)
			}
		}
		i += o.n
	}
	return kept, config, nil
}

// keyOption reads the option at words[i], in any form Codex reads:
// --name=value, --name value, -xvalue, -x=value or -x value.
func keyOption(words []word, i int) (keyOpt, error) {
	w := words[i].text
	name, value, attached := w, "", false
	switch {
	case strings.HasPrefix(w, "--"):
		name, value, attached = strings.Cut(w, "=")
	case strings.HasPrefix(w, "-") && len(w) > 2:
		name, value, attached = w[:2], strings.TrimPrefix(w[2:], "="), true
	case !strings.HasPrefix(w, "-"):
		return keyOpt{n: 1}, fmt.Errorf("it is not an option")
	}
	kind, ok := keyFlags[name]
	if !ok {
		return keyOpt{n: 1}, fmt.Errorf("%s is not an option a keyed session keeps", name)
	}
	valued := kind != "search" && kind != "no-alt-screen"
	switch {
	case !valued && attached:
		return keyOpt{n: 1}, fmt.Errorf("%s takes no value", name)
	case !valued || attached:
		return keyOpt{kind: kind, value: value, n: 1}, nil
	case i+1 >= len(words):
		return keyOpt{n: 1}, fmt.Errorf("%s has no value", name)
	}
	return keyOpt{kind: kind, value: words[i+1].text, n: 2}, nil
}

// check refuses an option value a keyed session cannot keep.
func (o keyOpt) check() error {
	switch o.kind {
	case "approval":
		return checkApproval(o.value)
	case "sandbox":
		return checkSandbox(o.value)
	case "config":
		key, value, _ := strings.Cut(o.value, "=")
		key = strings.TrimSpace(key)
		if !keyConfigName.MatchString(key) {
			return fmt.Errorf("-c key %q is not spelled plainly", key)
		}
		if !slices.ContainsFunc(keyConfig, func(k string) bool { return key == k || strings.HasSuffix(k, ".") && strings.HasPrefix(key, k) }) {
			return fmt.Errorf("it sets %s, which a keyed session does not", key)
		}
		switch key {
		case "sandbox_mode":
			return checkSandbox(tomlWord(value))
		case "approval_policy":
			return checkApproval(tomlWord(value))
		}
	}
	return nil
}

// dropped is a workspace-write sandbox mode, which the profile keeps.
func (o keyOpt) dropped() bool {
	return o.kind == "sandbox" || o.kind == "config" && strings.TrimSpace(strings.SplitN(o.value, "=", 2)[0]) == "sandbox_mode"
}

func checkSandbox(mode string) error {
	if mode != workspaceWrite {
		return fmt.Errorf("its sandbox mode is %q, and only %s hides the key", mode, workspaceWrite)
	}
	return nil
}

func checkApproval(policy string) error {
	if policy != "on-request" && policy != "never" {
		return fmt.Errorf("its approval policy is %q, not on-request or never", policy)
	}
	return nil
}

// tomlWord is a -c value as a bare or quoted TOML string.
func tomlWord(v string) string { return strings.Trim(strings.TrimSpace(v), `"'`) }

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
