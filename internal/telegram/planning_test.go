package telegram

import (
	"testing"

	"github.com/dinoderek/engine/internal/control"
)

func TestPlanningInvitationTracksItsOwnLink(t *testing.T) {
	t.Parallel()
	r := newRoundsLoop(t)
	p := r.do(control.Request{Op: "create", Item: control.Item{Kind: "plan", Repo: r.in.Repo, Title: "Next", Initiative: &control.InitiativeLink{ID: r.in.ID, Idea: true}}}).Item
	r.do(control.Request{Op: control.OpPlanningOpen, ID: p.ID})
	if err := r.Service.ReserveSession(p.ID, "box", "box", "claude", "c2"); err != nil {
		t.Fatal(err)
	}
	id := r.do(control.Request{Op: control.OpInitiative, ID: r.in.ID}).Initiative.Planning[0].Attempt
	if err := r.Service.SessionOpened(id, "@2", ""); err != nil {
		t.Fatal(err)
	}
	for i, url := range []string{"https://apps.example/one", "https://apps.example/two"} {
		if err := r.Service.PlanningAddress(id, url); err != nil {
			t.Fatal(err)
		}
		r.pass()
		r.pass()
		r.f.calledWith(t, "planning", 1, i)
		method := "sendMessage"
		if i == 1 {
			method = "editMessageText"
		}
		if got := opens(r.last(method)); got["Open session"] != url {
			t.Fatal(got)
		}
	}
	r.do(control.Request{Op: control.OpPlanningClose, ID: p.ID})
	r.pass()
	r.f.calledWith(t, "closed", 1, 2)
	if got := opens(r.last("editMessageText")); len(got) != 0 {
		t.Fatal(got)
	}
}
