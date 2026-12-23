package revalidate

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"

	"github.com/dinoderek/engine/internal/session"
)

// The OS repository's diff gate is limited to named contributors off the
// fleet gate box. It alone determines which docs are consumed by tests.
func osRefresh(run session.Runner, d refreshDiff, full refreshGate) refreshGate {
	for _, p := range append(slices.Clone(d.pr), d.incoming...) {
		if !ordinaryPath.MatchString(p) || !knownOSPath(p) {
			return full
		}
	}
	if !osNarrows(run, d) {
		return full
	}
	base := d.ancestor
	why := "repository diff gate across both changes"
	switch {
	case docsPaths(d.incoming):
		base = d.old
		why = "reviewed head green; validate incoming documentation on the merged tree"
	case docsPaths(d.pr):
		if !gateGreen(run, d.base, "local-gate/make-test") {
			return full
		}
		base = d.base
		why = "base green; validate PR documentation on the merged tree"
	}
	return refreshGate{command: []string{"make", "gate-diff", "PLAN=", "POST=", "SOPHIA_GATE_BASE=" + base}, why: why}
}

const osPullPrefix = "https://github.com/sophiakyc/OS/pull/"

// osNarrows reports whether the OS repository lets this session narrow a
// gate at all, whatever the paths: into main, by a named contributor off the
// gate box, from a head whose own gates are green.
func osNarrows(run session.Runner, d refreshDiff) bool {
	return d.main && osEligible(run, d) && gateGreen(run, d.old, "ci/tier1", "policy/guards", "local-gate/make-test")
}

var ordinaryPath = regexp.MustCompile(`^[A-Za-z0-9_./-]+$`)

func knownOSPath(p string) bool {
	return strings.HasPrefix(p, "docs/") && strings.HasSuffix(p, ".md") ||
		strings.HasPrefix(p, "backend/src/") || strings.HasPrefix(p, "frontend/src/")
}

func docsPaths(paths []string) bool {
	for _, p := range paths {
		if !strings.HasPrefix(p, "docs/") || !strings.HasSuffix(p, ".md") {
			return false
		}
	}
	return len(paths) > 0
}

func osEligible(run session.Runner, d refreshDiff) bool {
	contributors, err := run("git", "show", d.base+":scripts/ci/external-contributors.txt")
	if err != nil || d.author == "" || !slices.Contains(strings.Split(contributors, "\n"), d.author) {
		return false
	}
	login, err := run("gh", "api", "user", "--jq", ".login")
	if err != nil || strings.TrimSpace(login) != d.author {
		return false
	}
	// Only a successful, explicit off-box answer permits narrowing.
	answer, err := run("python3", "-B", "-c", "import sys; sys.path.insert(0,'scripts/gate'); import gate_box; print(gate_box.is_gate_box())")
	return err == nil && strings.TrimSpace(answer) == "False"
}

// Read status contexts by immutable SHA. A new push must never supply the
// evidence for the head that was reviewed.
func gateGreen(run session.Runner, sha string, required ...string) bool {
	out, err := run("gh", "api", "repos/sophiakyc/OS/commits/"+sha+"/status")
	var summary struct {
		SHA, State string
		Statuses   []struct{ Context, State string }
	}
	if err != nil || json.Unmarshal([]byte(out), &summary) != nil || summary.SHA != sha || summary.State != "success" {
		return false
	}
	for _, name := range required {
		i := slices.IndexFunc(summary.Statuses, func(s struct{ Context, State string }) bool { return s.Context == name })
		if i < 0 || summary.Statuses[i].State != "success" {
			return false
		}
	}
	return true
}
