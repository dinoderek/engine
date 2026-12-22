package cli

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"sync"
	"testing"

	"github.com/dinoderek/engine/internal/control"
)

func TestConcurrentFollowUpsResumeBothBranchesAfterRestart(t *testing.T) {
	t.Parallel()
	f := newOpsFleet(t, "mac", "devbox")
	tasks := []control.Item{f.task("Add flag"), f.task("Add option")}
	f.task("Acceptance", tasks[0].ID, tasks[1].ID)
	f.passes(2)
	card := filepath.Join(t.TempDir(), "card")
	writeFile(t, card, "## Outcome\nFix syntax\n## Tests\nExercise parser")
	var sessions []*opsSession
	var heads []string
	var args [][]string
	for _, task := range tasks {
		s := f.session(task)
		sessions = append(sessions, s)
		heads = append(heads, s.commit(task.ID+".txt", task.Title))
		args = append(args, []string{"follow-up", task.ID, "--title", "Repair syntax", "--fingerprint", "parser:syntax", "--body-file", card, "--blocking", "--version", fmt.Sprint(f.get(task.ID).Version), "--request-key", "same-key"})
	}
	if code, _, _ := sessions[0].engine(args[0]...); code == 0 {
		t.Fatal("default on")
	}
	f.mustOperator("repo", "follow-ups", f.repo.ID, "on", "--version", fmt.Sprint(f.get(f.repo.ID).Version))
	if code, _, _ := sessions[0].engine(args[1]...); code == 0 {
		t.Fatal("reported for sibling")
	}
	replies, a := concurrentReports(t, sessions, args)
	f.stop()
	f.start()
	for i, s := range sessions {
		if got := s.must(args[i]...); got != replies[i] {
			t.Fatalf("changed replay: %s", got)
		}
		if code, _, _ := s.engine(append(args[i], "--title", "Mismatch")...); code == 0 {
			t.Fatal("replayed changed payload")
		}
	}
	if len(f.said(a.Task, "report")) != 2 {
		t.Fatal("duplicate or missing report")
	}
	f.passes(4)
	for _, s := range sessions {
		if got := f.attempts(s.task); len(got) != 1 || got[0].Reason != control.EndWaiting || s.h.tmux.window(s.name) != nil {
			t.Fatalf("early dispatch or retained window: %+v", got)
		}
	}
	if got := f.attempts(a.Task); len(got) != 1 || got[0].State != "running" {
		t.Fatalf("repair attempts %+v\n%s", got, f.logs)
	}
	repair := f.session(f.get(a.Task))
	mergeAndRelease(f, repair)
	f.passes(4)
	for i, s := range sessions {
		if got := f.attempts(s.task); len(got) != 2 || got[1].State != "running" {
			t.Fatalf("resume %+v\n%s", got, f.logs)
		}
		resumesOn(t, f.session(tasks[i]), s.branch, heads[i])
	}
}

func concurrentReports(t *testing.T, sessions []*opsSession, args [][]string) ([2]string, *control.Repair) {
	t.Helper()
	var wg sync.WaitGroup
	var replies [2]string
	for i, s := range sessions {
		vars := s.runVars()
		wg.Go(func() {
			code, out, msg := s.h.engine(vars, "", args[i]...)
			if code != 0 {
				t.Errorf("report %d: %s", i, msg)
			}
			replies[i] = out
		})
	}
	wg.Wait()
	var results [2]control.Response
	for i, reply := range replies {
		if err := json.Unmarshal([]byte(reply), &results[i]); err != nil || results[i].Repair == nil {
			t.Fatalf("report %d: %v %s", i, err, reply)
		}
	}
	a, b := results[0].Repair, results[1].Repair
	if a.Task != b.Task || a.Plan != b.Plan || a.Disposition == b.Disposition || !a.Blocking || !b.Blocking {
		t.Fatalf("%+v %+v", a, b)
	}
	return replies, a
}

func TestNonblockingFollowUpKeepsReporterAndRefusesNestedRepair(t *testing.T) {
	t.Parallel()
	f := newOpsFleet(t, "mac", "devbox")
	task := f.task("Add flag")
	f.passes(2)
	s := f.session(task)
	f.mustOperator("repo", "follow-ups", f.repo.ID, "on", "--version", fmt.Sprint(f.get(f.repo.ID).Version))
	card := filepath.Join(t.TempDir(), "card")
	report := func(id string) []string {
		return []string{"follow-up", id, "--title", "Repair parser", "--body-file", card, "--fingerprint", "parser", "--version", fmt.Sprint(f.get(id).Version)}
	}
	writeFile(t, card, "## Outcome\nFix syntax")
	if code, _, _ := s.engine(report(task.ID)...); code == 0 {
		t.Fatal("accepted missing tests")
	}
	writeFile(t, card, "## Outcome\nFix syntax\n## Tests\nExercise parser")
	var first, second control.Response
	for _, out := range []*control.Response{&first, &second} {
		if err := json.Unmarshal([]byte(s.must(report(task.ID)...)), out); err != nil {
			t.Fatal(err)
		}
	}
	if first.Repair.Disposition != "created" || second.Repair.Disposition != "reused" || first.Repair.Task != second.Repair.Task {
		t.Fatalf("reports %+v %+v", first, second)
	}
	f.passes(4)
	repair := f.get(first.Repair.Task)
	if code, _, _ := f.session(repair).engine(report(repair.ID)...); code == 0 {
		t.Fatal("recursive repair")
	}
	if now := f.get(task.ID); now.State != "running" || len(now.Depends) != 0 || f.session(task).runID != s.runID {
		t.Fatalf("reporter %+v", now)
	}
}
