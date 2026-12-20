package control

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestMigrationRetiresLocksAndQueuesPendingRequests builds a version 1 and
// a version 2 database, each with a merge lock held by one task, an
// unanswered merge request from another and a plan in a derived state, and
// reopens it.
// Serial: it sets PATH.
func TestMigrationRetiresLocksAndQueuesPendingRequests(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	for _, version := range []int{1, 2} {
		t.Run(fmt.Sprint("from version ", version), func(t *testing.T) { migrateFrom(t, version) })
	}
}

func migrateFrom(t *testing.T, version int) {
	s := service(t)
	repo, plan := repoPlan(t, s)
	holder, a, holding := inReview(t, s, repo, plan)
	plan = *call(t, s, op, Request{Op: "get", ID: plan.ID}).Item
	waiter, b, _ := inReview(t, s, repo, plan)
	idle := newTask(t, s, repo.ID, plan.ID)
	older := call(t, s, b, ready(waiter.ID, good())).Updates[0]
	call(t, s, a, ready(holder.ID, good()))
	// Version 1 had no queue: the requests were bare updates, and a lock row.
	lock, _ := json.Marshal(map[string]any{"repo": repo.ID, "attempt": holding.Attempt.ID, "token": "secret", "acquired": "2026-11-07T09:00:00Z"})
	path := toRecords(t, s, version)
	rawSQL(t, path, "INSERT INTO records VALUES('lock/"+repo.ID+"', '"+string(lock)+"'); DELETE FROM records WHERE key LIKE 'queue/%'; "+
		"UPDATE records SET data=json_set(data,'$.state','executing') WHERE key='item/"+plan.ID+"';")
	store := openAt(t, path)
	st, err := store.snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if st.Items[plan.ID].State != "planned" {
		t.Fatalf("plan state %s", st.Items[plan.ID].State)
	}
	queue := st.tx().QueueOf(repo.ID)
	if len(queue) != 2 || queue[0].Task != waiter.ID || queue[0].Seq != older.ID || queue[1].Task != holder.ID || queue[0].Phase != QueueWaiting {
		t.Fatalf("queue %+v", queue)
	}
	told := map[string]bool{}
	for _, u := range st.Updates {
		if u.Kind == LockRetired && strings.Contains(u.Body, "merge-ready") {
			told[u.Item] = true
		}
	}
	if !told[holder.ID] || !told[waiter.ID] || told[idle.ID] || len(told) != 2 {
		t.Fatalf("lock-retired notices on %v", told)
	}
	out, err := store.sql("SELECT count(*) AS n FROM sqlite_schema WHERE name='records'; PRAGMA user_version;")
	if err != nil || !strings.Contains(string(out), `"n":0`) || !strings.Contains(string(out), fmt.Sprintf(`"user_version":%d`, schemaVersion)) {
		t.Fatalf("after migration: %s %v", out, err)
	}
}

func TestMigrationTellsTheLockHolderEvenWhenIdle(t *testing.T) {
	t.Parallel()
	st := newRecords()
	st.Items["t1"] = Item{ID: "t1", Kind: "task", State: "todo", Attempt: "a2"}
	st.Attempts["a2"] = Attempt{ID: "a2", Item: "t1", State: "ended"}
	tx := st.load(t)
	retire(tx, []legacyLock{{Repo: "r1", Attempt: "a2"}}, time.Date(2026, 11, 7, 9, 0, 0, 0, time.UTC))
	if got := slices.Collect(tx.UpdatesAfter(0, "")); len(got) != 1 || got[0].Item != "t1" || got[0].Kind != LockRetired {
		t.Fatalf("updates %+v", got)
	}
}

func TestMigrationKeepsStartedAttemptsWithoutABranch(t *testing.T) {
	t.Parallel()
	s := service(t)
	_, at := dispatching(t, s)
	launched(t, s, at.ID)
	store := openAt(t, toRecords(t, s, 6))
	st, err := store.snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if got := st.Attempts[at.ID]; got.State != "running" || got.Window == "" || got.Branch != "" {
		t.Errorf("after migration: %+v", got)
	}
}

func TestMigrationQueuesOnlyUnfinishedTasks(t *testing.T) {
	t.Parallel()
	st := newRecords()
	st.Items["t1"] = Item{ID: "t1", Kind: "task", State: "failed", Attempt: "a2"}
	st.Attempts["a2"] = Attempt{ID: "a2", Item: "t1", State: "ended"}
	st.Updates = []Update{{ID: 1, Item: "t1", Author: "a2", Kind: "merge-request", Merge: &MergeRequest{PR: "p", Head: head}}}
	tx := st.load(t)
	retire(tx, nil, time.Date(2026, 11, 7, 9, 0, 0, 0, time.UTC))
	if q := tx.QueueEntries(); len(q) != 0 {
		t.Fatalf("a failed task was queued: %+v", q)
	}
}
