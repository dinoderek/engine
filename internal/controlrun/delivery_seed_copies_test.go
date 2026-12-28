package controlrun

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/session"
)

// refs are dir's refs and the commits they name, one a line.
func (o *origin) refs(dir string) string {
	o.t.Helper()
	return o.git(dir, "for-each-ref", "--format=%(refname) %(objectname)")
}

// Copies of one delivery start alike and share nothing: each integrates its
// own change, writes its own records and is removed while others still run,
// after the test that built their seed has gone with its directory.
func TestCopiesOfADeliveryAreIndependent(t *testing.T) {
	t.Parallel()
	var s seed
	t.Run("builder", func(t *testing.T) { deliveryFrom(t, &s, buildStarted, false) })
	if _, err := os.Stat(s.tree.root); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the seed's directory is still there: %v", err)
	}
	heads := make([]string, 6)
	t.Run("copies", func(t *testing.T) {
		for i := range heads {
			t.Run(fmt.Sprint(i), func(t *testing.T) {
				t.Parallel()
				d, _ := deliveryFrom(t, &s, buildStarted, false)
				heads[i] = d.goOwnWay(fmt.Sprintf("own-%d", i))
			})
		}
	})
	slices.Sort(heads)
	if len(slices.Compact(heads)) != 6 {
		t.Errorf("the copies' changes are %v", heads)
	}
}

// goOwnWay checks that d, a new copy of a started delivery, holds nothing of
// another's. It then has task one integrate a change named own, on origin and
// in the records, beside a branch and a title so named, and returns it.
func (d *delivery) goOwnWay(own string) string {
	d.t.Helper()
	in := d.integration()
	if want := fmt.Sprintf("refs/heads/%s %s\nrefs/heads/main %s", in.Branch, d.o.main, d.o.main); d.o.refs(d.o.bare) != want {
		d.t.Fatalf("a new copy's origin has %s, want %s", d.o.refs(d.o.bare), want)
	}
	if title := d.item(d.two.ID).Title; title != "Task" {
		d.t.Errorf("a new copy's task is titled %q", title)
	}
	mutate(d.t, d.c.Service.Store, func(tx *control.Tx) error {
		two, _ := tx.Item(d.two.ID)
		two.Title = own
		tx.PutItem(two)
		return nil
	})
	d.o.change(d.o.main, own, own, own)
	head := d.request(d.worker(d.one), d.one, own+".txt", own)
	pass(d.t, d.c)
	if tip, title := d.integration().Tip, d.item(d.two.ID).Title; tip != head || title != own {
		d.t.Errorf("the plan is at %s, want %s; its task is titled %q", tip, head, title)
	}
	task := session.TaskBranchName(control.Number(d.plan.ID), control.Number(d.one.ID))
	if got, want := d.o.tip(in.Branch)+" "+d.o.tip(task), head+" "+head; got != want {
		d.t.Errorf("the plan's and the task's branches are at %s, want %s", got, want)
	}
	if refs := d.o.refs(d.o.bare); strings.Count(refs, "\n") != 3 || !strings.Contains(refs, "refs/heads/"+own+" ") {
		d.t.Errorf("origin has %s", refs)
	}
	d.o.git(d.o.bare, "update-ref", "-d", "refs/heads/"+own)
	return head
}

var hashes = regexp.MustCompile(`[0-9a-f]{40,64}`)

// atRest is all a delivery's tests can start from, less what differs between
// any two: its directory, its commits, its secrets and its branch's suffix.
func (d *delivery) atRest() string {
	d.t.Helper()
	st, err := snapshotOf(d.c.Service.Store)
	if err != nil {
		d.t.Fatal(err)
	}
	clone := filepath.Join(d.root, homeDir, ".local", "share", "engine", "control-repos", "owner", "demo")
	config, err := os.ReadFile(filepath.Join(clone, ".git", "config"))
	if err != nil {
		d.t.Fatal(err)
	}
	secrets := []string{d.root, "ROOT", d.integration().Branch, "BRANCH"}
	for _, l := range d.h.launches {
		secrets = append(secrets, l.Credential, "CREDENTIAL")
	}
	out, err := json.MarshalIndent([]any{
		st.Items, st.Attempts, st.Updates, st.Queue, st.Hosts, d.plan, d.one, d.two, d.three, d.acc,
		d.h.status, d.h.calls, d.h.launches, d.h.released, d.h.outcomes, d.h.heads, d.h.typed, d.g.reads, d.g.creates, d.g.integrates,
		strings.Split(string(config), "\n"), strings.Split(d.o.refs(clone), "\n"), strings.Split(d.o.refs(d.o.bare), "\n"),
		strings.Split(d.o.git(clone, "status", "--porcelain", "--branch"), "\n"),
	}, "", " ")
	if err != nil {
		d.t.Fatal(err)
	}
	return hashes.ReplaceAllString(strings.NewReplacer(secrets...).Replace(string(out)), "HASH")
}

// A copy starts where a delivery that made every service call and pass itself,
// on a copy of the origin alone, does.
func TestACopiedDeliveryMatchesALiveOne(t *testing.T) {
	t.Parallel()
	live := func() *delivery {
		d := deliveryAt(t, originRoot(t), false)
		d.approve(d.o.bare)
		return d
	}
	started, integrated := live(), live()
	started.started()
	integrated.integrateAll()
	copied, _, commits := integratedDelivery(t, false)
	for name, c := range map[string][2]*delivery{
		"started":    {startedDelivery(t, false), started},
		"integrated": {copied, integrated},
	} {
		got, want := strings.Split(c[0].atRest(), "\n"), strings.Split(c[1].atRest(), "\n")
		for i := range min(len(got), len(want)) {
			if got[i] != want[i] {
				t.Errorf("%s: line %d is %s, want %s", name, i, got[i], want[i])
			}
		}
		if len(got) != len(want) {
			t.Errorf("%s: %d lines, want %d", name, len(got), len(want))
		}
	}
	for _, task := range []control.Item{copied.one, copied.two, copied.three} {
		if got := copied.item(task.ID).Integrated; got == nil || got.Commit != commits[task.ID] {
			t.Errorf("%s was integrated as %+v, returned as %q", task.ID, got, commits[task.ID])
		}
	}
}

// The tests' Git starts no upkeep of a repository that lives for one test.
// With Git's own defaults the same commands do.
func TestFixtureGitRunsNoUpkeep(t *testing.T) {
	t.Parallel()
	for name, env := range map[string][]string{"defaults": {"GIT_CONFIG_GLOBAL=" + os.DevNull}, "fixtures": nil} {
		o, trace := newOrigin(t), filepath.Join(t.TempDir(), "trace")
		for _, args := range [][]string{
			{"commit", "--quiet", "--allow-empty", "-m", "next"},
			{"push", "--quiet", o.bare, "HEAD:refs/heads/next"},
			{"fetch", "--quiet", o.bare, "refs/heads/next"},
		} {
			all := append(append(slices.Clone(isolatedGit), env...), "GIT_TRACE2_EVENT="+trace)
			if _, err := session.RunCommand(o.work, all, "git", args...); err != nil {
				t.Fatal(err)
			}
		}
		data, err := os.ReadFile(trace)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(data), `"name":"receive-pack"`) {
			t.Fatalf("%s: the trace misses Git's child processes", name)
		}
		upkeep := regexp.MustCompile(`"name":"(gc|maintenance)"`).FindAllString(string(data), -1)
		if (len(upkeep) > 0) != (name == "defaults") {
			t.Errorf("%s: Git ran %v", name, upkeep)
		}
	}
}

// The merging host keeps its home, and so its clone, from one call to the next.
func TestTheMergingHostKeepsItsClone(t *testing.T) {
	t.Parallel()
	gh := newGitHub(t, newOrigin(t).bare)
	first := gh.deps()
	if second := gh.deps(); second.Home != first.Home {
		t.Errorf("the second call is on %s, the first on %s", second.Home, first.Home)
	}
	if _, err := os.Stat(filepath.Join(first.Home, ".local", "share", "engine", "control-repos", "owner", "demo", ".git")); err != nil {
		t.Errorf("the host has no clone: %v", err)
	}
}
