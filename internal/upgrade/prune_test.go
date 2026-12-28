package upgrade

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// The rule keeps the newest three and the last of each of the four most
// recent ISO weeks that have one, whatever else is in the folder.
func TestTheRuleKeepsTheNewestAndTheLastOfEachWeek(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ files, keep, remove string }{
		"no backups":       {"", "", ""},
		"fewer than three": {"20261101T000000Z 20261110T000000Z", "20261110T000000Z 20261101T000000Z", ""},
		"many in one day": {"20261110T010000Z 20261110T020000Z 20261110T030000Z 20261110T040000Z 20261110T050000Z",
			"20261110T050000Z 20261110T040000Z 20261110T030000Z", "20261110T020000Z 20261110T010000Z"},
		// 9 November 2026 is a Monday: the 8th's last backup ends its week.
		"a week's edge": {"20261110T120000Z 20261110T110000Z 20261109T000000Z 20261108T235959Z 20261108T000000Z",
			"20261110T120000Z 20261110T110000Z 20261109T000000Z 20261108T235959Z", "20261108T000000Z"},
		"weeks with gaps": {"20261110T040000Z 20261110T030000Z 20261110T020000Z 20261110T010000Z 20261021T000000Z 20261020T000000Z 20260901T000000Z 20260701T000000Z 20260601T000000Z",
			"20261110T040000Z 20261110T030000Z 20261110T020000Z 20261021T000000Z 20260901T000000Z 20260701T000000Z", "20261110T010000Z 20261020T000000Z 20260601T000000Z"},
		// 28 December 2026 to 3 January 2027 is one ISO week, 2026-W53.
		"a year's end": {"20270105T000000Z 20270104T000000Z 20270103T000000Z 20270101T000000Z 20261231T000000Z 20261228T000000Z 20261227T000000Z",
			"20270105T000000Z 20270104T000000Z 20270103T000000Z 20261227T000000Z", "20270101T000000Z 20261231T000000Z 20261228T000000Z"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			names := dbNames(strings.Fields(c.files))
			slices.Sort(names) // the folder's order means nothing
			keep, remove := applyRule(backupStamps(names), "")
			if got := strings.Join(keep, " "); got != c.keep {
				t.Errorf("keeps %s\nwant  %s", got, c.keep)
			}
			if got := strings.Join(remove, " "); got != c.remove {
				t.Errorf("removes %s\nwant    %s", got, c.remove)
			}
		})
	}
	others := []string{"backup-20261109T132925Z.db", "20261109T132925Z.db.archive", "20261109T132925Z.db.old", "20261109.db", "20261399T132925Z.db", "20261109T132925Z.DB", "control.db", "x/20261109T132925Z.db"}
	if got := backupStamps(append(others, "backups/20261110T000000Z.db", "20261110T000000Z.db")); !slices.Equal(got, []string{"20261110T000000Z"}) {
		t.Errorf("read as backups: %q", got)
	}
	// A clock set wrong once must not cost the upgrade its own backup.
	ahead := strings.Fields("20280104T000000Z 20280103T000000Z 20280102T000000Z 20271201T000000Z 20271101T000000Z 20271001T000000Z 20261110T000000Z")
	if keep, _ := applyRule(ahead, "20261110T000000Z"); !slices.Contains(keep, "20261110T000000Z") {
		t.Errorf("the backup just made goes: keeps %q", keep)
	}
}

// oldBackups are five of the week before the fake's upgrade, of which the
// rule removes three once the upgrade makes its own, and a file that is not one.
var oldBackups = []string{"20261102T010000Z.db", "20261103T010000Z.db", "20261104T010000Z.db", "20261105T010000Z.db", "20261106T010000Z.db", "notes.db"}

// namedAs are the backups the output names after what.
func namedAs(out, what string) []string {
	var names []string
	for _, m := range regexp.MustCompile(`(?m)^  `+what+` (\S+\.db)`).FindAllStringSubmatch(out, -1) {
		names = append(names, m[1])
	}
	return names
}

// The dry run names the backups the upgrade then removes, and those that
// stay, its own included; it removes none itself. The report names what went
// and the space the disk gained.
func TestUpgradeRemovesTheBackupsTheDryRunNames(t *testing.T) {
	f := newFleet(t)
	f.files = slices.Clone(oldBackups)
	if _, err := f.run(true); err != nil || len(f.pruned) != 0 || !slices.Equal(f.files, oldBackups) {
		t.Fatalf("a dry run: %v, removed %q", err, f.pruned)
	}
	would, stays := namedAs(f.out.String(), "remove"), namedAs(f.out.String(), "keep")
	wantOutput(t, f, "old backups: 3 would be removed, 3 kept\n", "  keep 20261110T190000Z.db, the one it makes\n")
	if closed, err := f.run(false); err != nil || !closed {
		t.Fatalf("Run = %v, %v:\n%s", closed, err, f.out.String())
	}
	wantChanges(t, f, append(slices.Clone(fullRun), "box: prune")...)
	went := namedAs(f.out.String(), "removed")
	if want := []string{"20261104T010000Z.db", "20261103T010000Z.db", "20261102T010000Z.db"}; !slices.Equal(would, want) || !slices.Equal(went, want) || !slices.Equal(dbNames(f.pruned), want) {
		t.Errorf("the dry run names %q, the report %q, the host was told %q; want %q", would, went, f.pruned, want)
	}
	left := slices.DeleteFunc(slices.Clone(f.files), func(name string) bool { return name == "notes.db" })
	slices.Sort(left)
	slices.Reverse(left)
	if !slices.Equal(left, stays) {
		t.Errorf("left %q, the dry run kept %q", left, stays)
	}
	wantOutput(t, f, "old backups: 3 removed, 150 KiB freed; 3 kept\n", "every host is upgraded")
}

// An upgrade that failed, or whose server stopped answering, removes no
// backup; one that left only another host open does.
func TestAFailedUpgradeRemovesNoBackup(t *testing.T) {
	for name, c := range map[string]struct {
		fail   func(*fakeFleet)
		remove bool
		says   string
	}{
		"the staging":             {func(f *fakeFleet) { f.nodes["box"].install = 1 }, false, ""},
		"the stop":                {func(f *fakeFleet) { f.nodes["box"].stop = 1 }, false, ""},
		"the backup":              {func(f *fakeFleet) { f.nodes["box"].backup = 1 }, false, ""},
		"the activation":          {func(f *fakeFleet) { f.nodes["box"].activate = 1 }, false, ""},
		"the hold":                {func(f *fakeFleet) { f.nodes["box"].hold = 1 }, false, ""},
		"the start":               {func(f *fakeFleet) { f.nodes["box"].start = 1 }, false, ""},
		"a server that is silent": {func(f *fakeFleet) { f.afterStop = func() { f.downTries = 1000 } }, false, "none removed; the upgrade left an item open"},
		"the caller's plugins":    {func(f *fakeFleet) { f.pluginFail["plug update"] = true }, false, "none removed; the upgrade left an item open"},
		"the server host's setup": {func(f *fakeFleet) { f.nodes["box"].setup = 1 }, false, "none removed; the upgrade left an item open"},
		"another host's setup":    {func(f *fakeFleet) { f.nodes["lab"].setup = 1 }, true, "3 removed"},
		"the caller's setup":      {func(f *fakeFleet) { f.nodes["mac"].setup = 1 }, true, "3 removed"},
		"another host down":       {func(f *fakeFleet) { f.nodes["lab"].down = true }, true, "3 removed"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFleet(t)
			f.files = slices.Clone(oldBackups)
			c.fail(f)
			wantOpen(t, f)
			if removed := len(f.pruned) > 0; removed != c.remove {
				t.Errorf("removed %q:\n%s", f.pruned, f.out.String())
			}
			if c.says != "" {
				wantOutput(t, f, "old backups: "+c.says)
			}
		})
	}
	// The server went after its start, by the time the backups' turn comes.
	f := newFleet(t)
	f.files = slices.Clone(oldBackups)
	d := f.deps()
	d.Exec = f.exec
	answers := d.Answers
	d.Answers = func(ctx context.Context) error {
		if len(f.setups) == 3 {
			return errors.New("connection refused")
		}
		return answers(ctx)
	}
	if _, err := Run(false, d, &f.out); err != nil {
		t.Fatal(err)
	}
	if wantOutput(t, f, "none removed; the server does not answer: "); len(f.pruned) > 0 {
		t.Errorf("removed %q with the server gone", f.pruned)
	}
}

// A backup that cannot be removed, or a folder that cannot be read, is
// reported and leaves the upgrade closed.
func TestAFailedRemovalDoesNotFailTheUpgrade(t *testing.T) {
	f := newFleet(t)
	f.files = slices.Clone(oldBackups)
	f.pruneFail = map[string]string{"20261103T010000Z": "rm: cannot remove: Permission denied"}
	if closed, err := f.run(false); err != nil || !closed {
		t.Fatalf("Run = %v, %v:\n%s", closed, err, f.out.String())
	}
	wantOutput(t, f, "old backups: 2 removed, 100 KiB freed; 3 kept\n", "  not removed 20261103T010000Z.db: rm: cannot remove: Permission denied\n", "every host is upgraded")
	f = newFleet(t)
	f.files, f.listFail = slices.Clone(oldBackups), true
	if _, err := f.run(true); err != nil {
		t.Fatal(err)
	}
	wantOutput(t, f, "old backups: cannot list them: exit status 1\n")
	if closed, err := f.run(false); err != nil || !closed || len(f.pruned) > 0 {
		t.Fatalf("Run = %v, %v, removed %q", closed, err, f.pruned)
	}
	wantOutput(t, f, "old backups: none removed; cannot list them: exit status 1\n")
}

// What the host says of a removal cut short: every backup is accounted for,
// and an unknown size is not taken for none.
func TestARemovalCutShortIsAccountedFor(t *testing.T) {
	t.Parallel()
	p := &pruning{}
	p.read([]string{"10\tarchive", "90\tbackups", "removed 20261102T010000Z"}, []string{"20261102T010000Z", "20261103T010000Z"}, "timed out")
	var out strings.Builder
	p.report(&out)
	if want := "old backups: 1 removed, space freed unknown; 0 kept\n  removed 20261102T010000Z.db\n  not removed 20261103T010000Z.db: timed out\n"; out.String() != want {
		t.Errorf("reported\n%swant\n%s", out.String(), want)
	}
}

// On a real host the listing shows only files, and the removal takes a
// backup with its archive, leaves every other name, counts only the space
// that no hard link still holds, and says which backup it could not remove.
func TestTheHostRemovesABackupWithItsArchive(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	server := filepath.Join(home, ".local", "share", "engine", "server")
	write := func(name string, kib int) {
		t.Helper()
		path := filepath.Join(server, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(strings.Repeat("x", kib<<10)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	link := func(from, to string) {
		t.Helper()
		if err := errors.Join(os.MkdirAll(filepath.Dir(filepath.Join(server, to)), 0o700), os.Link(filepath.Join(server, from), filepath.Join(server, to))); err != nil {
			t.Fatal(err)
		}
	}
	sh := func(line string) []string {
		t.Helper()
		cmd := exec.Command("sh", "-c", line)
		cmd.Env = append(os.Environ(), "HOME="+home)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		return strings.Split(strings.TrimSpace(string(out)), "\n")
	}
	if err := os.MkdirAll(server, 0o700); err != nil {
		t.Fatal(err)
	}
	if got := sh(listBackups); !slices.Equal(got, []string{""}) {
		t.Errorf("without a folder it lists %q", got)
	}
	write("archive/run/shared.gz", 400)
	for _, stamp := range []string{"20261102T010000Z", "20261103T010000Z", "20261104T010000Z"} {
		write("backups/"+stamp+".db", 200)
		link("archive/run/shared.gz", "backups/"+stamp+".db.archive/run/shared.gz")
	}
	write("backups/20261102T010000Z.db.archive/run/own.gz", 100)
	write("backups/kept.db", 8)
	write("backups/20261101T010000Z.db/a-directory", 1)
	stamps := backupStamps(sh(listBackups))
	if want := []string{"20261104T010000Z", "20261103T010000Z", "20261102T010000Z"}; !slices.Equal(stamps, want) {
		t.Fatalf("lists %q, want %q", stamps, want)
	}
	// A directory in the file's place is what rm -f refuses, for root too.
	blocked := filepath.Join(server, "backups", "20261103T010000Z.db")
	if err := errors.Join(os.Remove(blocked), os.Mkdir(blocked, 0o700)); err != nil {
		t.Fatal(err)
	}
	p := &pruning{}
	p.read(sh(pruneLine(stamps[1:])), stamps[1:], "")
	if !slices.Equal(p.removed, []string{"20261102T010000Z"}) || len(p.failed) != 1 || !strings.HasPrefix(p.failed[0], "20261103T010000Z.db: rm: ") {
		t.Errorf("removed %q, failed %q", p.removed, p.failed)
	}
	// 200 KiB of database and 100 of the archive's own, not the 400 shared.
	if !p.measured || p.freed < 300 || p.freed > 340 {
		t.Errorf("freed %s KiB, measured %v; want about 300", strconv.FormatUint(p.freed, 10), p.measured)
	}
	entries, err := os.ReadDir(filepath.Join(server, "backups"))
	if err != nil {
		t.Fatal(err)
	}
	var left []string
	for _, e := range entries {
		left = append(left, e.Name())
	}
	if want := "20261101T010000Z.db 20261103T010000Z.db 20261104T010000Z.db 20261104T010000Z.db.archive kept.db"; strings.Join(left, " ") != want {
		t.Errorf("left %q, want %s", left, want)
	}
}
