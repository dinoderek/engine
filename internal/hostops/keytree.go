package hostops

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/dinoderek/engine/internal/harness"
	"github.com/dinoderek/engine/internal/session"
)

// A keyed session can write its worktree, so engine runs its own git
// commands there in the session's sandbox (harness.KeyLauncher.Contain),
// where they read no login whatever the worktree holds. Git that must run
// outside it, the removal of the worktree and the repo's own release, runs
// only once session.ReadTree shows the worktree still points at the
// clone's config, which the session cannot write.

// containGit is run, but with a git command in a worktree of clone, rather
// than in clone itself, run in the keyed session's sandbox.
func containGit(run session.RunFunc, kl harness.KeyLauncher, bin, clone string) session.RunFunc {
	return func(dir string, env []string, name string, args ...string) (string, error) {
		if name != "git" || dir == "" || filepath.Clean(dir) == filepath.Clean(clone) {
			return run(dir, env, name, args...)
		}
		argv, done, err := kl.Contain(bin, dir, clone, append([]string{name}, args...))
		if err != nil {
			return "", fmt.Errorf("run git %s in the sandbox of %s: %w", strings.Join(args, " "), dir, err)
		}
		defer done()
		return run(dir, env, argv[0], argv[1:]...)
	}
}

// keyedRun is d.Run for rec's run, from engine's clone clone: a keyed run's
// git commands in its worktree run in its sandbox.
func keyedRun(d Deps, rec session.Record, clone string) (session.RunFunc, error) {
	if rec.APIKeyName == "" {
		return d.Run, nil
	}
	adapters, err := d.adapters()
	if err != nil {
		return nil, err
	}
	k, ok := harness.Keyed(adapters, rec.Harness)
	if !ok {
		return nil, fmt.Errorf("run %s is on api key %q, which harness %q cannot run", rec.RunID, rec.APIKeyName, rec.Harness)
	}
	_, host, err := openHost(d.Home)
	if err != nil {
		return nil, err
	}
	bin, err := checkHarness(host, rec.Harness, d.Home)
	if err != nil {
		return nil, err
	}
	return containGit(d.Run, k.KeySession(rec.Name, rec.APIKeyName), bin, clone), nil
}

// keyedIntact fails when rec is a keyed run whose worktree, still on disk,
// no longer points at clone's config.
func keyedIntact(rec session.Record, clone string) error {
	if rec.APIKeyName == "" {
		return nil
	}
	if _, err := os.Stat(rec.Worktree); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	_, err := session.ReadTree(rec.Worktree, clone)
	return err
}

// removeKeyedWorktree removes a keyed run's worktree as git's plain
// `worktree remove` does, keeping one with changes or untracked files: the
// check runs in the run's sandbox, and the removal, which reads no file of
// the worktree's, outside it once the worktree is intact.
func removeKeyedWorktree(d Deps, rec session.Record, clone string) error {
	run, err := keyedRun(d, rec, clone)
	if err != nil {
		return err
	}
	status, err := run(rec.Worktree, nil, "git", "status", "--porcelain", "--ignore-submodules=none")
	if err != nil {
		return err
	}
	if strings.TrimSpace(status) != "" {
		return fmt.Errorf("%s has changes or untracked files, so it is kept", rec.Worktree)
	}
	if err := keyedIntact(rec, clone); err != nil {
		return fmt.Errorf("%s is kept: %w", rec.Worktree, err)
	}
	_, err = d.Run(clone, nil, "git", "worktree", "remove", "--force", rec.Worktree)
	return err
}
