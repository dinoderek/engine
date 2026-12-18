package revalidate

import (
	"fmt"
	"slices"
	"strings"

	"github.com/dinoderek/engine/internal/session"
)

// RetainReview is the exact line of a repository's AGENTS.md, at the plan
// tip, that lets a plan task's refreshed candidate keep its review when it
// is Git's automatic merge of what was reviewed.
const RetainReview = "Engine refresh: retain review"

// ExitReview is revalidate's exit code when the refreshed candidate needs
// a fresh review: no gate ran. A gate that exits 3 itself exits 1.
const ExitReview = 3

// planReview is what a plan task's refreshed candidate keeps: its review,
// or why it needs a fresh one, and the paths each side of the refresh
// changed since the reviewed candidate's base.
type planReview struct {
	retained     bool
	why          string
	pr, incoming []string
}

// planMain revalidates head, a plan task's candidate refreshed onto the
// plan's new tip from the reviewed candidate. Review is kept only for Git's
// automatic merge, byte for byte, where the repository allows it; then the
// gate runs, focused or full, and says which.
func planMain(e Env, head, reviewed, tip string) int {
	parents, err := e.Local("git", "show", "-s", "--format=%P", head)
	if err != nil || strings.TrimSpace(parents) != tip {
		fmt.Fprintf(e.Err, "engine: %s is not a plan candidate: it must be one commit whose sole parent is the plan tip %s\n", head, tip)
		return 1
	}
	v := reviewPlan(e.Local, head, reviewed, tip)
	if !v.retained {
		fmt.Fprintf(e.Err, "engine: %s needs a fresh review: %s. Review it, then run the repository's gate.\n", head, v.why)
		return ExitReview
	}
	fmt.Fprintf(e.Out, "Review of %s retained for %s: Git's automatic merge onto %s.\n", reviewed, head, tip)
	full := fullGate(e.Local)
	full.why = "full gate"
	// A side whose paths cannot be read leaves the focus without it: full.
	gate, focused := refreshGate{}, false
	if len(v.pr) > 0 && len(v.incoming) > 0 {
		gate, focused = devScoped(e.Local, tip, full, append(slices.Clone(v.pr), v.incoming...))
	}
	if !focused {
		gate = full
	}
	if code := runGate(e, head, gate); code == ExitReview {
		// Exit 3 is reserved for a fresh review, which a failed gate is not.
		fmt.Fprintf(e.Err, "engine: the gate failed with exit %d\n", code)
		return 1
	} else if code != 0 {
		return code
	}
	if focused {
		fmt.Fprintf(e.Out, "Focused gate passed at %s; it is not the full gate. Push only this commit.\n", head)
	} else {
		fmt.Fprintf(e.Out, "Full gate passed at %s. Push only this commit.\n", head)
	}
	return 0
}

// reviewPlan decides whether head keeps the review of reviewed: reviewed is
// one commit on a base the new tip holds, Git applies its change onto the
// tip without conflict, head's tree is exactly that result, and the
// repository allows retention.
func reviewPlan(run session.Runner, head, reviewed, tip string) planReview {
	out, err := run("git", "show", "-s", "--format=%P", reviewed)
	base := strings.TrimSpace(out)
	if err != nil || !refreshSHA.MatchString(base) {
		return planReview{why: "the reviewed candidate " + reviewed + " is not one commit on a plan tip"}
	}
	if _, err := run("git", "merge-base", "--is-ancestor", base, tip); err != nil {
		return planReview{why: "the plan tip " + tip + " does not hold the reviewed candidate's base " + base}
	}
	tree, err := run("git", "merge-tree", "--write-tree", "--merge-base", base, tip, reviewed)
	tree = strings.TrimSpace(tree)
	if err != nil || !refreshSHA.MatchString(tree) {
		return planReview{why: "Git's automatic merge of the reviewed change onto the plan tip conflicts, or Git could not compute it"}
	}
	actual, err := run("git", "rev-parse", head+"^{tree}")
	if err != nil || strings.TrimSpace(actual) != tree {
		return planReview{why: "its tree differs from Git's automatic merge of the reviewed change: a semantic change"}
	}
	if !policyLine(run, tip, RetainReview) {
		return planReview{why: "the repository does not allow retaining review (no `" + RetainReview + "` line in its AGENTS.md)"}
	}
	return planReview{retained: true, pr: refreshPaths(run, base, reviewed), incoming: refreshPaths(run, base, tip)}
}
