package hostops

import (
	"path/filepath"
	"testing"

	"github.com/dinoderek/engine/internal/control"
)

// The integration branch the server allocates is one the host ops take.
func TestTheServersIntegrationBranchIsAValidPlanBranch(t *testing.T) {
	t.Parallel()
	st, err := control.Open(filepath.Join(t.TempDir(), "control.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	s := control.Service{Store: st}
	operator := control.Actor{Name: "operator", Role: "operator"}
	exec := func(r control.Request) control.Item {
		t.Helper()
		r.Key = control.Secret()
		out, err := s.Execute(operator, r)
		if err != nil {
			t.Fatal(err)
		}
		return *out.Item
	}
	repo := exec(control.Request{Op: "create", Item: control.Item{Kind: "repo", Title: "Demo", Slug: "o/r", Remote: "remote"}})
	repo = exec(control.Request{Op: "gates", ID: repo.ID, Version: repo.Version, Item: control.Item{Gates: &control.GateContract{Focused: "a", Full: "b"}}})
	plan := exec(control.Request{Op: "create", Item: control.Item{Kind: "plan", Repo: repo.ID, Title: "Feature", Delivery: control.DeliveryPlan}})
	if b := plan.Integration.Branch; !validBranch(b) {
		t.Fatalf("host ops refuse the server's branch %q", b)
	}
}
