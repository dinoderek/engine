package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/gate"
	"github.com/dinoderek/engine/internal/session"
)

// The acceptance test of a session's gate runs, end to end on the
// operations fleet (opsfleet_test.go): what reaches the server from a
// session that calls engine gate record, one that only writes summary.md,
// and one that runs no gate.

// A session's gate record the server could not take is kept outside its
// worktree and reaches the server with the run's archive, stored once as
// archived under its task and attempt; a session that writes only
// summary.md gets a lane-level run built from its run summary; a session
// with neither gets none. The coordinator stores each host's load sample
// from its status reply; each task's timeline gate span carries its run's
// verdict; and a session's credential cannot submit for another repo.
func TestASessionsGateRunsReachTheServerByRecordArchiveOrRunSummaryAndNoOtherWay(t *testing.T) {
	t.Parallel()
	f := newOpsFleet(t, "mac", "box")
	other := f.create(control.Item{Kind: "repo", Title: "Other", Slug: "fleet/other", Remote: "ssh://example.test/other"})
	recorded := f.task("Record a gate")
	summarised := f.task("Summarise a gate", recorded.ID)
	plain := f.task("Run no gate", summarised.ID)
	f.passes(2)
	s := runningSession(f, recorded)
	for _, name := range f.names {
		if samples := loadSamples(f, name); len(samples) == 0 || samples[len(samples)-1].Load1 != 0.5 {
			t.Errorf("%s: the coordinator stored the load samples %+v", name, samples)
		}
	}
	refusesAnotherRepo(t, s, other.Slug)
	starts := map[string]time.Time{recorded.ID: s.gateSummary()}
	f.clock.add(40 * time.Second)
	f.pass()
	f.clock.add(30 * time.Second)
	code, out, errOut := s.gateRecord(unreachable)
	unsent, _ := filepath.Glob(filepath.Join(s.h.home, ".local", "share", "engine", "gate-unsent", "*.jsonl"))
	if code != 0 || out != "" || strings.Count(errOut, "\n") != 1 || len(unsent) != 1 || strings.HasPrefix(unsent[0], s.worktree) {
		t.Fatalf("server unreachable: exit %d, stdout %q, stderr %q, kept %q", code, out, errOut, unsent)
	}
	run := strings.TrimSuffix(filepath.Base(unsent[0]), ".jsonl")
	mergeAndRelease(f, s)
	f.passes(2)
	sum := runningSession(f, summarised)
	starts[summarised.ID] = sum.gateSummary()
	f.clock.add(70 * time.Second)
	untouched(t, sum, f.pass)
	mergeAndRelease(f, sum)
	f.passes(2)
	none := runningSession(f, plain)
	untouched(t, none, f.pass)
	mergeAndRelease(f, none)
	for _, task := range []control.Item{summarised, plain} {
		if out := f.mustOperator("archive", "list", task.ID); strings.Contains(out, "gate-runs/") {
			t.Errorf("%s: the archive holds a gate record:\n%s", task.Title, out)
		}
	}
	var runs []control.StoredGateRun
	f.operatorJSON(&runs, "gate", "runs", "--json", opsSlug)
	byTask := map[string][]control.StoredGateRun{}
	for _, r := range runs {
		byTask[r.Task] = append(byTask[r.Task], r)
	}
	for _, w := range []struct {
		task         control.Item
		run, arrival string
		level        string
	}{{recorded, run, control.ArrivalArchived, gate.LevelLane}, {summarised, "", control.ArrivalSummary, gate.LevelLane}} {
		got := byTask[w.task.ID]
		if len(got) != 1 || w.run != "" && got[0].Run.Run != w.run || got[0].Arrival != w.arrival || got[0].Attempt != f.attempts(w.task.ID)[0].ID ||
			!got[0].Run.Started.Equal(starts[w.task.ID]) || lanesOf(got[0])["unit"] != w.level {
			t.Errorf("%s: stored %+v; want one %s run at level %s under its attempt", w.task.Title, got, w.arrival, w.level)
			continue
		}
		verdict := regexp.MustCompile(`^unit passed in 50\.0s; gate run ` + regexp.QuoteMeta(got[0].Run.Run) + `: quiet`)
		tl := f.timeline(w.task.ID)
		if i := slices.IndexFunc(tl.Events, func(e control.TimelineEvent) bool { return e.Kind == "gate" }); i < 0 || !verdict.MatchString(tl.Events[i].Detail) {
			t.Errorf("%s: the timeline's gate span does not name the run's verdict: %q", w.task.Title, kinds(tl))
		}
	}
	if len(byTask[plain.ID]) != 0 || len(runs) != 2 {
		t.Errorf("stored %d runs, %d of the task with no gate; want 2 and none", len(runs), len(byTask[plain.ID]))
	}
	if left, _ := filepath.Glob(filepath.Join(s.h.home, ".local", "share", "engine", "gate-unsent", "*.jsonl")); len(left) != 1 {
		t.Errorf("the archive took the unsent record away: %q", left)
	}
}

// untouched fails unless the session's worktree is the same after the
// coordinator's pass as before it: engine writes nothing into it.
func untouched(t *testing.T, s *opsSession, pass func()) {
	t.Helper()
	before := treeOf(t, s.worktree)
	pass()
	if after := treeOf(t, s.worktree); !slices.Equal(after, before) {
		t.Errorf("%s: the worktree went from %q to %q", s.task, before, after)
	}
}

// gateSummary leaves the summary of a 50-second gate run that started ten
// seconds from now in the worktree, as the repo's test verb does, and
// returns its start.
func (s *opsSession) gateSummary() time.Time {
	started := s.f.clock.now().Add(10 * time.Second)
	putFile(s.f.t, filepath.Join(s.worktree, ".test-ai-results", "summary.md"),
		fmt.Sprintf("# Quality gate results\n\nRun started: %s\n\n- PASS unit (50.0s) — .test-ai-results/unit.txt\n\nOverall: PASS\n", started.Format(time.RFC3339)))
	return started
}

// gateRecord runs engine gate record in the session's worktree with its
// environment, the server it names replaced by url. The worktree's origin
// names the repository on GitHub while it runs, as a real clone's does;
// the fleet's origin is a local bare repository.
func (s *opsSession) gateRecord(url string) (int, string, string) {
	origin := s.h.git(s.worktree, "remote", "get-url", "origin")
	s.h.git(s.worktree, "remote", "set-url", "origin", "https://github.com/"+opsSlug+".git")
	defer s.h.git(s.worktree, "remote", "set-url", "origin", origin)
	vars := s.runVars()
	vars["ENGINE_SERVER_URL"] = url
	var out, errOut bytes.Buffer
	env := s.h.env(strings.NewReader(""), &out, &errOut)
	env.Getenv, env.Dir = func(k string) string { return vars[k] }, s.worktree
	env.Local = func(name string, args ...string) (string, error) {
		if name == "git" {
			return s.h.run("", nil, name, args...)
		}
		return s.h.exec(name, args...)
	}
	code := Run([]string{"gate", "record"}, env)
	return code, out.String(), errOut.String()
}

// refusesAnotherRepo fails unless the session's credential is refused a
// gate record of slug, a registered repository not its task's.
func refusesAnotherRepo(t *testing.T, s *opsSession, slug string) {
	t.Helper()
	token, err := os.ReadFile(filepath.Join(s.dir, "server-token"))
	if err != nil {
		t.Fatal(err)
	}
	data, err := gate.Encode(gate.Record{Run: gate.Run{Run: "20261120T090000Z-0bad", Repo: slug, Host: s.h.name, Lanes: "unit",
		Started: s.f.clock.now(), Seconds: 1, Result: gate.Pass, Writer: "test"}, Lanes: []gate.Lane{{Name: "unit", Seconds: 1, Result: gate.Pass, Level: gate.LevelLane}}})
	if err != nil {
		t.Fatal(err)
	}
	client := control.Client{URL: s.f.url, Token: strings.TrimSpace(string(token))}
	_, err = client.Call(context.Background(), control.Request{Op: "gate-submit", Key: control.Secret(), Body: string(data)})
	if p := (*control.Problem)(nil); !errors.As(err, &p) || p.Status != 403 {
		t.Errorf("a session's credential submitting for %s: %v; want 403", slug, err)
	}
}

// mergeAndRelease commits, opens and merges the session's PR, then has the
// session report its cleanup and go idle, so the coordinator releases it
// and archives its run.
func mergeAndRelease(f *opsFleet, s *opsSession) {
	f.t.Helper()
	head := s.commit(s.task+".go", "Change for "+s.task)
	n := s.review(head, "Change "+s.task, "Changes it.")
	for i := 0; i < 4 && f.github.pr(n).State != "MERGED"; i++ {
		f.pass()
	}
	if got := f.github.pr(n).State; got != "MERGED" {
		f.t.Fatalf("PR %d is %s; want MERGED\n%s", n, got, f.logs)
	}
	f.clock.add(2 * time.Minute)
	if err := session.WriteHarnessState(s.dir, session.HarnessState{State: session.StateWaiting, Event: "Stop", At: f.clock.now()}); err != nil {
		f.t.Fatal(err)
	}
	idleAfterCleanup(f, s)
	f.passes(2)
	if s.h.tmux.window(s.name) != nil {
		f.t.Fatalf("%s was not released\n%s", s.name, f.logs)
	}
}

// loadSamples are the host's stored load samples, oldest first.
func loadSamples(f *opsFleet, host string) []control.LoadSample {
	f.t.Helper()
	var out []control.LoadSample
	if err := f.store.Read(context.Background(), func(tx *control.Tx) error {
		out = tx.LoadSamples(host, time.Time{}, f.clock.now())
		return tx.Err()
	}); err != nil {
		f.t.Fatal(err)
	}
	return out
}
