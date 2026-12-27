package hostops

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

// A dropped task's PR is closed only while it is open on the task's own
// branch in the same repository; one already settled or missing needs
// nothing, and a GitHub that does not answer is an error to try again.
func TestClosePR(t *testing.T) {
	t.Parallel()
	const own = `{"state":"OPEN","headRefName":"engine/p3-t7","isCrossRepository":false}`
	settled := strings.Replace(own, "OPEN", "CLOSED", 1)
	for name, c := range map[string]struct {
		views  []string
		close  error
		code   string
		reason string
		closes int
		fails  string
	}{
		"open":                    {views: []string{own}, code: PRClosed, closes: 1},
		"closed":                  {views: []string{settled}, code: PRSettled, reason: "closed already"},
		"merged":                  {views: []string{strings.Replace(own, "OPEN", "MERGED", 1)}, code: PRSettled, reason: "merged already"},
		"missing":                 {views: []string{"!GraphQL: Could not resolve to a PullRequest with the number of 42."}, code: PRMissing},
		"on another branch":       {views: []string{strings.Replace(own, "p3-t7", "p3", 1)}, code: PROtherBranch, reason: "engine/p3, not the task's own branch"},
		"from a fork":             {views: []string{strings.Replace(own, "false", "true", 1)}, code: PROtherBranch, reason: "another repository"},
		"GitHub failing":          {views: []string{"!HTTP 502"}, fails: "HTTP 502"},
		"an unknown state":        {views: []string{strings.Replace(own, "OPEN", "", 1)}, fails: "unknown state"},
		"unreadable":              {views: []string{"<html>"}, fails: "read PR o/r"},
		"the close fails":         {views: []string{own, own}, close: errors.New("HTTP 500"), closes: 1, fails: "HTTP 500"},
		"the close's reply lost":  {views: []string{own, settled}, close: errors.New("timeout"), closes: 1, code: PRClosed},
		"the close and view fail": {views: []string{own, "!HTTP 502"}, close: errors.New("timeout"), closes: 1, fails: "timeout"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			gh := &prGitHub{t: t, views: c.views, fail: c.close}
			got, err := ClosePR(Deps{Run: gh.run}, ClosePRRequest{Repo: "o/r", PR: 42, Branch: "engine/p3-t7"})
			if c.fails != "" {
				if err == nil || !strings.Contains(err.Error(), c.fails) {
					t.Fatalf("got %+v, %v; want an error with %q", got, err, c.fails)
				}
			} else if err != nil || got.Code != c.code || !strings.Contains(got.Reason, c.reason) {
				t.Fatalf("got %+v, %v", got, err)
			}
			if len(gh.closes) != c.closes {
				t.Fatalf("closed %q", gh.closes)
			}
			for _, args := range gh.closes {
				comment := args[slices.Index(args, "--comment")+1]
				if !strings.Contains(comment, "dropped") || !strings.Contains(comment, "branch is kept") || strings.Contains(comment, "engine") || slices.Contains(args, "--delete-branch") {
					t.Errorf("closed with %q", args)
				}
			}
		})
	}
}

// prGitHub answers gh for the PR numbered 42 of o/r: each view with the next of views, "!"
// starting an error, and each close with fail.
type prGitHub struct {
	t      *testing.T
	views  []string
	fail   error
	closes [][]string
}

func (g *prGitHub) run(_ string, _ []string, name string, args ...string) (string, error) {
	if name != "gh" || !slices.Contains(args, "42") || !slices.Contains(args, "o/r") {
		g.t.Errorf("ran %s %q", name, args)
	}
	if args[1] == "close" {
		g.closes = append(g.closes, args)
		return "", g.fail
	}
	view := g.views[0]
	g.views = g.views[1:]
	if msg, failed := strings.CutPrefix(view, "!"); failed {
		return "", errors.New(msg)
	}
	return view, nil
}

func TestClosePROpRefusesWhatItCannotCheck(t *testing.T) {
	t.Parallel()
	d := Deps{Home: t.TempDir(), Run: noGit(t)}
	for _, args := range [][]string{
		{"--repo", "nonsense", "--pr", "42", "--branch", "b"}, {"--repo", "o/r", "--branch", "b"}, {"--repo", "o/r", "--pr", "42"},
	} {
		if code, reply, _ := call(t, d, "", append([]string{"close-pr", "--json"}, args...)...); code != 1 || reply["refused"] != true {
			t.Errorf("%q: exit %d, reply %v", args, code, reply)
		}
	}
}
