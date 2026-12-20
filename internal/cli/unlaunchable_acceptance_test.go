package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
)

// dispatchTexts are the bodies of the item's dispatch updates, oldest
// first, as `engine updates` prints them.
func (f *opsFleet) dispatchTexts(id string) []string {
	f.t.Helper()
	var out control.Response
	if err := json.Unmarshal([]byte(f.mustOperator("updates", id)), &out); err != nil {
		f.t.Fatal(err)
	}
	var texts []string
	for _, u := range out.Updates {
		if u.Kind == "dispatch" {
			texts = append(texts, u.Body)
		}
	}
	return texts
}

// unlaunchable is what `engine host status` on h says of each listed
// harness it cannot launch.
func unlaunchable(t *testing.T, h *opsHost) map[string]string {
	t.Helper()
	code, out, errOut := h.engine(nil, "", "host", "status", "--json")
	var status hostops.Status
	if code != 0 || json.Unmarshal([]byte(out), &status) != nil {
		t.Fatalf("engine host status on %s: exit %d: %s%s", h.name, code, errOut, out)
	}
	return status.Unlaunchable
}

// A host whose harness binary goes missing between the pass's status read
// and its launch refuses the launch for its own setup: the dispatch ends
// refused with one update naming the refusal, and the next pass dispatches
// the task to the other host. The host's status then reports the pair
// unlaunchable, and placement passes it over for another task, though it is
// the host placement would otherwise pick; once the binary is back, the host
// takes a task again. Each dispatch update names its host, its harness and
// the rule that picked the harness.
func TestAMissingHarnessBinaryIsRedispatchedSkippedAndPlacedAgain(t *testing.T) {
	t.Parallel()
	f := newOpsFleet(t, "mac", "box")
	f.pass() // readiness
	// box, first by name, is the host placement would otherwise pick.
	box, mac := f.hosts["box"], f.hosts["mac"]
	bin := filepath.Join(box.home, "bin", "claude")
	missing := bin + " is not an executable claude binary (hosts.toml, host box, bin): it does not exist"
	box.mu.Lock()
	box.beforeSpawn = func() {
		if err := os.Remove(bin); err != nil {
			t.Error(err)
		}
	}
	box.mu.Unlock()
	first := f.task("Add a flag")
	f.pass()
	refused := f.attempts(first.ID)
	if len(refused) != 1 || refused[0].Host != "box" || refused[0].Reason != control.EndRefused ||
		refused[0].RefusalCause != hostops.CauseConfig || refused[0].Refusal != missing || f.get(first.ID).State != "todo" {
		t.Fatalf("the refused launch left %+v, task %s\n%s", refused, f.get(first.ID).State, f.logs)
	}
	wantNothingLeft(t, box, first, refused[0])

	f.pass()
	moved := f.current(first)
	if moved.Host != "mac" || moved.State != "running" || mac.tmux.window(opsWindow(first)) == nil {
		t.Fatalf("not redispatched to mac within one pass: %+v\n%s", moved, f.logs)
	}
	told := "refused: box cannot launch claude: " + missing + ". Ended the dispatch; the task goes to the next eligible host and harness."
	if said := f.said(first.ID, "say"); len(said) != 1 || said[0] != told {
		t.Errorf("the refusal's updates %q, want one: %q", said, told)
	}
	if got := unlaunchable(t, box); got["claude"] != missing {
		t.Errorf("box's status reports %q unlaunchable, want claude: %q", got, missing)
	}

	second := f.task("Add a switch")
	accept := f.task("Accept", first.ID, second.ID) // a plan of several tasks has one that needs them all
	f.passes(2)
	if got := f.attempts(second.ID); len(got) != 1 || got[0].Host != "mac" || got[0].State != "running" || len(box.tmux.live()) != 0 {
		t.Fatalf("the second task's attempts %+v; box opened %q\n%s", got, box.tmux.live(), f.logs)
	}

	// With the binary back, box, first by name and with free slots, takes
	// the next task; its card pins the harness, so its update names `card`.
	writeExec(t, bin, "#!/bin/sh\nexit 0\n")
	third := *f.call(control.Request{Op: "create", PinReason: "Exercise the recovered backend", Item: control.Item{
		Kind: "task", Repo: f.repo.ID, Plan: f.plan.ID, Title: "Add a mode", Harness: "claude",
		Body: "## Outcome\n\nAdd a mode.\n\n## Tests\n\n- Unit.\n"}}).Item
	f.mustOperator("task", "edit", accept.ID, "--version", fmt.Sprint(f.get(accept.ID).Version), "--title", accept.Title,
		"--body", accept.Body, "--depends", first.ID+","+second.ID+","+third.ID)
	f.passes(2)
	placed := f.current(third)
	if placed.Host != "box" || placed.State != "running" || len(unlaunchable(t, box)) != 0 {
		t.Fatalf("box did not take a task once its binary was back: %+v\n%s", placed, f.logs)
	}

	want := map[string][]string{
		first.ID:  {refused[0].ID + " on box, claude (default)", moved.ID + " on mac, claude (default)"},
		second.ID: {f.current(second).ID + " on mac, claude (default)"},
		third.ID:  {placed.ID + " on box, claude (card)"},
	}
	for id, texts := range want {
		if got := f.dispatchTexts(id); strings.Join(got, "\n") != strings.Join(texts, "\n") {
			t.Errorf("%s's dispatch updates %q, want %q", id, got, texts)
		}
	}
}
