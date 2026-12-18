package hostops

import (
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strings"

	"github.com/dinoderek/engine/internal/session"
)

// PlanBranchRequest asks for a plan's integration branch on origin: with
// Base, to create it there at that commit of the default branch; with
// Delete, to delete it from ExpectedTip; with neither, to read its tip.
// Remote is where a first clone comes from; without it the repo must be
// cloned here already.
type PlanBranchRequest struct {
	Repo        string `json:"repo"`
	Remote      string `json:"remote,omitempty"`
	Branch      string `json:"branch"`
	Base        string `json:"base,omitempty"`
	Delete      bool   `json:"delete,omitempty"`
	ExpectedTip string `json:"expected_tip,omitempty"`
}

// Branched is plan-branch's reply: its code, the branch's tip on origin when
// it has one, and why. A read also gives Default, origin's default branch's
// commit after the fetch: the base a creation can verify.
type Branched struct {
	Code    string `json:"code"`
	Tip     string `json:"tip,omitempty"`
	Default string `json:"default,omitempty"`
	Reason  string `json:"reason"`
}

// plan-branch's codes. Creating gives created, already-created (the branch
// was already at the base: an interrupted creation, so it is ours), collision
// (it is somewhere else, and is never adopted) or base-outside-default.
// Reading gives present or missing. Deleting gives deleted, missing (a
// deletion whose reply was lost, or another's) or kept (the branch is at
// another tip, and is never deleted).
const (
	BranchCreated        = "created"
	BranchAlreadyCreated = "already-created"
	BranchCollision      = "collision"
	BranchBaseOutside    = "base-outside-default"
	BranchPresent        = "present"
	BranchMissing        = "missing"
	BranchDeleted        = "deleted"
	BranchKept           = "kept"
)

// branchName is a branch name git takes, in plain words: components of
// letters, digits, '_', '.' and '-' joined by '/', none starting with '.' or
// '-'.
var branchName = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]*(/[A-Za-z0-9_][A-Za-z0-9_.-]*)*$`)

func validBranch(b string) bool {
	return branchName.MatchString(b) && b != "HEAD" && !strings.Contains(b, "..") &&
		!strings.HasSuffix(b, ".") && !strings.Contains(b+"/", ".lock/")
}

// PlanBranch creates the plan's integration branch on origin at r.Base,
// deletes it with r.Delete, or otherwise reads its tip. Creation verifies the base is on origin's
// default branch after a fetch, and pushes only when origin has no such
// branch: a branch already at the base is an interrupted creation, one
// anywhere else a collision.
func PlanBranch(d Deps, r PlanBranchRequest) (Branched, error) {
	switch {
	case r.Base != "" && !fullSHA.MatchString(r.Base):
		return Branched{}, refuse("plan-branch needs the base's full commit")
	case r.Delete != (r.ExpectedTip != "") || r.Delete && (r.Base != "" || !fullSHA.MatchString(r.ExpectedTip)):
		return Branched{}, refuse("plan-branch --delete needs the expected tip's full commit, and no base")
	}
	p, unlock, err := openPlanClone(d, r.Repo, r.Remote, r.Branch)
	if err != nil {
		return Branched{}, err
	}
	defer unlock()
	switch {
	case r.Delete:
		return p.remove(r.ExpectedTip)
	case r.Base == "":
		return p.read()
	}
	return p.create(r.Base)
}

// planClone is engine's control clone of a plan's repo, synced, and the
// plan's branch, which its ops read and push on origin.
type planClone struct {
	d      Deps
	clone  session.Clone
	branch string
}

// openPlanClone syncs engine's control clone of repo and takes its lock,
// which the caller releases. It refuses a malformed repo or branch, and the
// default branch, which is never a plan's.
func openPlanClone(d Deps, repo, remote, branch string) (planClone, func(), error) {
	r, err := session.ParseRepo(repo)
	if err != nil {
		return planClone{}, nil, refuse("%v", err)
	}
	if !validBranch(branch) {
		return planClone{}, nil, refuse("%q is not a branch name", branch)
	}
	repos := session.Repos{Run: d.Run, Home: d.Home, BaseURL: d.BaseURL, Control: true, RemoteURL: remote}
	if repos.RemoteURL == "" {
		if repos.RemoteURL, err = repos.Origin(r); err != nil {
			return planClone{}, nil, refuse("%v; pass --remote to clone it", err)
		}
	}
	clone, err := repos.Sync(r)
	if err != nil {
		return planClone{}, nil, err
	}
	if branch == clone.Default {
		return planClone{}, nil, refuse("%s is the default branch of %s, never a plan's branch", branch, repo)
	}
	unlock, err := session.Lock(clone.Path + ".lock")
	if err != nil {
		return planClone{}, nil, err
	}
	return planClone{d: d, clone: clone, branch: branch}, unlock, nil
}

func (p planClone) git(args ...string) (string, error) {
	out, err := p.d.Run(p.clone.Path, []string{"GIT_TERMINAL_PROMPT=0"}, "git", args...)
	return strings.TrimSpace(out), err
}

func (p planClone) ref() string { return "refs/heads/" + p.branch }

// tip is the branch's tip on origin, read afresh, or "" when origin has no
// such branch.
func (p planClone) tip() (string, error) {
	out, err := p.git("ls-remote", "--refs", "origin", p.ref())
	if err != nil {
		return "", fmt.Errorf("read %s on origin: %w", p.branch, err)
	}
	for line := range strings.Lines(out) {
		sha, ref, ok := strings.Cut(strings.TrimSpace(line), "\t")
		if !ok || ref != p.ref() {
			continue
		}
		if !fullSHA.MatchString(sha) {
			return "", fmt.Errorf("read %s on origin: unexpected %q", p.branch, line)
		}
		return sha, nil
	}
	return "", nil
}

// onDefault reports whether commit is a commit on origin's default branch,
// as the last fetch left it. A commit the clone lacks is not: the fetch
// brought every commit of the default branch. A git failure is an error.
func (p planClone) onDefault(commit string) (bool, error) {
	if ok, err := p.isCommit(commit); !ok || err != nil {
		return false, err
	}
	_, err := p.git("merge-base", "--is-ancestor", commit, "refs/remotes/origin/"+p.clone.Default)
	if exitStatus(err) == 1 {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("check %s is on %s: %w", commit, p.clone.Default, err)
	}
	return true, nil
}

// isCommit reports whether the clone has object as a commit, and not some
// other object or none. A git failure is an error.
func (p planClone) isCommit(object string) (bool, error) {
	if _, err := p.git("cat-file", "-e", object); exitStatus(err) == 1 {
		return false, nil
	} else if err != nil {
		return false, fmt.Errorf("look up %s: %w", object, err)
	}
	kind, err := p.git("cat-file", "-t", object)
	if err != nil {
		return false, fmt.Errorf("look up %s: %w", object, err)
	}
	return kind == "commit", nil
}

// exitStatus is the exit status of the command that failed with err, 0
// without an error, or -1 when it did not exit.
func exitStatus(err error) int {
	var proc *exec.ExitError
	var tool *session.ExitError
	switch {
	case err == nil:
		return 0
	case errors.As(err, &proc):
		return proc.ExitCode()
	case errors.As(err, &tool):
		return tool.Code
	}
	return -1
}

// push sets the branch on origin to commit, with a lease: only if origin's
// branch is at expected, or absent when expected is "". It never forces
// past another tip.
func (p planClone) push(expected, commit string) error {
	if _, err := p.git("push", "--quiet", "--force-with-lease="+p.ref()+":"+expected, "origin", commit+":"+p.ref()); err != nil {
		return fmt.Errorf("push %s to %s on origin: %w", commit, p.branch, err)
	}
	return nil
}

func (p planClone) read() (Branched, error) {
	tip, err := p.tip()
	if err != nil {
		return Branched{}, err
	}
	def, err := p.git("rev-parse", "--verify", "refs/remotes/origin/"+p.clone.Default+"^{commit}")
	if err != nil {
		return Branched{}, fmt.Errorf("read origin's %s: %w", p.clone.Default, err)
	}
	if tip == "" {
		return Branched{Code: BranchMissing, Default: def, Reason: "origin has no branch " + p.branch}, nil
	}
	return Branched{Code: BranchPresent, Tip: tip, Default: def, Reason: p.branch + " is at " + tip}, nil
}

func (p planClone) create(base string) (Branched, error) {
	if onDefault, err := p.onDefault(base); err != nil {
		return Branched{}, err
	} else if !onDefault {
		return Branched{Code: BranchBaseOutside, Reason: fmt.Sprintf("%s is not on origin's %s", base, p.clone.Default)}, nil
	}
	tip, err := p.tip()
	if err != nil {
		return Branched{}, err
	}
	if tip == "" {
		if err := p.push("", base); err != nil {
			return p.settleCreate(base, err)
		}
		return Branched{Code: BranchCreated, Tip: base, Reason: "created " + p.branch + " at " + base}, nil
	}
	return p.existing(base, tip), nil
}

// existing judges a branch origin already has: at the base it is an
// interrupted creation, anywhere else another's.
func (p planClone) existing(base, tip string) Branched {
	if tip == base {
		return Branched{Code: BranchAlreadyCreated, Tip: tip, Reason: p.branch + " is already at " + base}
	}
	return Branched{Code: BranchCollision, Tip: tip,
		Reason: fmt.Sprintf("origin's %s is at %s, not the base %s; it is never adopted", p.branch, tip, base)}
}

// settleCreate reads the branch again after a failed push: one at the base
// was created, even if the push's reply was lost; one elsewhere is a
// collision. Otherwise the outcome is unknown.
func (p planClone) settleCreate(base string, pushErr error) (Branched, error) {
	tip, err := p.tip()
	if err != nil || tip == "" {
		return Branched{}, pushErr
	}
	return p.existing(base, tip), nil
}
