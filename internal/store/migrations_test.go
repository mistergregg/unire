package store

import (
	"crypto/sha256"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func migrationSum(m string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(m)))[:16] }

// Databases record how many migrations they ran, so an entry that is edited,
// removed or inserted in the middle makes every later one run against the wrong
// schema (a table that already exists, a column that never gets added). New
// migrations go at the end; then add their lines to testdata/migrations.sum.
func TestMigrationsOnlyGrowAtTheEnd(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("testdata", "migrations.sum"))
	if err != nil {
		t.Fatal(err)
	}
	var want []string
	for _, l := range strings.Split(string(b), "\n") {
		if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "#") {
			want = append(want, strings.Fields(l)[1])
		}
	}
	if len(migrations) < len(want) {
		t.Fatalf("there are %d migrations, but databases may already have run %d: never remove one", len(migrations), len(want))
	}
	for i, sum := range want {
		if got := migrationSum(migrations[i]); got != sum {
			t.Errorf("migration %d changed (sum %s, was %s): never edit or insert before an existing migration, add a new one at the end", i+1, got, sum)
		}
	}
	for i := len(want); i < len(migrations); i++ {
		t.Errorf("migration %d is new: add this line to testdata/migrations.sum:\n%d %s", i+1, i+1, migrationSum(migrations[i]))
	}
}

// openWith makes a database that ran these migrations as versions 1, 2, ... and
// then opens it with this build.
func openWith(t *testing.T, ran []string) *Store {
	t.Helper()
	dir := t.TempDir()
	db, err := sql.Open("sqlite", filepath.Join(dir, DBFileName))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, applied_at INTEGER NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	for i, m := range ran {
		if _, err := db.Exec(m); err != nil {
			t.Fatalf("migration %d: %v", i+1, err)
		}
		db.Exec(`INSERT INTO schema_migrations VALUES (?, 0)`, i+1)
	}
	db.Close()
	st, err := Open(dir)
	if err != nil {
		t.Fatalf("the database must open: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	if _, err := st.DB().Exec(`SELECT merged_at FROM pull_requests`); err != nil {
		t.Errorf("merged_at is there: %v", err)
	}
	if _, err := st.DB().Exec(`SELECT agent_id FROM agent_models`); err != nil {
		t.Errorf("agent_models is there: %v", err)
	}
	var v int
	st.DB().QueryRow(`SELECT MAX(version) FROM schema_migrations`).Scan(&v)
	if v != len(migrations) {
		t.Errorf("version = %d, want %d", v, len(migrations))
	}
	return st
}

// A database from before merged_at (version 15) gets it as migration 16.
func TestADatabaseFromBeforeTheLastMigrationUpgrades(t *testing.T) {
	openWith(t, migrations[:15])
}

// A build inserted merged_at in the middle of the list (after described_at, as
// migration 12). A database it created has every table and column, recorded as 16
// migrations in that other order, so it opens with nothing left to run.
func TestADatabaseFromTheBuildWithReorderedMigrationsStillOpens(t *testing.T) {
	merged := migrations[15]
	var reordered []string
	for _, m := range migrations[:15] {
		reordered = append(reordered, m)
		if strings.Contains(m, "described_at") {
			reordered = append(reordered, merged)
		}
	}
	if len(reordered) != 16 {
		t.Fatalf("reordered has %d migrations", len(reordered))
	}
	openWith(t, reordered)
}

// A database from main before automations (version 16, merged_at last) gets the
// automations tables and their time zone column as 17 and 18.
func TestADatabaseFromBeforeAutomationsUpgrades(t *testing.T) {
	st := openWith(t, migrations[:16])
	if _, err := st.DB().Exec(`SELECT time_zone, next_run FROM automations`); err != nil {
		t.Errorf("automations is there with its time zone: %v", err)
	}
	if _, err := st.DB().Exec(`SELECT note FROM automation_runs`); err != nil {
		t.Errorf("automation_runs is there: %v", err)
	}
}
