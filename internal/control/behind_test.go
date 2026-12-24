package control

import (
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/gate"
)

func TestBehindIsOperatorOnlyAndRequiresChecks(t *testing.T) {
	t.Parallel()
	s := service(t)
	task, worker, _ := reviewed(t, s)
	repo := itemOf(t, s, task.Repo)
	r := Request{Op: "repo-behind", ID: repo.ID, Version: repo.Version, State: "relaxed"}
	for _, actor := range []Actor{worker, coordinatorActor} {
		reject(t, s, actor, r, 403)
		reject(t, s, actor, Request{Op: "edit", ID: repo.ID, Item: Item{BehindMode: "relaxed"}}, 403)
	}
	for _, rule := range []*BehindRule{nil, {Unlisted: "refuse"}, {Unlisted: "other"}, {CommitLimit: -1}, {Version: 2}, {Paths: map[string][]string{"a": nil}}, {Paths: map[string][]string{"a": {" "}}}, {Paths: map[string][]string{"a": {"one"}}, Leaf: []string{"two"}}} {
		r.Item.BehindRule = rule
		reject(t, s, op, r, 400)
	}
	r.Item.BehindRule = &BehindRule{Paths: map[string][]string{"a": {"one"}}}
	reject(t, s, op, r, 409)
	gates := Request{Op: "gates", ID: repo.ID, Version: repo.Version, Item: Item{Gates: &GateContract{Focused: "test", Full: "all", Checks: []string{"ci"}}}}
	call(t, s, op, gates)
	reject(t, s, op, r, 409)
	r.Version++
	relaxed := call(t, s, op, r).Item
	if relaxed.BehindMode != "relaxed" || relaxed.BehindRule.Version != relaxed.Version {
		t.Fatal(relaxed)
	}
	gates.Version = relaxed.Version
	gates.Item.Gates.Checks = nil
	strict := call(t, s, op, gates).Item
	if strict.BehindMode != "strict" || strict.BehindRule != nil {
		t.Fatal(strict)
	}
	us := call(t, s, op, Request{Op: "updates", ID: repo.ID}).Updates
	if len(us) < 2 || !strings.Contains(us[len(us)-1].Body, "strict") || us[len(us)-2].Snapshot.BehindRule == nil {
		t.Fatal(us)
	}
}

func TestRefreshWindowFromLongestPassingTaskRun(t *testing.T) {
	t.Parallel()
	s := service(t)
	if err := s.write(func(tx *Tx) error {
		for _, c := range []struct {
			id, task, result string
			seconds          float64
			want             time.Duration
		}{
			{"other", "t2", "pass", 20000, TurnWait}, {"failed", "t1", "fail", 20000, TurnWait}, {"short", "t1", "pass", 1, TurnWait},
			{"long", "t1", "pass", 5612, 8815 * time.Second}, {"later", "t1", "pass", 800, 8815 * time.Second}, {"max", "t1", "pass", 30000, 3 * time.Hour},
		} {
			tx.PutGateRun(StoredGateRun{RepoID: "r1", Task: c.task, Run: gate.Run{Run: c.id, Result: c.result, Seconds: c.seconds}}, gate.Record{}, time.Time{})
			if got := tx.RefreshWindow("t1"); got != c.want {
				t.Errorf("%s: %v", c.id, got)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if (QueueEntry{Extensions: 1}).TurnWindow() != 2*TurnWait {
		t.Error("legacy turn lost extension")
	}
}

func TestRepairNamesOnlyRecentBehindMerges(t *testing.T) {
	t.Parallel()
	s := service(t)
	task, a, other := repairing(t, s)
	allowRepairs(t, s, task)
	if err := s.write(func(tx *Tx) error {
		for name, age := range map[string]time.Duration{"first": time.Hour, "second": 47 * time.Hour, "old": 48*time.Hour + time.Second} {
			u := tx.AppendUpdate(coordinatorActor, Request{ID: other.ID}, MergeMerged, name, s.now().Add(-age))
			tx.landedBehind(u, &MergedBehind{Head: name})
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	repair := call(t, s, a, reportRepair(task, false)).Repair
	body := itemOf(t, s, repair.Plan).Body
	for _, want := range []string{"first", "second", "engine repo behind " + task.Repo + " strict --version"} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q in %s", want, body)
		}
	}
	if strings.Contains(body, "at old") {
		t.Fatal(body)
	}
	now := s.now().Add(49 * time.Hour)
	s.Now = func() time.Time { return now }
	next := reportRepair(task, false)
	next.FollowUp.Fingerprint = "another"
	repair = call(t, s, a, next).Repair
	if strings.Contains(itemOf(t, s, repair.Plan).Body, "engine repo behind") {
		t.Fatal("expired notice")
	}
}

// Every area a map names must be one its paths use, no area is both lenient
// and strict, and a map may name any kind of area without the others.
func TestTheMapsNewFieldsAreValidated(t *testing.T) {
	t.Parallel()
	paths := map[string][]string{"a/": {"api"}, "docs/": {"docs"}, "db/": {"db"}, "go.mod": {"build"}}
	for name, c := range map[string]struct {
		rule BehindRule
		why  string
	}{
		"leaf alone":             {BehindRule{Leaf: []string{"docs"}}, ""},
		"full alone":             {BehindRule{Full: []string{"build"}}, ""},
		"every field":            {BehindRule{Leaf: []string{"docs"}, Shareable: []string{"docs"}, Exclusive: []string{"db"}, Full: []string{"build"}}, ""},
		"unknown shareable":      {BehindRule{Shareable: []string{"x"}, Full: []string{"build"}}, `unknown shareable area "x"`},
		"unknown exclusive":      {BehindRule{Exclusive: []string{"x"}, Full: []string{"build"}}, `unknown exclusive area "x"`},
		"unknown full":           {BehindRule{Full: []string{"x"}}, `unknown full area "x"`},
		"leaf and full":          {BehindRule{Leaf: []string{"build"}, Full: []string{"build"}}, `"build" cannot be both`},
		"shareable, exclusive":   {BehindRule{Shareable: []string{"db"}, Exclusive: []string{"db"}, Full: []string{"build"}}, `"db" cannot be both`},
		"shareable without full": {BehindRule{Shareable: []string{"docs"}}, ""},
		"exclusive without full": {BehindRule{Exclusive: []string{"db"}}, ""},
	} {
		c.rule.Paths, c.rule.Unlisted = paths, UnlistedOrdinary
		err := c.rule.validate()
		if (err == nil) != (c.why == "") || err != nil && !strings.Contains(err.Error(), c.why) {
			t.Errorf("%s: %v, want %q", name, err, c.why)
		}
	}
}
