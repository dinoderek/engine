package control

import (
	"context"
	"database/sql"
	"strings"
	"testing"
)

// explaining runs every query on db, first recording its query plan.
type explaining struct {
	t     *testing.T
	db    *sql.DB
	plans []string
}

func (e *explaining) explain(ctx context.Context, query string, args ...any) {
	rows, err := e.db.QueryContext(ctx, "EXPLAIN QUERY PLAN "+query, args...)
	if err != nil {
		e.t.Fatalf("%s: %v", query, err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err = rows.Scan(&id, &parent, &unused, &detail); err != nil {
			e.t.Fatal(err)
		}
		e.plans = append(e.plans, detail)
	}
}

func (e *explaining) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return e.db.ExecContext(ctx, query, args...)
}

func (e *explaining) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	e.explain(ctx, query, args...)
	return e.db.QueryContext(ctx, query, args...)
}

func (e *explaining) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	e.explain(ctx, query, args...)
	return e.db.QueryRowContext(ctx, query, args...)
}

// TestEveryScopedAccessorIsAnIndexedQuery fails when an accessor that
// selects by a key, a state or a reply scans a table, or a correlated
// subquery does, as when a query cannot use the index its rows need.
func TestEveryScopedAccessorIsAnIndexedQuery(t *testing.T) {
	t.Parallel()
	store := openAt(t, fixtureDB(t))
	e := &explaining{t: t, db: store.readers}
	tx := &Tx{ctx: context.Background(), q: e}
	walk := func(seq func(func(Update) bool)) {
		for range seq {
		}
	}
	// uses are the indexes an accessor must search: without one, SQLite may
	// still search, walking the whole table by its key.
	uses := map[string][]string{
		"CoordinatedItems": {"items_coordinating"}, "ItemsOfPlan": {"items_plan"}, "RepoBySlug": {"items_kind"},
		"AttemptsFor": {"attempts_item"}, "UnendedAttempts": {"attempts_state"}, "AttemptsOnHost": {"attempts_host"},
		"DispatchTokens": {"receipts_attempt"}, "QueueOf": {"queue_repo"},
		"Wrote": {"updates_author"}, "NewestBy": {"updates_author"}, "LimitedPairs": {"attempts_limited"}, "HostedTaskAttemptsOf": {"attempts_host"},
		"ActiveAttempts": {"attempts_state"}, "QueuedRepos": {"queue_repo"},
		"UpdatesAfter": {"updates_item"}, "OpenQuestions": {"updates_recipient", "updates_reply"},
		"FinishedAt": {"updates_item"}, "HostLog": {"updates_host"}, "tasksIn": {"items_state"},
		"heldByEngine": {"items_state"}, "failedPlanners": {"items_state"}, "UpdatesAboutNewestFirst": {"updates_item", "updates_task"},
		"QuestionsAbout": {"updates_item", "updates_task"}, "Resolution": {"updates_reply"}, "LatestUpdate": {"updates_item"},
		"TaskStatesOfPlans": {"items_plan"}, "OwnQuestions": {"updates_asked_item", "updates_asked_task", "updates_reply"},
		"LatestMessages": {"updates_item"}, "PlanActivity": {"items_plan", "updates_item"},
		"WaitingPlans": {"items_waiting"}, "droppingItems": {"items_dropping"}, "DropsToClean": {"items_uncleaned"}, "movingTasks": {"items_moving"}, "deletedWith": {"items_plan"}, "SuspendedTasks": {"items_state"}, "UncoordinatedLeft": {"attempts_unreleased", "attempts_item"},
		"OpenIncident": {"incidents_open"}, "OpenIncidents": {"incidents_state"}, "ClosedIncidents": {"incidents_closed"}, "IncidentsUnder": {"incidents_parent"}, "IncidentKeyed": {"incidents_generation"},
		"IncidentActingOn": {"incidents_acting"}, "IncidentActingOnHost": {"incidents_acting_host"}, "OperatorAnsweredAfter": {"updates_reply"}, "OperatorWroteAfter": {"updates_item", "updates_task", "updates_reply"},
		"ReviewKeyed": {"reviews_key"}, "ReviewsOf": {"reviews_key"}, "FindingsOf": {"findings_task"},
		"UpdatesAbout": {"updates_item", "updates_task"}, "GitHubDueBy": {"timeline_due_at"},
	}
	for name, read := range map[string]func(){
		"Item":             func() { tx.Item("t3") },
		"CoordinatedItems": func() { tx.CoordinatedItems() },
		"ItemsOfPlan":      func() { tx.ItemsOfPlan("p2") },
		"ItemsByKindUnder": func() {
			tx.ItemsByKindUnder("task", "p2")
			tx.ItemsByKindUnder("", "r1")
			tx.ItemsByKindUnder("task", "")
		},
		"RepoBySlug":              func() { tx.RepoBySlug("owner/demo") },
		"Attempt":                 func() { tx.Attempt("a4") },
		"SuspendedTasks":          func() { tx.SuspendedTasks() },
		"UncoordinatedLeft":       func() { tx.UncoordinatedLeft() },
		"AttemptsFor":             func() { tx.AttemptsFor("t3") },
		"UnendedAttempts":         func() { tx.UnendedAttempts() },
		"AttemptsOnHost":          func() { tx.AttemptsOnHost("devbox") },
		"HostedTaskAttemptsOf":    func() { tx.HostedTaskAttemptsOf("devbox", "claude") },
		"LimitedPairs":            func() { tx.LimitedPairs() },
		"ActiveAttempts":          func() { tx.ActiveAttempts() },
		"QueuedRepos":             func() { tx.QueuedRepos() },
		"Wrote":                   func() { tx.Wrote("a4") },
		"NewestBy":                func() { tx.NewestBy("a4") },
		"Credential":              func() { tx.Credential("x") },
		"Receipt":                 func() { tx.Receipt("x") },
		"DispatchTokens":          func() { tx.DispatchTokens("a4") },
		"QueueEntry":              func() { tx.QueueEntry("t5") },
		"QueueOf":                 func() { tx.QueueOf("r1") },
		"Update":                  func() { tx.Update(3) },
		"UpdatesAfter":            func() { walk(tx.UpdatesAfter(10, "")); walk(tx.UpdatesAfter(0, "t3")) },
		"OpenQuestions":           func() { walk(tx.OpenQuestions(0, "")); walk(tx.OpenQuestions(0, "t3")) },
		"FinishedAt":              func() { tx.FinishedAt("t3") },
		"HostLog":                 func() { tx.HostLog("devbox", 0); tx.HostLog("devbox", 9) },
		"tasksIn":                 func() { tx.tasksIn("failed") },
		"heldByEngine":            func() { tx.heldByEngine() },
		"failedPlanners":          func() { tx.failedPlanners() },
		"Causes":                  func() { tx.Causes("p2") },
		"UpdatesAboutNewestFirst": func() { walk(tx.UpdatesAboutNewestFirst("t3")) },
		"QuestionsAbout":          func() { walk(tx.QuestionsAbout("t3")) },
		"Resolution":              func() { tx.Resolution(3) },
		"LatestUpdate":            func() { tx.LatestUpdate("t3", "say") },
		"Host":                    func() { tx.Host("devbox") },
		"ItemsByID":               func() { tx.ItemsByID([]string{"t3", "p2"}) },
		"UpdatesByID":             func() { tx.UpdatesByID([]int{3, 4}) },
		"TaskStatesOfPlans":       func() { tx.TaskStatesOfPlans([]string{"p2"}) },
		"OwnQuestions":            func() { tx.OwnQuestions([]string{"t3", "p2"}) },
		"LatestMessages":          func() { tx.LatestMessages([]string{"t3"}, humanKinds) },
		"PlanActivity":            func() { tx.PlanActivity([]string{"p2"}) },
		"WaitingPlans":            func() { tx.WaitingPlans() },
		"movingTasks":             func() { tx.movingTasks() },
		"droppingItems":           func() { tx.droppingItems() },
		"DropsToClean":            func() { tx.DropsToClean(fixtureNow()) },
		"deletedWith":             func() { tx.deletedWith("p2") },
		"deletedItems":            func() { tx.deletedItems() },
		"Incident":                func() { tx.Incident("i9") },
		"OpenIncident":            func() { tx.OpenIncident(IncidentKey{Class: "session", Cause: "idle", Target: "t3", Generation: "a4"}) },
		"OpenIncidents":           func() { tx.OpenIncidents() },
		"ClosedIncidents":         func() { tx.ClosedIncidents(RecentIncidents) },
		"IncidentsUnder":          func() { tx.IncidentsUnder("i9") },
		"IncidentKeyed": func() {
			tx.IncidentKeyed(IncidentKey{Class: "server", Cause: "unanswered", Host: "devbox", Generation: "devbox@1"})
		},
		"IncidentActingOn":      func() { tx.IncidentActingOn("t3") },
		"RecoveryBudget":        func() { tx.RecoveryBudget("session", "t3") },
		"NewestUpdate":          func() { tx.NewestUpdate() },
		"IncidentActingOnHost":  func() { tx.IncidentActingOnHost("devbox") },
		"OperatorAnsweredAfter": func() { tx.OperatorAnsweredAfter([]int{3, 4}, 2) },
		"OperatorWroteAfter":    func() { tx.OperatorWroteAfter("t3", 2) },
		"ReviewKeyed":           func() { tx.ReviewKeyed("t3", "a4", 1, "abc") },
		"Review":                func() { tx.Review("v9") },
		"ReviewsOf":             func() { tx.ReviewsOf("t3") },
		"FindingsOf":            func() { tx.FindingsOf("t3") },
		"UpdatesAbout":          func() { walk(tx.UpdatesAbout("t3")) },
		"TimelineOf":            func() { tx.TimelineOf("t3") },
		"TimelineHas":           func() { tx.TimelineHas("t3", SourceGitHub, githubFetched) },
		"GitHubDueBy":           func() { tx.GitHubDueBy(fixtureNow()) },
		"GitHubDueOf":           func() { tx.GitHubDueOf("t3") },
		"UpgradeRuns":           func() { tx.UpgradeRuns(fixtureNow(), fixtureNow()) },
		"Outages":               func() { tx.Outages(fixtureNow(), fixtureNow()) },
		"SlotsNow":              func() { tx.SlotsNow() },
		"SlotUses":              func() { tx.SlotUses("devbox", fixtureNow(), fixtureNow()) },
	} {
		e.plans = nil
		read()
		if tx.err != nil {
			t.Fatalf("%s: %v", name, tx.err)
		}
		for _, step := range e.plans {
			if strings.HasPrefix(step, "SCAN ") && !scansOnlyWhatIsBounded(step) {
				t.Errorf("%s scans: %v", name, e.plans)
			}
		}
		for _, index := range uses[name] {
			if !strings.Contains(strings.Join(e.plans, " ")+" ", "INDEX "+index+" ") {
				t.Errorf("%s does not search %s: %v", name, index, e.plans)
			}
		}
	}
}

// scansOnlyWhatIsBounded reports whether a scan step walks an index that
// holds only a bounded part of its table: the attempts that hit a usage limit,
// the plans that wait to start, the drops that wait to apply or to be cleaned up after, the deleted items, or the merges in flight; or a list of IDs the caller passed, which a
// batched read unpacks with json_each, and the rows of such a query it reads once.
func scansOnlyWhatIsBounded(step string) bool {
	for _, ok := range []string{"SCAN CONSTANT ROW", "USING INDEX attempts_limited", "USING INDEX items_waiting", "USING INDEX items_dropping", "USING INDEX items_uncleaned", "USING INDEX items_deleted", "USING COVERING INDEX queue_repo", " VIRTUAL TABLE INDEX ", "SCAN (subquery-"} {
		if strings.Contains(step, ok) {
			return true
		}
	}
	return false
}
