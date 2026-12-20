package control

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The version 6 migration's safety: its backup, its failure, and what it
// refuses.

func TestTheMigrationFirstWritesAPrivateBackupOfTheOldDatabase(t *testing.T) {
	t.Parallel()
	path := fixtureDB(t)
	openAt(t, path)
	backup := path + ".pre-v7"
	info, err := os.Stat(backup)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("backup %v %v; want an owner-only file", info, err)
	}
	if v := userVersion(t, backup); v != 6 {
		t.Fatalf("backup at version %d, want 6", v)
	}
	count := "SELECT count(*) AS n FROM records"
	got, err := fixtureSQL(t.Context(), backup, count)
	want, _ := fixtureSQL(t.Context(), fixtureDB(t), count)
	if err != nil || string(got) != string(want) {
		t.Fatalf("backup records %s, want %s (%v)", got, want, err)
	}
	if v := userVersion(t, path); v != schemaVersion {
		t.Fatalf("database at version %d, want %d", v, schemaVersion)
	}
}

func TestAnExistingBackupStopsTheMigrationAndIsNamed(t *testing.T) {
	t.Parallel()
	path := fixtureDB(t)
	backup := path + ".pre-v7"
	if err := os.WriteFile(backup, []byte("an earlier backup"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(path); err == nil || !strings.Contains(err.Error(), backup) {
		t.Fatalf("open with a backup present: %v; want a refusal naming %s", err, backup)
	}
	if b, _ := os.ReadFile(backup); string(b) != "an earlier backup" {
		t.Fatal("the migration overwrote an existing backup")
	}
	if v := userVersion(t, path); v != 6 {
		t.Fatalf("database at version %d, want it left at 6", v)
	}
}

func TestAFailedMigrationLeavesTheDatabaseAtVersion6(t *testing.T) {
	t.Parallel()
	for name, bad := range map[string]string{
		"an unknown record":            "INSERT INTO records VALUES('unknown/x', '{}')",
		"a record not JSON":            "INSERT INTO records VALUES('item/x', 'invalid')",
		"an item with no kind":         `INSERT INTO records VALUES('item/x', '{"id":"x"}')`,
		"a corrupt next record":        "UPDATE records SET data='[' WHERE key='next'",
		"an item of the wrong shape":   `INSERT INTO records VALUES('item/x', '{"id":"x","kind":"task","depends":"t3"}')`,
		"a receipt of the wrong shape": `INSERT INTO records VALUES('receipt/x', '{"digest":7}')`,
	} {
		t.Run(name, func(t *testing.T) {
			path := fixtureDB(t)
			rawSQL(t, path, bad)
			if _, err := Open(path); err == nil || !strings.Contains(err.Error(), path+backupSuffix+" kept") {
				t.Fatalf("a migration with a bad record: %v; want a failure naming the kept backup", err)
			}
			out, err := fixtureSQL(t.Context(), path, "SELECT count(*) AS n FROM sqlite_schema WHERE name IN ('records', 'items')")
			if err != nil || string(out) != `[{"n":1}]` || userVersion(t, path) != 6 {
				t.Fatalf("after a failed migration: tables %s %v, version %d", out, err, userVersion(t, path))
			}
		})
	}
}

func TestANewerDatabaseIsRefused(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "control.db")
	if err := openAt(t, path).Close(); err != nil {
		t.Fatal(err)
	}
	rawSQL(t, path, fmt.Sprintf("PRAGMA user_version=%d", schemaVersion+1))
	_, err := Open(path)
	if err == nil || !strings.Contains(err.Error(), fmt.Sprintf("schema %d is newer", schemaVersion+1)) {
		t.Fatalf("open of a newer database: %v", err)
	}
}

func TestACurrentDatabaseOpensWithoutReadingARecordsTable(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "control.db")
	s := Service{Store: openAt(t, path), Now: fixtureNow}
	repoPlan(t, s)
	if err := s.Store.Close(); err != nil {
		t.Fatal(err)
	}
	// A records table a current open read would fail on.
	rawSQL(t, path, "CREATE TABLE records (key TEXT PRIMARY KEY, data TEXT NOT NULL); INSERT INTO records VALUES('unknown/x', 'invalid')")
	store := openAt(t, path)
	if got := len(mustSnapshot(t, Service{Store: store}).Items); got != 2 {
		t.Fatalf("%d items after reopening", got)
	}
	if _, err := os.Stat(path + backupSuffix); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a current open wrote a migration backup: %v", err)
	}
}

// columnsOf are, per table, the rows whose columns differ from what their
// record says: a query on such a column would miss or misfile the row.
const columnsOf = `
SELECT 'item ' || id AS row FROM items WHERE id != json_extract(data, '$.id') OR kind != json_extract(data, '$.kind')
 OR repo != COALESCE(json_extract(data, '$.repo'), '') OR plan != COALESCE(json_extract(data, '$.plan'), '')
 OR state != COALESCE(json_extract(data, '$.state'), '') OR coordinating != COALESCE(json_extract(data, '$.coordinating'), 0)
 OR attempt != COALESCE(json_extract(data, '$.attempt'), '') OR slug != COALESCE(json_extract(data, '$.slug'), '')
 OR version != COALESCE(json_extract(data, '$.version'), 0)
UNION ALL SELECT 'deps ' || id FROM items i WHERE (SELECT group_concat(depends) FROM (SELECT depends FROM item_deps WHERE item = i.id ORDER BY depends))
 IS NOT (SELECT group_concat(value) FROM (SELECT value FROM json_each(i.data, '$.depends') ORDER BY value))
UNION ALL SELECT 'requires ' || id FROM items i WHERE (SELECT group_concat(cap) FROM (SELECT cap FROM item_requires WHERE item = i.id ORDER BY cap))
 IS NOT (SELECT group_concat(value) FROM (SELECT value FROM json_each(i.data, '$.requires') ORDER BY value))
UNION ALL SELECT 'attempt ' || id FROM attempts WHERE id != json_extract(data, '$.id') OR item != COALESCE(json_extract(data, '$.item'), '')
 OR state != COALESCE(json_extract(data, '$.state'), '') OR host != COALESCE(json_extract(data, '$.host'), '')
UNION ALL SELECT 'update ' || id FROM updates WHERE id != json_extract(data, '$.id') OR item != COALESCE(json_extract(data, '$.item'), '')
 OR kind != COALESCE(json_extract(data, '$.kind'), '') OR author != COALESCE(json_extract(data, '$.author'), '')
 OR reply_to != COALESCE(json_extract(data, '$.reply_to'), 0) OR recipient != COALESCE(json_extract(data, '$.recipient'), '')
 OR task != COALESCE(json_extract(data, '$.task'), '') OR requires_reply != COALESCE(json_extract(data, '$.requires_reply'), 0)
UNION ALL SELECT 'queue ' || task FROM queue WHERE task != json_extract(data, '$.task') OR repo != json_extract(data, '$.repo')
 OR seq != json_extract(data, '$.seq')
UNION ALL SELECT 'credential ' || hash FROM credentials WHERE attempt != COALESCE(json_extract(data, '$.attempt'), '')
UNION ALL SELECT 'receipt ' || key FROM receipts WHERE attempt != CASE WHEN COALESCE(json_extract(data, '$.response.credential'), '') != ''
 THEN COALESCE(json_extract(data, '$.response.attempt.id'), '') ELSE '' END
`

func TestTheMigrationFilesEveryRowUnderItsRecordsColumns(t *testing.T) {
	t.Parallel()
	store := openAt(t, fixtureDB(t))
	out, err := store.sql(columnsOf)
	if err != nil || string(out) != "null" {
		t.Fatalf("rows whose columns differ from their records: %s %v", out, err)
	}
	// The same rows through the accessors that select by those columns.
	st := mustSnapshot(t, Service{Store: store})
	tx := st.tx()
	var coordinating, unended, onHost []string
	var tokens int
	for _, item := range st.Items {
		if item.Coordinating {
			coordinating = append(coordinating, item.ID)
		}
	}
	for _, at := range st.Attempts {
		if at.State != "ended" {
			unended = append(unended, at.ID)
		}
		if at.Host == "devbox" {
			onHost = append(onHost, at.ID)
		}
	}
	for _, r := range st.Receipts {
		if r.Response.Credential != "" && r.Response.Attempt != nil {
			tokens++
		}
	}
	got := 0
	for id := range st.Attempts {
		got += len(tx.DispatchTokens(id))
	}
	byNumber := func(ids []string) []string {
		slices.SortFunc(ids, func(a, b string) int { return Number(a) - Number(b) })
		return ids
	}
	repo, ok := tx.RepoBySlug("owner/demo")
	switch {
	case !slices.Equal(itemIDs(tx.CoordinatedItems()), byNumber(coordinating)) || len(coordinating) == 0:
		t.Errorf("coordinated %v, want %v", itemIDs(tx.CoordinatedItems()), coordinating)
	case !slices.Equal(attemptIDs(tx.UnendedAttempts()), byNumber(unended)) || len(unended) == 0:
		t.Errorf("unended %v, want %v", attemptIDs(tx.UnendedAttempts()), unended)
	case !slices.Equal(attemptIDs(tx.AttemptsOnHost("devbox")), byNumber(onHost)) || len(onHost) == 0:
		t.Errorf("on devbox %v, want %v", attemptIDs(tx.AttemptsOnHost("devbox")), onHost)
	case got != tokens || tokens == 0:
		t.Errorf("%d dispatch tokens, want %d", got, tokens)
	case !ok || repo.ID != "r1":
		t.Errorf("repository by slug %+v %v", repo, ok)
	case len(tx.QueueOf("r1")) != len(st.Queue) || len(st.Queue) == 0:
		t.Errorf("queue %+v, want %d entries", tx.QueueOf("r1"), len(st.Queue))
	}
}
