package setup

import (
	"slices"
	"testing"

	"github.com/dinoderek/engine/internal/hosts"
)

// A step sees the keys declared for its host and harness, in name order.
func TestStepTargetAPIKeys(t *testing.T) {
	r := &runner{host: hosts.Host{Name: "mac"}, cfg: &hosts.Config{APIKeys: map[string]hosts.APIKey{
		"b":     {Hosts: []string{"box", "mac"}, Harnesses: []string{"codex"}},
		"a":     {Hosts: []string{"mac"}, Harnesses: []string{"claude", "codex"}},
		"other": {Hosts: []string{"box"}, Harnesses: []string{"codex"}},
		"cl":    {Hosts: []string{"mac"}, Harnesses: []string{"claude"}},
	}}}
	if got := (stepTarget{r}).APIKeys("codex"); !slices.Equal(got, []string{"a", "b"}) {
		t.Errorf("keys %v", got)
	}
	if got := (stepTarget{&runner{host: hosts.Host{Name: "mac"}, cfg: &hosts.Config{}}}).APIKeys("codex"); len(got) != 0 {
		t.Errorf("no declarations: %v", got)
	}
}
