package remote

import (
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/hostops"
)

// pr42 answers gh's PR view, and every list call with an empty list.
func pr42(_ string, _ []string, name string, args ...string) (string, error) {
	line := name + " " + strings.Join(args, " ")
	switch {
	case strings.Contains(line, "pr view"):
		return `{"number":42,"createdAt":"2026-11-07T09:10:00Z","headRefName":"task-7"}`, nil
	case strings.Contains(line, "/activity"):
		return `[]`, nil
	}
	return `{"workflow_runs":[]}`, nil
}

// The github-times op replies the same through SSH as in process.
func TestGitHubTimesRepliesAlikeOverSSHAndLocally(t *testing.T) {
	d := hostops.Deps{Run: pr42, Home: t.TempDir()}
	r := hostops.TimesRequest{Repo: "o/r", PR: 42, Branches: []string{"task-7", "task-7b"}}
	local, err := GitHubTimes(Local{Deps: d}, r)
	if err != nil {
		t.Fatal(err)
	}
	remote, err := GitHubTimes(SSH{Name: "devbox", Address: "devbox", Exec: inProcess(d)}, r)
	if err != nil || remote.PR == nil || remote.PR.Number != 42 || len(remote.Runs) != len(local.Runs) || !remote.PR.Opened.Equal(local.PR.Opened) {
		t.Fatalf("over SSH %+v, locally %+v: %v", remote, local, err)
	}
}

func TestGitHubTimesSendsItsFlagsAndNamesAnOutdatedHost(t *testing.T) {
	var command string
	reply := `{` + envelope + `,"pushes":[],"runs":[]}`
	ssh := SSH{Name: "devbox", Address: "devbox", Exec: func(_ io.Reader, out, _ io.Writer, _ string, args ...string) (int, error) {
		command = args[len(args)-1]
		_, err := io.WriteString(out, reply)
		if strings.Contains(reply, `"refused":true`) {
			return 1, err
		}
		return 0, err
	}}
	if _, err := GitHubTimes(ssh, hostops.TimesRequest{Repo: "o/r", Branches: []string{"b1", "b2"}}); err != nil {
		t.Fatal(err)
	}
	if want := ShellJoin([]string{"engine", "host", "github-times", "--json", "--repo", "o/r", "--branch", "b1", "--branch", "b2"}); command != want {
		t.Errorf("command %q, want %q", command, want)
	}
	_, _ = GitHubTimes(ssh, hostops.TimesRequest{Repo: "o/r", PR: 7})
	if want := ShellJoin([]string{"--repo", "o/r", "--pr", "7"}); !strings.HasSuffix(command, want) {
		t.Errorf("command %q, want suffix %q", command, want)
	}
	reply = `{` + envelope + `,"error":"unknown op \"github-times\"; nothing was changed","refused":true}`
	_, err := GitHubTimes(ssh, hostops.TimesRequest{Repo: "o/r", PR: 7})
	if outdated := new(OutdatedError); !errors.As(err, &outdated) || outdated.Op != "github-times" {
		t.Errorf("an older host: %v", err)
	}
}

// timesClient reads GitHub times itself, in process.
type timesClient struct{ Client }

func (timesClient) GitHubTimes(hostops.TimesRequest) (hostops.Times, error) {
	return hostops.Times{PR: &hostops.PRTimes{Number: 9}}, nil
}

func TestGitHubTimesUsesAClientThatReadsThemItself(t *testing.T) {
	if got, err := GitHubTimes(timesClient{}, hostops.TimesRequest{Repo: "o/r"}); err != nil || got.PR.Number != 9 {
		t.Fatalf("%+v, %v", got, err)
	}
	if _, err := GitHubTimes(nil, hostops.TimesRequest{Repo: "o/r"}); err == nil {
		t.Fatal("a client without the op read times")
	}
}
