package hostops

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// planRemote is a bare origin, o/r.git with main, that takes any update,
// forced or not, and logs every one, plus a work clone that
// makes and publishes commits, and the Deps an op runs with on its own home.
type planRemote struct {
	t          *testing.T
	bare, work string
	main       string
	d          Deps
	// racers are the rewrites a test made itself, as another writer, by
	// "<old> <new>": the rewrites check excuses them.
	racers map[string]bool
}

const planBranch = "plan/demo"

func newPlanRemote(t *testing.T) *planRemote {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	bare := filepath.Join(bareRemote(t), "o", "r.git")
	mustGit(t, bare, "config", "core.logAllRefUpdates", "always")
	work := filepath.Join(t.TempDir(), "work")
	mustGit(t, "", "clone", "--quiet", bare, work)
	p := &planRemote{t: t, bare: bare, work: work, d: Deps{Home: t.TempDir(), Run: realGit}, racers: map[string]bool{}}
	p.main = p.rev(bare, "refs/heads/main")
	t.Cleanup(func() {
		if found := p.rewrites(); len(found) > 0 {
			t.Errorf("origin's refs were rewritten: %v", found)
		}
	})
	return p
}

func (p *planRemote) git(dir string, args ...string) string {
	p.t.Helper()
	out, err := realGit(dir, nil, "git", args...)
	if err != nil {
		p.t.Fatal(err)
	}
	return strings.TrimSpace(out)
}

// rev is ref's commit in dir, or "" when there is none.
func (p *planRemote) rev(dir, ref string) string {
	out, err := realGit(dir, nil, "git", "rev-parse", "--verify", "--quiet", ref)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// commit makes a commit with parents, the first one's tree and msg, without
// publishing it.
func (p *planRemote) commit(msg string, parents ...string) string {
	p.t.Helper()
	args := []string{"commit-tree", parents[0] + "^{tree}", "-m", msg}
	for _, parent := range parents {
		args = append(args, "-p", parent)
	}
	return p.git(p.work, args...)
}

// publish pushes commit to origin as branch.
func (p *planRemote) publish(commit, branch string) string {
	p.t.Helper()
	p.git(p.work, "push", "--quiet", "origin", commit+":refs/heads/"+branch)
	return commit
}

// rewind moves the plan branch on origin back from its tip to an ancestor,
// as another writer would, excused from the rewrites check.
func (p *planRemote) rewind(to string) {
	p.t.Helper()
	p.racers[p.tip()+" "+to] = true
	p.git(p.bare, "update-ref", "refs/heads/"+planBranch, to)
}

// tip is the plan branch's commit on origin, "" when absent.
func (p *planRemote) tip() string { return p.rev(p.bare, "refs/heads/"+planBranch) }

func (p *planRemote) branch(base string) (Branched, error) {
	return PlanBranch(p.d, PlanBranchRequest{Repo: "o/r", Remote: p.bare, Branch: planBranch, Base: base})
}

func (p *planRemote) integrate(expected, head, form string) (Integrated, error) {
	return Integrate(p.d, IntegrateRequest{Repo: "o/r", Remote: p.bare, Branch: planBranch, ExpectedTip: expected, Head: head, Form: form})
}

// rewrites are the updates origin logged that moved a ref other than
// forward: from nothing, or from an ancestor of its new commit.
func (p *planRemote) rewrites() []string {
	p.t.Helper()
	var found []string
	err := filepath.WalkDir(filepath.Join(p.bare, "logs", "refs", "heads"), func(path string, e os.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) {
			return nil // no ref was updated
		}
		if err != nil || e.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		for line := range strings.Lines(string(data)) {
			f := strings.Fields(line)
			if strings.Trim(f[0], "0") == "" || p.racers[f[0]+" "+f[1]] {
				continue
			}
			if _, err := realGit(p.bare, nil, "git", "merge-base", "--is-ancestor", f[0], f[1]); err != nil {
				found = append(found, filepath.Base(path)+": "+f[0]+" to "+f[1])
			}
		}
		return err
	})
	if err != nil {
		p.t.Fatal(err)
	}
	return found
}

func wantBranched(t *testing.T, got Branched, err error, code, tip string) {
	t.Helper()
	if err != nil || got.Code != code || got.Tip != tip || got.Reason == "" {
		t.Fatalf("got %+v, %v; want %s at %q", got, err, code, tip)
	}
}

func TestPlanBranchCreatesReadsAndResumesAnInterruptedCreation(t *testing.T) {
	t.Parallel()
	p := newPlanRemote(t)
	got, err := p.branch("")
	wantBranched(t, got, err, BranchMissing, "")
	got, err = p.branch(p.main)
	wantBranched(t, got, err, BranchCreated, p.main)
	if p.tip() != p.main {
		t.Fatalf("origin's branch is at %q, want %s", p.tip(), p.main)
	}
	got, err = p.branch(p.main)
	wantBranched(t, got, err, BranchAlreadyCreated, p.main)
	got, err = p.branch("")
	wantBranched(t, got, err, BranchPresent, p.main)
}

// A read reports origin's default branch's commit, which a creation takes
// as its verified base, whether or not the plan's branch exists.
func TestPlanBranchReadReportsTheDefaultBranchsCommit(t *testing.T) {
	t.Parallel()
	p := newPlanRemote(t)
	if got, err := p.branch(""); err != nil || got.Default != p.main {
		t.Fatalf("missing: got %+v, %v; want default %s", got, err, p.main)
	}
	newer := p.publish(p.commit("newer", p.main), "main")
	p.publish(p.main, planBranch)
	if got, err := p.branch(""); err != nil || got.Code != BranchPresent || got.Default != newer {
		t.Fatalf("present: got %+v, %v; want default %s", got, err, newer)
	}
}

func TestPlanBranchNeverAdoptsABranchElsewhere(t *testing.T) {
	t.Parallel()
	p := newPlanRemote(t)
	unrelated := p.publish(p.commit("someone else's", p.main), planBranch)
	got, err := p.branch(p.main)
	wantBranched(t, got, err, BranchCollision, unrelated)
	if p.tip() != unrelated {
		t.Fatalf("the colliding branch moved to %s", p.tip())
	}
	// A base that is an older commit of main collides with a branch at main.
	newer := p.publish(p.commit("newer", p.main), "main")
	got, err = PlanBranch(p.d, PlanBranchRequest{Repo: "o/r", Remote: p.bare, Branch: "plan/other", Base: newer})
	wantBranched(t, got, err, BranchCreated, newer)
	got, err = PlanBranch(p.d, PlanBranchRequest{Repo: "o/r", Remote: p.bare, Branch: "plan/other", Base: p.main})
	wantBranched(t, got, err, BranchCollision, newer)
}

func TestPlanBranchRefusesABaseOutsideTheDefaultBranch(t *testing.T) {
	t.Parallel()
	p := newPlanRemote(t)
	side := p.publish(p.commit("side", p.main), "feature")
	got, err := p.branch(side)
	wantBranched(t, got, err, BranchBaseOutside, "")
	got, err = p.branch(strings.Repeat("e", 40)) // a commit origin does not have
	wantBranched(t, got, err, BranchBaseOutside, "")
	if p.tip() != "" {
		t.Fatalf("a refused creation made the branch at %s", p.tip())
	}
}

func TestPlanBranchRefusesMalformedRequests(t *testing.T) {
	t.Parallel()
	p := newPlanRemote(t)
	for _, r := range []PlanBranchRequest{
		{Repo: "o", Remote: p.bare, Branch: planBranch},
		{Repo: "o/r", Remote: p.bare, Branch: "-x"},
		{Repo: "o/r", Remote: p.bare, Branch: "plan/../main"},
		{Repo: "o/r", Remote: p.bare, Branch: "plan/x.lock"},
		{Repo: "o/r", Remote: p.bare, Branch: planBranch, Base: "abc"},
		{Repo: "o/r", Remote: p.bare, Branch: "main", Base: p.main}, // the default branch is never a plan's
	} {
		_, err := PlanBranch(p.d, r)
		if !isRefusal(err) {
			t.Errorf("%+v: %v, want a refusal", r, err)
		}
	}
	if p.rev(p.bare, "refs/heads/main") != p.main {
		t.Fatal("a refused request moved main")
	}
	fresh := Deps{Home: t.TempDir(), Run: realGit}
	if _, err := PlanBranch(fresh, PlanBranchRequest{Repo: "o/r", Branch: planBranch}); !isRefusal(err) {
		t.Errorf("no clone and no remote: %v, want a refusal", err)
	}
}

// failPush runs git for real, except that a push fails: before it runs, or,
// with landed, after it lands, as a lost reply.
func failPush(landed bool) func(string, []string, string, ...string) (string, error) {
	return func(dir string, env []string, name string, args ...string) (string, error) {
		if name != "git" || len(args) == 0 || args[0] != "push" {
			return realGit(dir, env, name, args...)
		}
		if landed {
			if _, err := realGit(dir, env, name, args...); err != nil {
				return "", err
			}
		}
		return "", errors.New("git push: connection reset")
	}
}

// raceThenPush runs git for real, but before the op's push it runs race,
// as another writer would between the op's read and its push.
func raceThenPush(race func()) func(string, []string, string, ...string) (string, error) {
	return func(dir string, env []string, name string, args ...string) (string, error) {
		if name == "git" && len(args) > 0 && args[0] == "push" {
			race()
		}
		return realGit(dir, env, name, args...)
	}
}

// The lease, not origin, keeps a creation off a branch made meanwhile, even
// one at an ancestor of the base, which a plain push would fast-forward.
func TestPlanBranchLeasesItsCreationFromNoBranch(t *testing.T) {
	t.Parallel()
	p := newPlanRemote(t)
	older := p.main
	newer := p.publish(p.commit("newer", p.main), "main")
	p.d.Run = raceThenPush(func() { p.git(p.bare, "update-ref", "refs/heads/"+planBranch, older) })
	got, err := p.branch(newer)
	wantBranched(t, got, err, BranchCollision, older)
	if p.tip() != older {
		t.Fatalf("the branch made meanwhile moved to %s", p.tip())
	}
}

// A git failure while judging the base is unknown, never a verdict.
func TestPlanBranchReportsAFailedAncestryCheckAsUnknown(t *testing.T) {
	t.Parallel()
	p := newPlanRemote(t)
	p.d.Run = func(dir string, env []string, name string, args ...string) (string, error) {
		if len(args) > 0 && args[0] == "merge-base" {
			return "", errors.New("fatal: unable to read the commit graph")
		}
		return realGit(dir, env, name, args...)
	}
	if got, err := p.branch(p.main); err == nil || isRefusal(err) || p.tip() != "" {
		t.Fatalf("a failed ancestry check: %+v, %v, tip %q", got, err, p.tip())
	}
}

func TestPlanBranchSettlesAFailedPushByReadingTheBranchAgain(t *testing.T) {
	t.Parallel()
	p := newPlanRemote(t)
	p.d.Run = failPush(false)
	if got, err := p.branch(p.main); err == nil || isRefusal(err) || p.tip() != "" {
		t.Fatalf("a push that never landed: %+v, %v, tip %q", got, err, p.tip())
	}
	p.d.Run = failPush(true)
	got, err := p.branch(p.main)
	wantBranched(t, got, err, BranchAlreadyCreated, p.main)
}

// The check every test above ends with finds a rewritten ref.
func TestRewritesFindsANonFastForwardUpdate(t *testing.T) {
	t.Parallel()
	p := newPlanRemote(t)
	ahead := p.publish(p.commit("ahead", p.main), "side")
	if found := p.rewrites(); len(found) > 0 {
		t.Fatalf("fast-forwards read as rewrites: %v", found)
	}
	p.git(p.work, "push", "--quiet", "--force", "origin", p.commit("instead", p.main)+":refs/heads/side")
	if found := p.rewrites(); len(found) != 1 || !strings.Contains(found[0], ahead) {
		t.Fatalf("rewrites %v, want the forced update from %s", found, ahead)
	}
	mustGit(t, p.bare, "update-ref", "-d", "refs/heads/side") // the cleanup check would fail on it
	_ = os.Remove(filepath.Join(p.bare, "logs", "refs", "heads", "side"))
}
