package revalidate

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
)

var (
	reviewedSHA = strings.Repeat("a", 40)
	liveBase    = strings.Repeat("b", 40)
	mergeSHA    = strings.Repeat("c", 40)
	treeSHA     = strings.Repeat("d", 40)
	commonSHA   = strings.Repeat("e", 40)
)

const osPull = "https://github.com/sophiakyc/OS/pull/" + "10"

type gateFixture struct {
	pr, incoming string
	override     map[string]string
}

func (g gateFixture) run(name string, args ...string) (string, error) {
	key := name + " " + strings.Join(args, " ")
	if v, ok := g.override[key]; ok {
		return v, nil
	}
	switch key {
	case "git rev-parse --show-prefix", "git status --porcelain --untracked-files=all", "git cat-file -e HEAD:Makefile":
		return "", nil
	case "git rev-parse HEAD":
		return mergeSHA, nil
	case "git show -s --format=%P " + mergeSHA:
		return reviewedSHA + " " + liveBase, nil
	case "git merge-tree --write-tree " + reviewedSHA + " " + liveBase, "git rev-parse " + mergeSHA + "^{tree}":
		return treeSHA, nil
	case "git merge-base --all " + reviewedSHA + " " + liveBase:
		return commonSHA, nil
	case "git diff --name-only --no-renames -z " + commonSHA + " " + reviewedSHA + " --":
		return g.pr + "\x00", nil
	case "git diff --name-only --no-renames -z " + commonSHA + " " + liveBase + " --":
		return g.incoming + "\x00", nil
	case "git show " + liveBase + ":scripts/ci/external-contributors.txt", "gh api user --jq .login":
		return "contributor", nil
	case "gh api repos/sophiakyc/OS/commits/" + liveBase + "/status":
		return fmt.Sprintf(`{"sha":"%s","state":"success","statuses":[{"context":"local-gate/make-test","state":"success"}]}`, liveBase), nil
	}
	switch {
	case strings.HasPrefix(key, "gh pr view "):
		return fmt.Sprintf(`{"state":"OPEN","baseRefName":"main","headRefOid":"%s","baseRefOid":"%s","author":{"login":"contributor"}}`, reviewedSHA, liveBase), nil
	case key == "gh api repos/sophiakyc/OS/commits/"+reviewedSHA+"/status":
		return fmt.Sprintf(`{"sha":"%s","state":"success","statuses":[{"context":"local-gate/make-test","state":"success"},{"context":"ci/tier1","state":"success"},{"context":"policy/guards","state":"success"}]}`, reviewedSHA), nil
	case name == "python3":
		return "False", nil
	}
	return "", errors.New("unavailable")
}

func TestRefreshPolicy(t *testing.T) {
	const docs = "docs/info.md"
	const code = "backend/src/X.kt"
	for _, tc := range []struct{ name, pr, incoming, key, value, base string }{
		{"docs only", docs, "docs/other.md", "", "", reviewedSHA},
		{"docs onto green main", docs, code, "", "", liveBase},
		{"incoming docs", code, docs, "", "", reviewedSHA},
		{"both sides", "frontend/src/a.ts", code, "", "", commonSHA},
		{"shared forces full", docs, "shared/x", "", "", ""},
		{"unknown forces full", "elsewhere", docs, "", "", ""},
		{"rename out of tooling", "Makefile\x00docs/moved.md", docs, "", "", ""},
		{"manual resolution", code, docs, "git rev-parse " + mergeSHA + "^{tree}", mergeSHA, ""},
		{"extra commit", docs, code, "git show -s --format=%P " + mergeSHA, liveBase, ""},
		{"no contributor", docs, code, "git show " + liveBase + ":scripts/ci/external-contributors.txt", "other", ""},
		{"no base proof", docs, code, "gh api repos/sophiakyc/OS/commits/" + liveBase + "/status", "{}", ""},
		{"no previous proof", code, docs, "gh api repos/sophiakyc/OS/commits/" + reviewedSHA + "/status", "[]", ""},
		{"on gate box", code, docs, "python3 -B -c import sys; sys.path.insert(0,'scripts/gate'); import gate_box; print(gate_box.is_gate_box())", "True", ""},
		{"wrong login", code, docs, "gh api user --jq .login", "other", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := gateFixture{tc.pr, tc.incoming, map[string]string{tc.key: tc.value}}
			got := refreshPlan(g.run, mergeSHA, reviewedSHA, osPull)
			want := "make test"
			if tc.base != "" {
				want = "make gate-diff PLAN= POST= SOPHIA_GATE_BASE=" + tc.base
			}
			if strings.Join(got.command, " ") != want {
				t.Fatalf("gate %+v want %s", got, want)
			}
		})
	}
}

func TestRefreshCLI(t *testing.T) {
	const url = "https://github.com/o/demo/pull/" + "20"
	g := gateFixture{"src/a", "src/b", map[string]string{"git cat-file -e HEAD:dev": "", "git show " + liveBase + ":AGENTS.md": "Engine refresh: ./dev test for"}}
	var out bytes.Buffer
	code := 0
	e := Env{Out: &out, Err: &out, Local: g.run, Stream: func(_, _ io.Writer, name string, args ...string) (int, error) {
		if name != "./dev" || strings.Join(args, " ") != "test for src/a src/b" {
			t.Fatalf("gate %s %v", name, args)
		}
		return code, nil
	}}
	args := []string{reviewedSHA, url}
	if Main(args, e) != 0 || !strings.Contains(out.String(), mergeSHA) {
		t.Fatal(out.String())
	}
	code = 7
	if Main(args, e) != 7 {
		t.Fatal("failed scoped test ignored")
	}
	g.override["git status --porcelain --untracked-files=all"] = " M dirty"
	if Main(args, e) != 1 || Main(args[:1], e) != 2 {
		t.Fatal("unsafe input accepted")
	}
}
