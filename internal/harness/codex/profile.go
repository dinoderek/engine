package codex

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/dinoderek/engine/internal/session"
)

// Home is where Codex keeps its config: $CODEX_HOME when that is set, else
// ~/.codex.
func Home(getenv func(string) string, home string) string {
	if dir := getenv("CODEX_HOME"); dir != "" {
		return dir
	}
	return filepath.Join(home, ".codex")
}

// Profile is the name of engine's Codex profile for the session name:
// `codex -p <profile>` layers <codex home>/<profile>.config.toml on the
// user's own config.
func Profile(name string) string { return "engine-" + name }

// ProfilePath is the file of the profile in codexHome.
func ProfilePath(codexHome, profile string) string {
	return filepath.Join(codexHome, profile+".config.toml")
}

// WriteProfile writes engine's profile for a session in codexHome: it trusts
// dir, and its resolved path when that differs, so a session started there
// skips Codex's folder-trust prompt, and makes clone a writable root, because
// a worktree's git metadata lives in its clone. The user's config.toml is
// never touched. The file is replaced in one rename.
func WriteProfile(codexHome, profile, dir, clone string) error {
	var b strings.Builder
	b.WriteString("# engine's profile for one session: it trusts the session's folder.\n")
	b.WriteString("# engine host release deletes it.\n")
	writeTrust(&b, dir)
	fmt.Fprintf(&b, "\n[sandbox_workspace_write]\nwritable_roots = [%s]\n", TOMLString(clone))
	return writeProfileFile(codexHome, profile, b.String())
}

// writeTrust adds a trusted project table for dir, and for its resolved path
// when that differs.
func writeTrust(b *strings.Builder, dir string) {
	for _, k := range session.TrustKeys(dir) {
		fmt.Fprintf(b, "\n[projects.%s]\ntrust_level = \"trusted\"\n", TOMLString(k))
	}
}

// writeProfileFile writes the profile's file in codexHome in one rename.
func writeProfileFile(codexHome, profile, content string) error {
	if !session.ValidName(profile) {
		return fmt.Errorf("codex profile %q: use letters, digits, _, . and -", profile)
	}
	if err := os.MkdirAll(codexHome, 0o700); err != nil {
		return err
	}
	return session.WriteFile(ProfilePath(codexHome, profile), []byte(content), 0o600)
}

// RemoveProfile deletes engine's profile from codexHome, and reports whether
// there was one.
func RemoveProfile(codexHome, profile string) (bool, error) {
	err := os.Remove(ProfilePath(codexHome, profile))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// TOMLString quotes s as a TOML basic string.
func TOMLString(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch {
		case r == '"' || r == '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case r < 0x20 || r == 0x7f:
			fmt.Fprintf(&b, `\u%04X`, r)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}
