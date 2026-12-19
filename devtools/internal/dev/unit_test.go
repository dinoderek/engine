package dev

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/devtools/internal/repo"
)

// unitTool is a Tool on a real git repository of module m whose a.go adds,
// since its one commit, a function on lines 3 to 5, uncommitted. Its go is
// fake: it writes a profile whose block over those lines ran when covered.
func unitTool(t *testing.T, covered bool) (Tool, *bytes.Buffer) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	tool, stdout, _ := fakeTool(t, nil)
	gitIn(t, tool.Root, "init", "--quiet")
	writeFile(t, filepath.Join(tool.Root, "a.go"), "package m\n")
	gitIn(t, tool.Root, "add", "-A")
	gitIn(t, tool.Root, "commit", "--quiet", "-m", "base")
	writeFile(t, filepath.Join(tool.Root, "a.go"), "package m\n\nfunc f() {\n\tg()\n}\n")
	count := "0"
	if covered {
		count = "1"
	}
	tool.Run = func(dir, name string, args ...string) (string, error) {
		if name == "git" {
			return repo.Exec(dir, name, args...)
		}
		profile := "mode: set\nm/a.go:3.10,5.2 1 " + count + "\nm/b.go:1.1,2.1 9 1\n"
		for _, a := range args {
			if path, ok := strings.CutPrefix(a, "-coverprofile="); ok {
				if err := os.WriteFile(path, []byte(profile), 0o644); err != nil {
					return "", err
				}
			}
		}
		return `{"Action":"pass","Package":"m","Elapsed":0.1}` + "\n", nil
	}
	tool.RunTest = func(dir, name string, args ...string) (string, time.Duration, error) {
		output, err := tool.Run(dir, name, args...)
		return output, 0, err
	}
	return tool, stdout
}

var unitCheck = []string{"check", "unit", "-min", "80", "-timings", "t.jsonl", "-coverprofile", "c.out",
	"-changed-min", "80", "-changed-allow", "0", "-base", "HEAD"}

func TestCheckUnitFailsAnUncoveredChange(t *testing.T) {
	tool, out := unitTool(t, false)
	if code := tool.Main(unitCheck); code != 1 {
		t.Errorf("exit code %d, want 1\n%s", code, out)
	}
	for _, line := range []string{
		"unit: changed lines no test ran: a.go:3-5",
		"unit: 0.0% of 1 changed statements since ",
		"add tests for the lines above",
	} {
		if !strings.Contains(out.String(), line) {
			t.Errorf("output lacks %q:\n%s", line, out)
		}
	}
}

func TestCheckUnitPassesACoveredChange(t *testing.T) {
	tool, out := unitTool(t, true)
	if code := tool.Main(unitCheck); code != 0 {
		t.Errorf("exit code %d, want 0\n%s", code, out)
	}
	if !strings.Contains(out.String(), "100.0% of 1 changed statements") || strings.Contains(out.String(), "no test ran") {
		t.Errorf("output:\n%s", out)
	}
}
