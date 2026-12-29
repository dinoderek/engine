package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/telegram"
)

// The acceptance tests of unattended decisions, relaxed merging and later
// edits, on the operations fleet: the real server, coordinator and host ops.

// unattended sets item's unattended settings as the operator.
func (f *opsFleet) unattended(item string, args ...string) {
	f.t.Helper()
	f.mustOperator(append([]string{"unattended", item}, args...)...)
}

// decisionOn is what settled question id on item: its kind, author and body.
func (f *opsFleet) decisionOn(item string, id int) control.Update {
	f.t.Helper()
	for _, u := range f.updates(item) {
		if u.ReplyTo == id && (u.Kind == "decision" || u.Kind == "resolved") {
			return u
		}
	}
	return control.Update{}
}

// judgeWith makes h's Claude Code answer every decider with fields over a
// hand-back, keeping the evidence it read in the returned file.
func judgeWith(h *opsHost, fields map[string]any) string {
	h.f.t.Helper()
	answer := map[string]any{"outcome": "hand-back", "choice": "", "answer": "", "reason": "the card asks for it", "undo": "one line", "evidence": []string{"diff"}}
	for k, v := range fields {
		answer[k] = v
	}
	out, _ := json.Marshal(map[string]any{"structured_output": answer})
	evidence := filepath.Join(h.home, "evidence.json")
	writeExec(h.f.t, filepath.Join(h.home, "bin", "claude"), "#!/bin/sh\n/bin/cat > "+evidence+"\necho '"+string(out)+"'\n")
	return evidence
}

// decide runs the pass that starts a decider and the one that collects it.
func (f *opsFleet) decide() {
	f.t.Helper()
	f.pass()
	f.coord.SettleDeciders()
	f.pass()
}

var twoWays = []string{"--class", "product", "--choice", "Short", "--choice", "Long", "--undo", "Rename one flag"}

// With a zero wait a recommended question never stops its session; with a
// longer one the recommendation stands once it passes; the agent decider,
// run by the asking host's own engine on the session's diff, writes its own
// answer or hands the question back; a reserved question waits however long;
// and every decision is listed once in the day's digest.
func TestAnUnattendedTaskIsDecidedForAndReservedQuestionsWait(t *testing.T) {
	t.Parallel()
	f := newOpsFleet(t, "mac", "box")
	tg := newFakeTelegram(t)
	loop := &telegram.Loop{Service: f.coord.Service, Bot: tg.bot(), Chat: operatorChat, Dashboard: dashboardURL, Logf: t.Logf}
	telegramPass := func() []string {
		t.Helper()
		if err := errors.Join(loop.Pass(t.Context(), f.clock.now()), loop.Reports(t.Context(), f.clock.now())); err != nil {
			t.Fatal(err)
		}
		var sent []string
		for _, c := range tg.sent("sendMessage") {
			sent = append(sent, textOf(c))
		}
		return sent
	}
	f.mustOperator("report", "settings", "notifications", "all")
	f.mustOperator("report", "settings", "progress_times", "none")
	f.mustOperator("report", "settings", "pinned_status", "off")
	telegramPass() // pairs, and takes the first day's digest, with nothing in it
	task := f.task("Name the flag")
	f.passes(2)
	s := runningSession(f, task)
	s.commit("flag.txt", "the flag itself")
	recommended := append([]string{"--recommend", "0"}, twoWays...)

	f.unattended(f.plan.ID, "on", "--wait", "0")
	var asked control.Response
	if err := json.Unmarshal([]byte(s.must(append([]string{"ask", task.ID, "Which name?"}, recommended...)...)), &asked); err != nil || len(asked.Updates) < 2 {
		t.Fatalf("a zero wait: %+v, %v", asked, err)
	}
	now := asked.Updates[1]
	if now.Kind != "decision" || now.Body != "Short" || now.Author != control.DeciderRecommendation || f.get(task.ID).State != "running" {
		t.Fatalf("a zero wait: %+v, task %s", now, f.get(task.ID).State)
	}

	f.unattended(task.ID, "on", "--wait", "30m")
	timed := askAndHold(t, s, "Which case?", recommended...)
	f.clock.add(29 * time.Minute)
	f.pass()
	if got := f.decisionOn(task.ID, timed); got.ID != 0 {
		t.Fatalf("decided early: %+v", got)
	}
	f.clock.add(time.Minute)
	f.pass()
	if got := f.decisionOn(task.ID, timed); got.Author != control.DeciderRecommendation || got.Body != "Short" || got.Undo != "Rename one flag" || f.get(task.ID).State != "running" {
		t.Fatalf("after the wait: %+v, task %s", got, f.get(task.ID).State)
	}

	f.unattended(task.ID, "on", "--decider", "agent")
	evidence := judgeWith(s.h, map[string]any{"outcome": "answer", "answer": "Drop the flag"})
	judged := askAndHold(t, s, "Which default?", recommended...)
	f.clock.add(30 * time.Minute)
	f.decide()
	if got := f.decisionOn(task.ID, judged); got.Author != control.DeciderAgent || got.Body != "Drop the flag" || got.Reason != "the card asks for it" || f.get(task.ID).State != "running" {
		t.Fatalf("the agent: %+v, task %s\n%s", got, f.get(task.ID).State, f.logs)
	}
	read, err := os.ReadFile(evidence)
	if err != nil {
		t.Fatal(err)
	}
	wantIn(t, string(read), "Which default?", "+the flag itself", "Name the flag", "Hardened.")

	judgeWith(s.h, nil)
	unsure := askAndHold(t, s, "Which docs?", twoWays...)
	f.clock.add(30 * time.Minute)
	f.decide()
	reserved := askAndHold(t, s, "Which token may it read?", "--class", "security", "--choice", "Read", "--choice", "Write", "--recommend", "0")
	f.clock.add(20 * time.Hour)
	f.decide()
	for name, q := range map[string]int{"handed back": unsure, "reserved": reserved} {
		if got := f.decisionOn(task.ID, q); got.ID != 0 {
			t.Errorf("the %s question was decided: %+v", name, got)
		}
		wantIn(t, f.mustOperator("inbox"), fmt.Sprintf(`"id": %d`, q))
		f.mustOperator("resolve", fmt.Sprint(q), "Short")
	}
	if f.get(task.ID).State != "running" {
		t.Errorf("after the operator's answers the task is %s", f.get(task.ID).State)
	}

	f.clock.add(12 * time.Hour)
	var digests []string
	for range 2 {
		digests = nil
		for _, m := range telegramPass() {
			if strings.Contains(m, "taken for you") {
				digests = append(digests, m)
			}
		}
	}
	if len(digests) != 1 {
		t.Fatalf("digests: %q", digests)
	}
	wantIn(t, digests[0], "3 decisions", "Which name?", "Which case?", "Which default?", "Drop the flag", "Rename one flag")
}

// A question back in the pane pauses the deadline and an answer in other
// words, quoted, settles it; a decision overturned after its merge starts a
// repair; and with the mode off again a question waits for the operator.
func TestAPaneConversationAnOverturnAfterTheMergeAndTheModeOff(t *testing.T) {
	t.Parallel()
	f := newOpsFleet(t, "mac", "box")
	task, other := f.task("Name the flag"), f.task("Add a switch")
	f.task("Accept", task.ID, other.ID)
	f.passes(2)
	s := runningSession(f, task)
	recommended := append([]string{"--recommend", "0"}, twoWays...)
	f.unattended(task.ID, "on", "--wait", "30m")

	question := askAndHold(t, s, "Which name?", recommended...)
	f.clock.add(29 * time.Minute)
	typeIntoPane(s, "What would Long be called?")
	f.clock.add(29 * time.Minute)
	f.pass()
	if got := f.decisionOn(task.ID, question); got.ID != 0 || f.get(task.ID).State != "needs-human" {
		t.Fatalf("mid-conversation: %+v, task %s", got, f.get(task.ID).State)
	}
	typeIntoPane(s, "Then the second one, please")
	s.must("answered", fmt.Sprint(question), "Long", "--quote", "the second one, please")
	if got := f.decisionOn(task.ID, question); got.Kind != "resolved" || !strings.HasPrefix(got.Body, "Long") || f.get(task.ID).State != "running" {
		t.Fatalf("the quoted answer: %+v, task %s", got, f.get(task.ID).State)
	}

	timed := askAndHold(t, s, "Which case?", recommended...)
	f.clock.add(30 * time.Minute)
	f.pass()
	decision := f.decisionOn(task.ID, timed)
	if decision.Kind != "decision" {
		t.Fatalf("the timed question: %+v", decision)
	}
	s.review(s.commit("flag.txt", "Name the flag"), "Name the flag", "Names it.")
	f.passes(2)
	if got := f.get(task.ID).State; got != "done" {
		t.Fatalf("the task is %s\n%s", got, f.logs)
	}
	var out control.Response
	if err := json.Unmarshal([]byte(f.mustOperator("overturn", fmt.Sprint(decision.ID), "Use Long")), &out); err != nil || out.Repair == nil {
		t.Fatalf("overturned after the merge: %+v, %v", out, err)
	}
	wantIn(t, f.get(out.Repair.Task).Body, "Use Long")
	wantIn(t, f.mustOperator("decisions"), `"kind": "overturned"`, "Use Long")

	o := runningSession(f, other)
	waits := askAndHold(t, o, "Which name?", recommended...)
	f.clock.add(48 * time.Hour)
	f.decide()
	if got := f.decisionOn(other.ID, waits); got.ID != 0 || f.get(other.ID).State != "needs-human" {
		t.Fatalf("with the mode off: %+v, task %s", got, f.get(other.ID).State)
	}
}

// A green head several commits behind main lands as it is in relaxed mode,
// with no turn or question; in strict mode the same head is handed back.
func TestABehindGreenHeadMergesUntouchedOnlyInRelaxedMode(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"relaxed", "strict"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			f := newOpsFleet(t, "mac", "box")
			f.mustOperator("repo", "gates", f.repo.ID, "--version", fmt.Sprint(f.get(f.repo.ID).Version), "--focused", focusedCommand, "--full", fullCommand, "--check", "test")
			f.mustOperator("repo", "behind", f.repo.ID, mode, "--version", fmt.Sprint(f.get(f.repo.ID).Version))
			task := f.task("Add a flag")
			f.passes(2)
			s := runningSession(f, task)
			head := s.commit("flag.txt", "Add a flag")
			for i := range 3 {
				f.seedMain(map[string]string{fmt.Sprintf("other%d.txt", i): "theirs"})
			}
			n := s.review(head, "Add a flag", "Adds the flag.")
			f.passes(3)
			pr, kinds := f.github.pr(n), strings.Join(updateKinds(f, task.ID), " ")
			turned := strings.Contains(kinds, control.MergeTurn) || strings.Contains(kinds, control.MergeRefused)
			if mode == "strict" {
				if pr.State != "OPEN" || !turned || f.get(task.ID).State == "done" {
					t.Fatalf("strict: PR %s, updates %s", pr.State, kinds)
				}
				return
			}
			if pr.State != "MERGED" || pr.Head != head || turned || strings.Contains(kinds, "ask") || f.get(task.ID).State != "done" {
				t.Fatalf("relaxed: PR %s at %s, want %s; updates %s\n%s", pr.State, pr.Head, head, kinds, f.logs)
			}
			for _, file := range []string{"flag.txt", "other0.txt", "other2.txt"} {
				f.github.originGit("show", "main:"+file)
			}
		})
	}
}

// After the plan's full gate passed on its final candidate, a Markdown edit
// is delivered on static checks alone: the full command never runs again.
func TestAMarkdownEditAfterTheFullGateNeedsNoOtherFullGate(t *testing.T) {
	t.Parallel()
	sc := newScenario(t)
	sc.integrateTasks()
	sc.passes(2)
	s := sc.session(sc.acc)
	s.finalTurn()
	n := s.openFinal()
	s.mustIntegrate(sc.tip(), s.candidate("reader/final.sh", "true"), control.ScopeFull, fullCommand)
	sc.pass()
	tested := sc.tip()
	s.h.git(s.worktree, "fetch", "--quiet", "origin", tested)
	s.h.git(s.worktree, "reset", "--quiet", "--hard", tested)
	docs := s.candidate("docs/reader.md", "# Reader")
	evidence := s.evidence(tested, docs, control.ScopeDocs, "./dev test docs-check")
	s.must(append([]string{"task", "integrate", s.task, "--head", docs}, evidence...)...)
	sc.pass()
	if sc.tip() != docs {
		t.Fatalf("the edit is not the tip: %v", updateKinds(sc.opsFleet, sc.acc.ID))
	}
	if item := sc.get(sc.acc.ID); item.State != "in-review" {
		s.inReview(sc.github.url(n))
	}
	// The final request carries the evidence of the edit, on main.
	evidence[1] = sc.originAt("main")
	args := append([]string{"task", "merge-ready", s.task, "--pr", sc.github.url(n), "--head", docs, "--method", "squash"}, evidence...)
	s.must(args...)
	sc.passes(2)
	plan := sc.get(sc.plan.ID)
	if plan.State != "done" || plan.Delivered.Head != docs || plan.Delivered.FullGates != 1 {
		t.Fatalf("plan %s, delivery %+v", plan.State, plan.Delivered)
	}
}
