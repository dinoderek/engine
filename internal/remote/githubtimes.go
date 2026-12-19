package remote

import (
	"fmt"
	"strconv"

	"github.com/dinoderek/engine/internal/hostops"
)

// GitHubTimes has the host read a task's GitHub times with its gh (the
// github-times op): the coordinator's fetch for the task's timeline.
func GitHubTimes(client Client, r hostops.TimesRequest) (hostops.Times, error) {
	switch c := client.(type) {
	case Local:
		return hostops.GitHubTimes(c.Deps, r)
	case SSH:
		args := []string{"--repo", r.Repo}
		if r.PR > 0 {
			args = append(args, "--pr", strconv.Itoa(r.PR))
		}
		for _, b := range r.Branches {
			args = append(args, "--branch", b)
		}
		var reply hostops.Times
		return reply, c.callOp("github-times", args, &reply)
	default:
		if c, ok := client.(interface {
			GitHubTimes(hostops.TimesRequest) (hostops.Times, error)
		}); ok {
			return c.GitHubTimes(r)
		}
		return hostops.Times{}, fmt.Errorf("host client does not read GitHub times")
	}
}
