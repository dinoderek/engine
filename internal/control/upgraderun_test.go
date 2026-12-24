package control

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// reported is what store keeps of upgrades and outages from from to to.
func reported(t *testing.T, store *Store, from, to time.Time) (runs []UpgradeRun, outages []Outage) {
	t.Helper()
	if err := store.Read(context.Background(), func(tx *Tx) error {
		runs, outages = tx.UpgradeRuns(from, to), tx.Outages(from, to)
		return tx.Err()
	}); err != nil {
		t.Fatal(err)
	}
	return runs, outages
}

func reopenStore(t *testing.T, s Service) *Store {
	t.Helper()
	path := s.Store.path
	if err := s.Store.Close(); err != nil {
		t.Fatal(err)
	}
	return openAt(t, path)
}

func TestEveryUpgradeRunIsKeptWithWhatItChanged(t *testing.T) {
	t.Parallel()
	s, now := retentionClock(t)
	t0 := *now
	mark := func(state string, u *UpgradeRequest) {
		call(t, s, op, Request{Op: "upgrade", State: state, Upgrade: u})
	}
	change := &UpgradeRequest{Before: strings.Repeat("a", 12), Commit: sha('b'), Titles: []string{"Newer", "Older"}, Changes: 2}
	mark(UpgradeStart, change)
	*now = t0.Add(10 * time.Minute)
	mark(UpgradeEnd, change)
	// The next run says nothing of its changes and is never ended; the one
	// after it learns them only at its end.
	*now = t0.Add(20 * time.Minute)
	mark(UpgradeStart, nil)
	*now = t0.Add(30 * time.Minute)
	mark(UpgradeStart, nil)
	*now = t0.Add(40 * time.Minute)
	mark(UpgradeEnd, &UpgradeRequest{Commit: sha('c')})
	mark(UpgradeEnd, change) // ended already

	want := []UpgradeRun{
		{UpgradeRecord: UpgradeRecord{Start: t0, End: t0.Add(10 * time.Minute)}, Before: change.Before, After: sha('b'), Titles: change.Titles, Changes: 2},
		{UpgradeRecord: UpgradeRecord{Start: t0.Add(20 * time.Minute)}},
		{UpgradeRecord: UpgradeRecord{Start: t0.Add(30 * time.Minute), End: t0.Add(40 * time.Minute)}, After: sha('c')},
	}
	store := reopenStore(t, s)
	if got, _ := reported(t, store, t0, *now); !reflect.DeepEqual(got, want) {
		t.Errorf("after a reopen:\n got %+v\nwant %+v", got, want)
	}
	if got, _ := reported(t, store, t0.Add(time.Second), t0.Add(20*time.Minute)); !reflect.DeepEqual(got, want[1:2]) {
		t.Errorf("within a window: %+v", got)
	}
	// Deaths are judged by the newest run alone.
	st, _ := store.snapshot()
	if st.Upgrade != want[2].UpgradeRecord {
		t.Errorf("the newest run %+v, want %+v", st.Upgrade, want[2].UpgradeRecord)
	}
	edit(t, store, func(tx *Tx) {
		if duringUpgrade(tx, Attempt{Started: t0, LiveAt: t0.Add(5 * time.Minute)}, t0.Add(12*time.Minute)) {
			t.Error("a death is judged by an earlier run")
		}
	})
}

// A server that starts keeping runs partway through one, whose start an
// older server marked, keeps it from its end.
func TestARunWithOnlyItsMarkIsKeptAtItsEnd(t *testing.T) {
	t.Parallel()
	s, now := retentionClock(t)
	start := *now
	edit(t, s.Store, func(tx *Tx) { tx.SetUpgrade(UpgradeRecord{Start: start}) })
	*now = start.Add(time.Minute)
	call(t, s, op, Request{Op: "upgrade", State: UpgradeEnd, Upgrade: &UpgradeRequest{Before: sha('a'), Commit: sha('b')}})
	want := []UpgradeRun{{UpgradeRecord: UpgradeRecord{Start: start, End: *now}, Before: sha('a'), After: sha('b')}}
	if got, _ := reported(t, s.Store, start, *now); !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestAnUpgradeMarkRefusesMalformedChanges(t *testing.T) {
	t.Parallel()
	s := service(t)
	for name, u := range map[string]UpgradeRequest{
		"a hold's run":    {Run: "r"},
		"a hold's hosts":  {Hosts: []string{"devbox"}},
		"no commit":       {Before: "none"},
		"a short commit":  {Commit: "abc"},
		"too many titles": {Titles: slices.Repeat([]string{"T"}, UpgradeTitles+1), Changes: UpgradeTitles + 1},
		"uncounted":       {Titles: []string{"T"}},
		"a long title":    {Titles: []string{strings.Repeat("x", upgradeTitleMax+1)}, Changes: 1},
		"two lines":       {Titles: []string{"one\ntwo"}, Changes: 1},
	} {
		t.Run(name, func(t *testing.T) { reject(t, s, op, Request{Op: "upgrade", State: UpgradeStart, Upgrade: &u}, 400) })
	}
	reject(t, s, op, Request{Op: "say", ID: "t1", Body: "x", Upgrade: &UpgradeRequest{}}, 400)
}

func TestEveryOutageIsKeptAndAnUpgradesIsNamed(t *testing.T) {
	t.Parallel()
	s, now := retentionClock(t)
	t0 := *now
	at := func(d time.Duration) time.Time { return t0.Add(d) }
	passAt := func(d time.Duration) {
		t.Helper()
		if _, _, err := s.Store.StartPass(at(d), 5*time.Minute); err != nil {
			t.Fatal(err)
		}
	}
	passAt(0)
	passAt(4 * time.Minute) // no outage
	passAt(time.Hour)
	*now = at(61 * time.Minute)
	call(t, s, op, Request{Op: "upgrade", State: UpgradeStart})
	passAt(70 * time.Minute) // the server is back, the run not yet ended
	*now = at(75 * time.Minute)
	call(t, s, op, Request{Op: "upgrade", State: UpgradeEnd})
	passAt(76 * time.Minute) // overlaps the run's last minutes
	passAt(3 * time.Hour)    // long after it
	want := []Outage{
		{Start: at(4 * time.Minute), End: at(time.Hour)},
		{Start: at(time.Hour), End: at(70 * time.Minute), Upgrade: at(61 * time.Minute)},
		{Start: at(70 * time.Minute), End: at(76 * time.Minute), Upgrade: at(61 * time.Minute)},
		{Start: at(76 * time.Minute), End: at(3 * time.Hour)},
	}
	if _, got := reported(t, reopenStore(t, s), t0, at(4*time.Hour)); !reflect.DeepEqual(got, want) {
		t.Errorf("after a reopen:\n got %+v\nwant %+v", got, want)
	}
}

// A database of this version that has none of the tables gains them on open,
// and its records stay.
func TestAnExistingDatabaseGainsTheReportTables(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, _ := repoPlan(t, s)
	path, now := s.Store.path, s.Now()
	if err := s.Store.Close(); err != nil {
		t.Fatal(err)
	}
	rawSQL(t, path, "DROP TABLE upgrades; DROP TABLE outages; DROP TABLE slot_use;")
	s.Store = openAt(t, path)
	call(t, s, op, Request{Op: "upgrade", State: UpgradeStart})
	if err := s.SawSlots([]SlotUse{{Host: "devbox", Slots: 1}}); err != nil {
		t.Fatal(err)
	}
	if runs, _ := reported(t, s.Store, now, now); len(runs) != 1 || itemOf(t, s, repo.ID).Slug != repo.Slug {
		t.Errorf("runs %+v", runs)
	}
	if got := slotUses(t, s.Store, "devbox", now, now); len(got) != 1 {
		t.Errorf("slots %+v", got)
	}
}

func slotUses(t *testing.T, store *Store, host string, from, to time.Time) (out []SlotUse) {
	t.Helper()
	if err := store.Read(context.Background(), func(tx *Tx) error {
		out = tx.SlotUses(host, from, to)
		return tx.Err()
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestSlotUseIsStoredOnlyWhenItChanges(t *testing.T) {
	t.Parallel()
	s, now := retentionClock(t)
	t0 := *now
	see := func(minute int, uses ...SlotUse) {
		t.Helper()
		*now = t0.Add(time.Duration(minute) * time.Minute)
		if err := s.SawSlots(uses); err != nil {
			t.Fatal(err)
		}
	}
	mac := SlotUse{Host: "mac", Slots: 2, HeavySlots: 1, Busy: 2, HeavyBusy: 1, Limited: []string{"x"}}
	box := SlotUse{Host: "box", Slots: 4, Busy: 1, Idle: &SlotIdle{Code: IdleNothingReady}}
	see(0, mac, box)
	see(1, mac, box)
	box.Idle = &SlotIdle{Code: IdleUsageLimit, Detail: "t3: x on box is at its limit"}
	see(2, mac, box)
	// Unreachable, a host's slots are the last known; then nothing is read.
	see(3, mac, SlotUse{Host: "box", Unreachable: true, Idle: &SlotIdle{Code: IdleUnreachable, Detail: "no route"}})
	see(4, mac, SlotUse{Host: "box", Unreachable: true, Idle: &SlotIdle{Code: IdleUnreachable, Detail: "no route"}})
	see(5)
	see(6)
	see(7, box) // mac left the fleet, which is recorded once
	see(8)
	see(9, box)
	see(10)
	see(11, mac, box) // and is back

	store := reopenStore(t, s)
	show := func(host string, from, to int) string {
		var out []string
		for _, u := range slotUses(t, store, host, t0.Add(time.Duration(from)*time.Minute), t0.Add(time.Duration(to)*time.Minute)) {
			code := ""
			if u.Idle != nil {
				code = u.Idle.Code
			}
			out = append(out, fmt.Sprintf("%d:%d/%d %s unread=%v", int(u.At.Sub(t0).Minutes()), u.Busy, u.Slots, code, u.Unread))
		}
		return strings.Join(out, "; ")
	}
	for _, c := range []struct {
		host     string
		from, to int
		want     string
	}{
		{"mac", 0, 12, "0:2/2  unread=false; 5:0/2 nothing-ready unread=true; 7:0/2 other unread=true; 11:2/2  unread=false"},
		{"box", 0, 7, "0:1/4 nothing-ready unread=false; 2:1/4 usage-limit unread=false; 3:0/4 unreachable unread=false; 5:0/4 nothing-ready unread=true; 7:1/4 usage-limit unread=false"},
		// The record in force when the window opens is part of it.
		{"mac", 2, 4, "0:2/2  unread=false"},
		{"box", 4, 5, "3:0/4 unreachable unread=false; 5:0/4 nothing-ready unread=true"},
		{"lab", 0, 9, ""},
	} {
		if got := show(c.host, c.from, c.to); got != c.want {
			t.Errorf("%s from %d to %d:\n got %s\nwant %s", c.host, c.from, c.to, got, c.want)
		}
	}
}

// A slot record goes once it has been out of force for ninety days: the one
// a host still had then stays, however old it is.
func TestSlotUseExpiresNinetyDaysAfterItsReplacement(t *testing.T) {
	t.Parallel()
	s, now := retentionClock(t)
	t0 := *now
	see := func(at time.Time, busy int) {
		t.Helper()
		*now = at
		if err := s.SawSlots([]SlotUse{{Host: "mac", Slots: 3, Busy: busy}}); err != nil {
			t.Fatal(err)
		}
	}
	busy := func() (out []int) {
		for _, u := range slotUses(t, s.Store, "mac", t0, *now) {
			out = append(out, u.Busy)
		}
		return out
	}
	see(t0, 1)
	see(t0.Add(day), 2)
	see(t0.Add(2*day), 3)
	see(t0.Add(91*day-time.Second), 3)
	if got := busy(); !slices.Equal(got, []int{1, 2, 3}) {
		t.Fatalf("before the first expires: %v", got)
	}
	see(t0.Add(91*day), 3)
	if got := busy(); !slices.Equal(got, []int{2, 3}) {
		t.Fatalf("once it expired: %v", got)
	}
	// Any write op sweeps too, and the last record outlives them all.
	*now = t0.Add(400 * day)
	call(t, s, op, Request{Op: "create", Item: Item{Kind: "repo", Title: "Demo", Slug: "owner/demo", Remote: "git@example.test:owner/demo.git"}})
	if got := busy(); !slices.Equal(got, []int{3}) {
		t.Errorf("long after: %v", got)
	}
}
