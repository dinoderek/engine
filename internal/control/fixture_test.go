package control

import (
	"cmp"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// fixtureDB is a new version 6 database holding testdata/records-v6.sql,
// which a version 6 server wrote, with every record kind.
func fixtureDB(t *testing.T) string {
	t.Helper()
	script, err := os.ReadFile("testdata/records-v6.sql")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "control.db")
	rawSQL(t, path, string(script))
	return path
}

// fixtureNow is the clock the version 6 server answered the fixture's reads by.
var fixtureNow = func() time.Time { return time.Date(2026, 11, 7, 9, 0, 0, 0, time.UTC) }

// fixtureReads are the fixture's read requests and the version 6 server's
// answers to them, every update's item snapshot slimmed, every list, none
// of which is of one plan, without its cards, and the inbox without notices.
func fixtureReads(t *testing.T) []fixtureRead {
	t.Helper()
	b, err := os.ReadFile("testdata/records-v6-reads.json")
	if err != nil {
		t.Fatal(err)
	}
	var reads []fixtureRead
	if err = json.Unmarshal(b, &reads); err != nil {
		t.Fatal(err)
	}
	for i := range reads {
		for j, u := range reads[i].Response.Updates {
			if u.Snapshot != nil {
				reads[i].Response.Updates[j].Snapshot = slim(*u.Snapshot)
			}
		}
	}
	for i := range reads {
		expectFixtureNames(&reads[i].Response)
		if reads[i].Request.Op == "list" {
			for j := range reads[i].Response.Items {
				reads[i].Response.Items[j].Body = ""
			}
		}
		if reads[i].Request.Op == "inbox" {
			// The version 6 server's inbox held notices too.
			reads[i].Response.Updates = slices.DeleteFunc(reads[i].Response.Updates, func(u Update) bool { return !u.RequiresReply })
		}
	}
	return reads
}

type fixtureRead struct {
	Request  Request  `json:"request"`
	Response Response `json:"response"`
}

// Serial: it sets PATH.
func TestMigratingTheVersion6FixtureAnswersEveryReadAsBefore(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	reads := fixtureReads(t)
	ops := map[string]bool{}
	s := Service{Store: openAt(t, fixtureDB(t)), Now: fixtureNow}
	for _, r := range reads {
		ops[r.Request.Op] = true
		got, err := s.Execute(op, r.Request)
		if err != nil {
			t.Fatalf("%+v: %v", r.Request, err)
		}
		if r.Request.Op == "updates" && r.Request.ID != "" {
			checkQuestionStatuses(t, r, got)
			got.Questions = nil // statuses came after the recording
		}
		got = withoutActivity(t, got)
		if r.Request.Op == "plan-view" {
			// A version 6 server listed a plan's tasks in map order.
			byID := func(a, b Item) int { return cmp.Compare(a.ID, b.ID) }
			slices.SortFunc(got.Items, byID)
			slices.SortFunc(r.Response.Items, byID)
		}
		if g, w := fingerprint(got), fingerprint(r.Response); g != w {
			a, _ := json.Marshal(got)
			b, _ := json.Marshal(r.Response)
			t.Errorf("%+v after the migration:\n got %s\nwant %s", r.Request, a, b)
		}
	}
	preview := Request{Op: "conversion-preview", ID: "p2"}
	out := call(t, s, op, preview)
	if out.Conversion.Delivery != DeliveryPlan || len(out.Conversion.Blockers) == 0 {
		t.Fatal("legacy plan without gates cannot convert", out.Conversion)
	}
	ops[preview.Op] = true
	// A version 6 server had no recovery incidents: a migrated store has
	// none to show.
	if got := call(t, s, op, Request{Op: "recovery-status"}).Recovery; len(got.Active)+len(got.Recent)+len(got.Budgets) != 0 {
		t.Errorf("the migrated store shows incidents: %+v", got)
	}
	ops["recovery-status"] = true
	// Nor review rounds.
	if got := call(t, s, op, Request{Op: "reviews", ID: "t3"}).Reviews; len(got) != 0 {
		t.Errorf("the migrated store shows review rounds: %+v", got)
	}
	ops["reviews"] = true
	emptyReviewReads(t, s, ops)
	// A task from before timelines reads one from the records it has.
	tl := call(t, s, op, Request{Op: "timeline", ID: "t3"}).Timeline
	if tl == nil || len(tl.Events) == 0 || !slices.IsSortedFunc(tl.Events, func(a, b TimelineEvent) int { return a.At.Compare(b.At) }) {
		t.Errorf("the migrated store's timeline of t3: %+v", tl)
	}
	ops["timeline"] = true
	// Nor an archive of any run.
	if got := call(t, s, op, Request{Op: "archive-list", ID: "t3"}).Archive; len(got) != 0 {
		t.Errorf("the migrated store shows an archive: %+v", got)
	}
	reject(t, s, op, Request{Op: "archive-get", ID: "demo-3-a4", Body: "pane.log"}, 404)
	ops["archive-list"], ops["archive-get"] = true, true
	emptyGateReads(t, s, ops)
	if got := call(t, s, op, Request{Op: "summary"}).Summary; got == nil || len(got.Running)+len(got.Pending) == 0 {
		t.Fatalf("missing migrated plan in summary: %+v", got)
	}
	ops["summary"] = true
	s.BalanceDefaults = func() (BalanceDefaults, error) {
		return BalanceDefaults{Backends: map[string]int{"claude": 1}, Default: "claude"}, nil
	}
	if got := call(t, s, op, Request{Op: "balance-show"}).Balance; got.FixedSource != "hosts.toml" || got.Temporary != nil {
		t.Errorf("the migrated store has a balance override: %+v", got)
	}
	ops["balance-show"] = true
	emptyDecisionReads(t, s, ops)
	noQuietHold(t, s, ops)
	emptyProgressRead(t, s, ops)
	checkStatusRead(t, s, ops)
	checkFleetQueueRead(t, s, ops)
	defaultReportSettings(t, s, ops)
	changeReads(t, s, ops)
	initiativeReads(t, s, ops)
	noAssignments(t, s, ops)
	for _, name := range readOps {
		if !ops[name] && name != "overview" && name != "plan-detail" && name != "timeline-floor" {
			t.Errorf("the fixture has no %s read", name)
		}
	}
	checkAggregates(t, s, reads)
}

// noQuietHold checks that a store from before quiet holds has none, nor any
// helper.
func noQuietHold(t *testing.T, s Service, ops map[string]bool) {
	t.Helper()
	if got := call(t, s, op, Request{Op: OpHostQuietShow, ID: "devbox"}).Host; got.Quiet != nil {
		t.Errorf("the migrated store holds a host quiet: %+v", got.Quiet)
	}
	ops[OpHostQuietShow] = true
	if got := call(t, s, op, Request{Op: OpAssists}).Assists; len(got.Assists) != 0 {
		t.Errorf("the migrated store has helpers: %+v", got)
	}
	ops[OpAssists] = true
}

// initiativeReads checks that a store from before initiatives has none, and
// takes one with a finding and a plan it held.
func initiativeReads(t *testing.T, s Service, ops map[string]bool) {
	t.Helper()
	if got := call(t, s, op, Request{Op: "list", State: KindInitiative}).Items; len(got) != 0 {
		t.Errorf("the migrated store has initiatives: %v", idsOf(got))
	}
	if got := call(t, s, op, Request{Op: OpInitiatives}).Initiatives; len(got) != 0 {
		t.Errorf("the migrated store lists initiatives: %+v", got)
	}
	plan := call(t, s, op, Request{Op: "list", State: "plan"}).Items[0]
	in := newInitiative(t, s, plan.Repo)
	call(t, s, op, Request{Op: OpFinding, ID: in.ID, Body: "It is slow"})
	linked := call(t, s, op, linking(plan.ID, InitiativeLink{ID: in.ID}, fieldInitiative)).Item
	got := call(t, s, op, Request{Op: OpInitiative, ID: in.ID}).Initiative
	if len(got.Plans) != 1 || got.Plans[0].ID != plan.ID || len(got.Findings) != 1 || linked.Version != plan.Version {
		t.Errorf("an initiative in the migrated store: %+v", got)
	}
	if got := call(t, s, op, Request{Op: OpBrief, ID: in.ID}).Initiative.Brief; got.Body != in.Body {
		t.Errorf("its brief: %+v", got)
	}
	if got := call(t, s, op, Request{Op: OpLoad, ID: in.ID}); got.Initiative.Brief == nil || len(got.Files) != 0 {
		t.Errorf("loaded: %+v", got)
	}
	call(t, s, op, Request{Op: OpOutcomes, ID: in.ID})
	call(t, s, op, linking(plan.ID, InitiativeLink{}, fieldInitiative))
	if got := call(t, s, op, Request{Op: OpInitiativeSettings}).InitiativeSettings; got == nil || *got != (InitiativeSettings{}) {
		t.Errorf("the migrated store has initiative settings: %+v", got)
	}
	if len(call(t, s, op, Request{Op: OpFileList, ID: in.ID}).Files) != 0 || len(call(t, s, op, Request{Op: OpFileSuperseded, ID: in.ID}).Supersessions) != 0 || len(call(t, s, op, Request{Op: OpMeasureList, ID: in.ID}).Measurements) != 0 {
		t.Error("the migrated initiative has files, marks or measurements")
	}
	call(t, s, op, putFileRequest(in.ID, "test", []byte("data")))
	drainKnowledge(t, s.Store)
	if got := call(t, s, op, Request{Op: OpSearch, ID: in.ID, Search: &SearchRequest{Query: "data"}}).Search; !got.Complete || len(got.Hits) != 1 {
		t.Errorf("searched the migrated store: %+v", got)
	}
	call(t, s, op, Request{Op: OpFindingGet, ID: in.ID, After: got.Findings[0].ID})
	if got := call(t, s, op, Request{Op: OpFileGet, ID: in.ID, File: &InitiativeFileRequest{Name: "test"}}); got.Blob == nil || got.Blob.Hash != digest([]byte("data")) {
		t.Error("the migrated store lost a file")
	}
	reject(t, s, op, Request{Op: OpPage, ID: in.ID, Version: 1}, 404)
	if got := call(t, s, op, Request{Op: OpPage, ID: in.ID}).Initiative.Page; got.Kept() || got.Text != "" || len(got.Hashes) != 0 {
		t.Errorf("the migrated store has a page: %+v", got)
	}
	for _, name := range []string{OpInitiative, OpBrief, OpLoad, OpOutcomes, OpPage, OpFileList, OpFileSuperseded, OpFileGet, OpMeasureList, OpSearch, OpFindingGet, OpInitiativeSettings, OpInitiatives} {
		ops[name] = true
	}
}

// defaultReportSettings checks that a store without report settings reads
// their defaults, and marks the read checked.
func defaultReportSettings(t *testing.T, s Service, ops map[string]bool) {
	t.Helper()
	if got := call(t, s, op, Request{Op: OpReportSettings}).ReportSettings; *got != defaultSettings {
		t.Errorf("the migrated store has report settings: %+v", got)
	}
	ops[OpReportSettings] = true
}

// changeReads checks that a store from before drops and deletes lists nothing
// deleted, and previews a drop of an item it holds, and marks those reads
// checked.
func changeReads(t *testing.T, s Service, ops map[string]bool) {
	t.Helper()
	if got := call(t, s, op, Request{Op: OpDeleted}).Items; len(got) != 0 {
		t.Errorf("the migrated store lists deleted items: %+v", got)
	}
	if got := call(t, s, op, Request{Op: OpChangePreview, ID: "p2", State: "drop"}).Effects; len(got) == 0 {
		t.Error("a drop of a migrated plan previews nothing")
	}
	ops[OpDeleted], ops[OpChangePreview] = true, true
}

// emptyReviewReads checks that a store without host notes or review records
// reads an empty host log, review metrics and exports, not an error, and
// marks those reads checked.
func emptyReviewReads(t *testing.T, s Service, ops map[string]bool) {
	t.Helper()
	if got := call(t, s, op, Request{Op: "host-log", ID: "devbox"}).Updates; len(got) != 0 {
		t.Errorf("the migrated store has a log of a host: %+v", got)
	}
	ops["host-log"] = true
	if m := call(t, s, op, Request{Op: "review-metrics"}).Metrics; m == nil || m.Tasks != 0 || m.Audits != (AuditCounts{}) {
		t.Errorf("the migrated store's review metrics: %+v", m)
	}
	for _, name := range []string{"review-export", "timeline-export"} {
		if page := call(t, s, op, Request{Op: name}).Export; page == nil || len(page.Reviews)+len(page.Events) != 0 {
			t.Errorf("the migrated store's %s: %+v", name, page)
		}
		ops[name] = true
	}
	ops["review-metrics"] = true
}

// withoutActivity checks that every plan a read returns carries its creation
// and last update, which came after the recording, and drops them.
func withoutActivity(t *testing.T, got Response) Response {
	t.Helper()
	items := append([]Item{}, got.Items...)
	if got.Item != nil {
		items = append(items, *got.Item)
	}
	for _, it := range items {
		if it.Kind == "plan" && (it.Created.IsZero() || it.Updated.IsZero()) {
			t.Errorf("plan %s carries no creation or last update", it.ID)
		}
	}
	for i := range got.Items {
		got.Items[i].Created, got.Items[i].Updated = time.Time{}, time.Time{}
	}
	if got.Item != nil {
		it := *got.Item
		it.Created, it.Updated = time.Time{}, time.Time{}
		got.Item = &it
	}
	return got
}

// checkQuestionStatuses checks the statuses an updates read of one item
// carries against the questions its recorded updates hold.
func checkQuestionStatuses(t *testing.T, r fixtureRead, got Response) {
	t.Helper()
	var asked []int
	for _, u := range r.Response.Updates {
		if u.RequiresReply && u.Item == r.Request.ID {
			asked = append(asked, u.ID)
		}
	}
	var have []int
	for _, q := range got.Questions {
		have = append(have, q.ID)
		resolved := slices.ContainsFunc(r.Response.Updates, func(u Update) bool {
			return u.ReplyTo == q.ID && (u.Kind == "resolved" || u.Kind == KindPaneAnswer)
		})
		if resolved != (q.State == "resolved") {
			t.Errorf("%s question %d is %s, but the recorded updates say resolved is %t", r.Request.ID, q.ID, q.State, resolved)
		}
	}
	if !slices.Equal(asked, have) {
		t.Errorf("%s statuses cover questions %v, want %v", r.Request.ID, have, asked)
	}
}

// checkAggregates compares the reads added after the recording with the
// recorded separate reads they combine.
func checkAggregates(t *testing.T, s Service, reads []fixtureRead) {
	t.Helper()
	recorded := func(op, id string) Response {
		for _, r := range reads {
			if r.Request.Op == op && r.Request.ID == id && r.Request.State == "" && r.Request.After == 0 {
				return r.Response
			}
		}
		t.Fatalf("the fixture has no %s read of %q", op, id)
		return Response{}
	}
	overview, err := s.Execute(op, Request{Op: "overview"})
	if err != nil {
		t.Fatal(err)
	}
	if g, w := fingerprint(overview.Sessions), fingerprint(recorded("session-view", "").Sessions); g != w {
		t.Errorf("overview sessions %s, want the recorded session view %s", g, w)
	}
	if g, w := fingerprint(overview.Updates), fingerprint(recorded("inbox", "").Updates); g != w {
		t.Errorf("overview inbox %s, want the recorded inbox %s", g, w)
	}
	detail, err := s.Execute(op, Request{Op: "plan-detail", ID: "p2"})
	if err != nil {
		t.Fatal(err)
	}
	detail = withoutActivity(t, detail)
	byID := func(a, b Item) int { return cmp.Compare(a.ID, b.ID) }
	want := recorded("plan-view", "p2").Items
	slices.SortFunc(detail.Items, byID)
	slices.SortFunc(want, byID)
	if g, w := fingerprint(detail.Items), fingerprint(want); g != w {
		t.Errorf("plan detail items %s, want the recorded plan view %s", g, w)
	}
}

func TestMigratingTheVersion6FixtureKeepsEveryRecord(t *testing.T) {
	t.Parallel()
	path := fixtureDB(t)
	var rows []struct{ Key, Data string }
	out, err := fixtureSQL(t.Context(), path, "SELECT key, data FROM records ORDER BY key")
	if err == nil {
		err = json.Unmarshal(out, &rows)
	}
	if err != nil {
		t.Fatal(err)
	}
	store := openAt(t, path)
	st, err := store.snapshot()
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[string]int{}
	for _, row := range rows {
		kind, id, _ := strings.Cut(row.Key, "/")
		kinds[kind]++
		want, got := migrated(t, st, kind, id, row.Data)
		if !reflect.DeepEqual(want, got) {
			t.Errorf("%s migrated to %+v, want %+v", row.Key, got, want)
		}
	}
	for _, kind := range []string{"item", "attempt", "update", "queue", "auth", "receipt", "host", "next", "pass", "upgrade"} {
		if kinds[kind] == 0 {
			t.Errorf("the fixture has no %s record", kind)
		}
	}
	if len(st.Items) != kinds["item"] || len(st.Attempts) != kinds["attempt"] || len(st.Updates) != kinds["update"] ||
		len(st.Queue) != kinds["queue"] || len(st.Auth) != kinds["auth"] || len(st.Receipts) != kinds["receipt"] || len(st.Hosts) != kinds["host"] {
		t.Errorf("the migration kept %d items, %d attempts, %d updates, %d queue entries, %d credentials, %d receipts and %d hosts of %v",
			len(st.Items), len(st.Attempts), len(st.Updates), len(st.Queue), len(st.Auth), len(st.Receipts), len(st.Hosts), kinds)
	}
	telegram, offset, err := store.TelegramState()
	if err != nil || len(telegram) != 1 || offset != 12 {
		t.Errorf("Telegram state %+v %d %v", telegram, offset, err)
	}
}

// migrated is a record of kind as the version 6 server wrote it, its update
// snapshot slimmed, beside what the migrated database holds.
func migrated(t *testing.T, st records, kind, id, data string) (any, any) {
	t.Helper()
	switch kind {
	case "item":
		return decoded[Item](t, data), st.Items[id]
	case "attempt":
		return decoded[Attempt](t, data), st.Attempts[id]
	case "update":
		u := decoded[Update](t, data)
		if u.Snapshot != nil {
			u.Snapshot = slim(*u.Snapshot)
		}
		return u, st.Updates[u.ID-1]
	case "queue":
		return decoded[QueueEntry](t, data), st.Queue[id]
	case "auth":
		return decoded[Actor](t, data), st.Auth[id]
	case "receipt":
		return decoded[receipt](t, data), st.Receipts[id]
	case "host":
		return decoded[HostRecord](t, data), st.Hosts[id]
	case "next":
		return decoded[int](t, data), st.Next
	case "pass":
		return decoded[time.Time](t, data), st.PassAt
	case "upgrade":
		return decoded[UpgradeRecord](t, data), st.Upgrade
	}
	t.Fatalf("unknown record kind %s", kind)
	return nil, nil
}

func decoded[T any](t *testing.T, data string) T {
	t.Helper()
	var v T
	if err := json.Unmarshal([]byte(data), &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestTheMigrationSlimsEveryUpdatesSnapshot(t *testing.T) {
	t.Parallel()
	store := openAt(t, fixtureDB(t))
	s := Service{Store: store, Now: fixtureNow}
	call(t, s, op, Request{Op: "say", ID: "t3", Body: "after the migration"})
	snapshots := 0
	for _, u := range mustSnapshot(t, s).Updates {
		if u.Snapshot == nil {
			continue
		}
		snapshots++
		if want := slim(*u.Snapshot); !reflect.DeepEqual(u.Snapshot, want) || u.Snapshot.State == "" || u.Snapshot.Version == 0 {
			t.Errorf("update %d keeps %+v; want only an id, kind, version, title and state", u.ID, *u.Snapshot)
		}
	}
	if snapshots == 0 {
		t.Fatal("no update kept a snapshot")
	}
}

func expectFixtureNames(r *Response) {
	set := func(i *Item) {
		if i != nil && (i.Kind == "plan" || i.Kind == "task") {
			i.Name = "demo-" + i.ID
		}
	}
	set(r.Item)
	for i := range r.Items {
		set(&r.Items[i])
	}
	for _, u := range r.Updates {
		set(u.Snapshot)
	}
	for i := range r.Sessions {
		r.Sessions[i].Name = "demo-" + r.Sessions[i].Item
		if row := r.Sessions[i]; row.Kind == "task" {
			r.Sessions[i].PlanName = "demo-" + row.Plan
		}
	}
}

func emptyDecisionReads(t *testing.T, s Service, ops map[string]bool) {
	t.Helper()
	if got := call(t, s, op, Request{Op: "unattended-show", ID: "t3"}).Effective; got.Mode != "off" {
		t.Fatal(got)
	}
	if got := call(t, s, op, Request{Op: "decisions"}).Decisions; len(got) != 0 {
		t.Fatal(got)
	}
	ops["unattended-show"], ops["decisions"] = true, true
}
