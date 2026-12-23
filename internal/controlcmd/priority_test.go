package controlcmd

import "testing"

func TestPriorityCLI(t *testing.T) {
	e, _ := environment(t)
	repo := command(t, e, "repo", "add", "--title", "Demo", "--slug", "owner/demo", "--remote", "ssh://example.test/demo").Item
	p := command(t, e, "plan", "create", "--word", "demo", "--repo", repo.ID, "--title", "Feature", "--priority", "p1").Item
	if p.Priority != "P1" {
		t.Fatal(p)
	}
	task := command(t, e, "task", "create", "--word", "demo", "--repo", repo.ID, "--plan", p.ID, "--title", "Task", "--priority", "P0").Item
	if task.Priority != "P0" {
		t.Fatal(task)
	}
	cleared := command(t, e, "task", "edit", task.ID, "--version", "1", "--priority", "inherit").Item
	if cleared.Priority != "" || cleared.Title != "Task" {
		t.Fatal(cleared)
	}
	command(t, e, "plan", "approve", p.ID, "--version", "1")
	running := command(t, e, "run", p.ID).Item
	updated := command(t, e, "plan", "edit", p.ID, "--version", itoa(running.Version), "--priority", "P0").Item
	if updated.Priority != "P0" || !updated.Coordinating || updated.ApprovedVersion != 1 || updated.Version != running.Version+1 {
		t.Fatal(updated)
	}
	edited := command(t, e, "plan", "edit", p.ID, "--version", itoa(updated.Version), "--priority", "P1", "--body", "kept").Item
	if edited.Priority != "P1" || edited.Body != "kept" || edited.Title != "Feature" || !edited.Coordinating {
		t.Fatal(edited)
	}
}
