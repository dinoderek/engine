package controlcmd

import (
	"slices"
	"strings"
	"testing"
)

func TestCLIRunAfterMakesAPlanWaitAndPsShowsIt(t *testing.T) {
	e, _ := environment(t)
	repo := command(t, e, "repo", "add", "--title", "Demo", "--slug", "x/y", "--remote", "remote").Item
	first := command(t, e, "plan", "create", "--word", "demo", "--repo", repo.ID, "--title", "First").Item
	second := command(t, e, "plan", "create", "--word", "demo", "--repo", repo.ID, "--title", "Second").Item
	waiter := command(t, e, "plan", "create", "--word", "demo", "--repo", repo.ID, "--title", "Waiter").Item
	command(t, e, "plan", "approve", waiter.ID, "--version", "1")
	waiting := command(t, e, "run", waiter.ID, "--after", first.ID+", "+second.ID).Item
	if waiting.Coordinating || !slices.Equal(waiting.After, []string{first.ID, second.ID}) {
		t.Fatalf("run --after: %+v", waiting)
	}
	ps := command(t, e, "ps").Items
	if len(ps) != 1 || ps[0].ID != waiter.ID || ps[0].Status != "waiting" || !slices.Equal(ps[0].After, waiting.After) {
		t.Fatalf("ps: %+v", ps)
	}
	for _, p := range command(t, e, "plan", "list").Items {
		if p.ID == waiter.ID && (p.Status != "waiting" || !slices.Equal(p.After, waiting.After)) {
			t.Fatalf("plan list: %+v", p)
		}
	}
}

func TestCLIAfterIsASequenceForReadsAndIDsForRun(t *testing.T) {
	e, _ := environment(t)
	r, err := Parse([]string{"updates", "t3", "--after", "12"}, e)
	if err != nil || r.After != 12 || r.Item.After != nil {
		t.Fatalf("updates --after: %+v %v", r, err)
	}
	if r, err = Parse([]string{"ps"}, e); err != nil || r.State != "task" || !r.Waiting {
		t.Fatalf("ps: %+v %v", r, err)
	}
	r, err = Parse([]string{"run", "p4", "--after", "p2,t3"}, e)
	if err != nil || r.Op != "run" || !slices.Equal(r.Item.After, []string{"p2", "t3"}) || r.After != 0 {
		t.Fatalf("run --after: %+v %v", r, err)
	}
	r, err = Parse([]string{"task", "wait", "t3", "--after", "t5", "--version", "4", "--request-key", "k"}, e)
	if err != nil || r.Op != "task-wait" || r.ID != "t3" || r.Version != 4 || r.Key != "k" || !slices.Equal(r.Item.After, []string{"t5"}) {
		t.Fatalf("task wait --after: %+v %v", r, err)
	}
	for args, want := range map[string]string{"updates t3 --after p2": "update sequence", "run p4 --after=": "names no plan or task",
		"task wait t3 --after=": "names no plan or task", "plan wait p4 --after t3": "wait requires a task"} {
		if _, err = Parse(strings.Fields(args), e); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", args, err, want)
		}
	}
	if code := Main([]string{"run", "p4", "--after", "p999"}, e); code != 1 {
		t.Fatalf("run --after an unknown plan exited %d", code)
	}
}
