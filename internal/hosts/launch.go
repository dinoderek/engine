package hosts

import (
	"cmp"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
)

// Launch is what a launch line's placeholders expand to, besides the tier's
// model and effort.
type Launch struct {
	Harness string
	Tier    Tier
	// Name is the session name, <repo>-<task>.
	Name string
	// Title is how the harness apps show the session; empty is Name.
	Title string
	// Clone is engine's clone of the task's repo.
	Clone string
	// Home expands a bin path that starts with ~/.
	Home string
	// Model, when its model is set, replaces the tier's model and effort:
	// a caller on another host passes what its own hosts.toml chose.
	Model TierModel
}

// BinPath returns the absolute path of the harness binary on host h, with a
// leading ~/ expanded against home.
func (h Host) BinPath(harness, home string) (string, error) {
	bin, ok := h.Bin[harness]
	if !ok {
		return "", fmt.Errorf("host %s has no bin for harness %q", h.Name, harness)
	}
	if rest, ok := strings.CutPrefix(bin, "~/"); ok {
		if home == "" {
			return "", fmt.Errorf("host %s: no home directory to expand %s", h.Name, bin)
		}
		bin = filepath.Join(home, rest)
	}
	if !filepath.IsAbs(bin) {
		return "", fmt.Errorf("host %s: bin for %s is %q; want an absolute path or one under ~/", h.Name, harness, bin)
	}
	return bin, nil
}

// PathPrefix returns the host's path directories with a leading ~/
// expanded against home, in order.
func (h Host) PathPrefix(home string) ([]string, error) {
	out := make([]string, 0, len(h.Path))
	for _, dir := range h.Path {
		if rest, ok := strings.CutPrefix(dir, "~/"); ok {
			if home == "" {
				return nil, fmt.Errorf("host %s: no home directory to expand %s", h.Name, dir)
			}
			dir = filepath.Join(home, rest)
		}
		out = append(out, dir)
	}
	return out, nil
}

// PathExport is the shell command, ending in " && ", that puts dirs first
// on PATH; empty when there are none.
func PathExport(dirs []string) string {
	if len(dirs) == 0 {
		return ""
	}
	words := make([]string, len(dirs))
	for i, dir := range dirs {
		words[i] = ShellWord(dir)
	}
	return "export PATH=" + strings.Join(words, ":") + `:"$PATH" && `
}

// LaunchLine expands the harness's launch line for host h into a shell
// command. Every value is quoted for the shell unless it is a plain word, so
// a placeholder that stands as its own word stays one argument. A placeholder
// inside quotes in the launch line gets no such protection, so {clone}, which a
// line may quote, must expand to a plain word.
func (c *Config) LaunchLine(h Host, l Launch) (string, error) {
	harness, ok := c.Harnesses[l.Harness]
	if !ok {
		return "", fmt.Errorf("harness %q is not in hosts.toml", l.Harness)
	}
	if !h.Runs(l.Harness) {
		return "", fmt.Errorf("host %s does not run harness %q", h.Name, l.Harness)
	}
	model := l.Model
	if model.Model == "" {
		var err error
		if model, err = c.Model(l.Harness, l.Tier); err != nil {
			return "", err
		}
	}
	bin, err := h.BinPath(l.Harness, l.Home)
	if err != nil {
		return "", err
	}
	if strings.Contains(harness.Launch, "{clone}") && !plainWord.MatchString(l.Clone) {
		return "", fmt.Errorf("the clone path %q is not a plain word, which {clone} needs: "+
			"keep the home directory's path to letters, digits and _./:=@%%+,-", l.Clone)
	}
	r := strings.NewReplacer(
		"{bin}", ShellWord(bin),
		"{model}", ShellWord(model.Model),
		"{effort}", ShellWord(model.Effort),
		"{name}", ShellWord(l.Name),
		"{title}", ShellWord(cmp.Or(l.Title, l.Name)),
		"{clone}", ShellWord(l.Clone),
	)
	return r.Replace(harness.Launch), nil
}

var plainWord = regexp.MustCompile(`^[A-Za-z0-9_./:@%+,-][A-Za-z0-9_./:=@%+,-]*$`)

// ShellWord returns s as one shell word: as is when it holds only characters
// the shell takes literally, else in single quotes. zsh expands a word that
// starts with =.
func ShellWord(s string) string {
	if plainWord.MatchString(s) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
