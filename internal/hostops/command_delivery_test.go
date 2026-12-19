package hostops

import (
	"strings"
	"testing"
)

// plan-branch and integrate print their code, the tip and the reason inside
// the envelope, exit 0 for every decided outcome, and 1 for a refusal or an
// unknown outcome.
func TestPlanBranchAndIntegrateCommands(t *testing.T) {
	t.Parallel()
	p := newPlanRemote(t)
	h := newHome(t, "mac")
	p.d.Home = h.dir
	a := p.publish(p.commit("task a", p.main), "task-a")
	repo := []string{"--json", "--repo", "o/r", "--remote", p.bare, "--branch", planBranch}
	integrate := func(expected, head string) []string {
		return append([]string{"integrate"}, append(repo, "--expected-tip", expected, "--head", head, "--form", "task")...)
	}
	cases := []struct {
		args       []string
		code       int
		key, value string
	}{
		{append([]string{"plan-branch"}, repo...), 0, "code", BranchMissing},
		{append(append([]string{"plan-branch"}, repo...), "--base", p.main), 0, "tip", p.main},
		{integrate(p.main, a), 0, "code", IntegrateDone},
		{integrate(p.main, a), 0, "code", IntegrateAlready},
		{integrate(p.main, p.publish(p.commit("task b", p.main), "task-b")), 0, "code", IntegrateStale},
		{append(append([]string{"plan-branch"}, repo...), "--base", "abc"), 1, "refused", "true"},
		{integrate(a, a), 1, "refused", "true"},
		{[]string{"integrate", "--json", "--repo", "o/r", "--force"}, 1, "error", "flag provided but not defined: -force"},
	}
	for _, c := range cases {
		code, reply, _ := call(t, p.d, "", c.args...)
		got, _ := reply[c.key].(string)
		if b, ok := reply[c.key].(bool); ok {
			got = map[bool]string{true: "true", false: "false"}[b]
		}
		if code != c.code || !strings.Contains(got, c.value) || reply["protocol"] != float64(Protocol) || reply["host"] != "mac" {
			t.Errorf("%v: exit %d, reply %v; want %s %q", c.args, code, reply, c.key, c.value)
		}
	}
	p.d.Run = failPush(false)
	code, reply, _ := call(t, p.d, "", integrate(a, p.publish(p.commit("task c", a), "task-c"))...)
	if code != 1 || reply["refused"] != false || reply["error"] == nil {
		t.Errorf("an unknown outcome: exit %d, reply %v", code, reply)
	}
}
