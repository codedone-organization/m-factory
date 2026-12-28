package tickets

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

// forgetSchemaVersion makes a database look like one from before the unified
// migration history, which recorded no version on SQLite.
const forgetSchemaVersion = `DELETE FROM schema_migrations`

// legacyRows are rows a release before the unified history could leave
// behind, each one for a data fix the baseline makes on both dialects.
var legacyRows = []string{
	// A job left waiting for an answer, a state that no longer exists.
	`INSERT INTO tickets(id,source,repo,issue_number,title,state,agent,created_by,created_at,updated_at,origin,seq)
  VALUES('t_needs','gitea','owner/repo',5,'Needs you','needs_you','default','alice','2026-11-01T00:00:00Z','2026-11-01T00:00:00Z','gitea',1)`,
	// Two working jobs for one schedule, from before the index that forbids
	// it: the older one is cancelled.
	`DROP INDEX IF EXISTS one_active_ticket_per_schedule`,
	`INSERT INTO tickets(id,source,repo,title,state,agent,created_by,created_at,updated_at,origin,seq)
  VALUES('t_sched_old','schedule:nightly','owner/repo','Nightly','working','default','alice','2026-11-01T00:00:00Z','2026-11-01T00:00:00Z','schedule',2)`,
	`INSERT INTO tickets(id,source,repo,title,state,agent,created_by,created_at,updated_at,origin,seq)
  VALUES('t_sched_new','schedule:nightly','owner/repo','Nightly','working','default','alice','2026-11-02T00:00:00Z','2026-11-02T00:00:00Z','schedule',3)`,
	`INSERT INTO runs(id,ticket_id,kind,harness,status,seq) VALUES('run_sched_old','t_sched_old','agent','steps','queued',1)`,
	// A queued reviewer run, a kind of run that no longer exists.
	`INSERT INTO runs(id,ticket_id,kind,harness,status,seq) VALUES('run_reviewer','t_needs','reviewer','claude','queued',2)`,
	// A job from before origins were recorded.
	`INSERT INTO tickets(id,source,repo,title,state,agent,created_by,created_at,updated_at,origin,seq)
  VALUES('t_no_origin','api','owner/repo','Old','done','default','alice','2026-11-01T00:00:00Z','2026-11-01T00:00:00Z','',4)`,
	`INSERT INTO ticket_entries(ticket_id,kind,author,body,source_key,created_at)
  VALUES('t_no_origin','request','alice','Do it','api:old','2026-11-01T00:00:00Z')`,
}

func assertLegacyRowsFixed(t *testing.T, store *Store) {
	t.Helper()
	for id, want := range map[string]State{"t_needs": StateFailed, "t_sched_old": StateCancelled, "t_sched_new": StateWorking} {
		if got := reload(t, store, id); got.State != want {
			t.Errorf("%s state = %s, want %s", id, got.State, want)
		}
	}
	for _, id := range []string{"run_sched_old", "run_reviewer"} {
		if run, err := store.Run(t.Context(), id); err != nil || run.Status != RunCancelled {
			t.Errorf("%s = %+v, %v; want cancelled", id, run, err)
		}
	}
	if got := reload(t, store, "t_no_origin"); got.Origin != OriginAPI {
		t.Errorf("t_no_origin origin = %q, want %q", got.Origin, OriginAPI)
	}
}

func execStatements(t *testing.T, db *sql.DB, statements ...string) {
	t.Helper()
	for _, statement := range statements {
		if _, err := db.Exec(statement); err != nil {
			t.Fatalf("%s: %v", firstLine(statement), err)
		}
	}
}

// legacySQLite writes a database as the last release before the unified
// history left it, with extra statements run after the fixture.
func legacySQLite(t *testing.T, extra ...string) string {
	t.Helper()
	fixture, err := os.ReadFile(filepath.Join("testdata", "legacy_sqlite.sql"))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "legacy.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	execStatements(t, db, string(fixture))
	execStatements(t, db, extra...)
	return path
}

// legacyPostgresStatements reads the old PostgreSQL migrations up to version.
func legacyPostgresStatements(t *testing.T, version int) []string {
	t.Helper()
	fixture, err := os.ReadFile(filepath.Join("testdata", "legacy_postgres.sql"))
	if err != nil {
		t.Fatal(err)
	}
	var statements []string
	current := 0
	var statement strings.Builder
	for line := range strings.Lines(string(fixture)) {
		if rest, ok := strings.CutPrefix(line, "-- version: "); ok {
			if current, err = strconv.Atoi(strings.TrimSpace(rest)); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if strings.HasPrefix(line, "--") || current > version {
			continue
		}
		statement.WriteString(line)
		if strings.HasSuffix(strings.TrimSpace(line), ";") {
			statements = append(statements, strings.TrimSuffix(strings.TrimSpace(statement.String()), ";"))
			statement.Reset()
		}
	}
	return statements
}

// legacyPostgres builds a schema as a release before the unified history
// left it at version, with extra statements run after, and returns its DSN.
func legacyPostgres(t *testing.T, pgURL string, version int, extra ...string) string {
	t.Helper()
	dsn := postgresTestSchema(t, pgURL)
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	cfg.DefaultQueryExecMode = pgx.QueryExecModeExec
	db := stdlib.OpenDB(*cfg)
	defer db.Close()
	db.SetMaxOpenConns(1)
	execStatements(t, db, `CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, applied_at TEXT NOT NULL)`)
	execStatements(t, db, legacyPostgresStatements(t, version)...)
	for v := 1; v <= version; v++ {
		execStatements(t, db, fmt.Sprintf(`INSERT INTO schema_migrations(version, applied_at) VALUES(%d, '2026-11-01T00:00:00Z')`, v))
	}
	execStatements(t, db, extra...)
	return dsn
}

func postgresURL(t *testing.T) string {
	t.Helper()
	pgURL := strings.TrimSpace(os.Getenv("TEST_POSTGRES_URL"))
	if pgURL == "" {
		t.Skip("TEST_POSTGRES_URL not set")
	}
	return pgURL
}

var spaces = regexp.MustCompile(`\s+`)

// schemaOf describes every table column and index of the store's schema, in
// a form two databases of one dialect can be compared by.
func schemaOf(t *testing.T, store *Store) []string {
	t.Helper()
	query := `SELECT m.name || '.' || c.name || ' ' || c.type || ' notnull=' || c."notnull" || ' default=' || COALESCE(c.dflt_value, 'NULL') || ' pk=' || c.pk
  FROM sqlite_master m, pragma_table_info(m.name) c WHERE m.type='table'
  UNION ALL SELECT 'index ' || name || ' ' || COALESCE(sql, '') FROM sqlite_master WHERE type='index'`
	if store.dialect == dialectPostgres {
		query = `SELECT table_name || '.' || column_name || ' ' || data_type || ' nullable=' || is_nullable || ' default=' || COALESCE(column_default, 'NULL')
  FROM information_schema.columns WHERE table_schema = current_schema()
  UNION ALL SELECT 'index ' || indexname || ' ' || replace(indexdef, schemaname || '.', '') FROM pg_indexes WHERE schemaname = current_schema()`
	}
	rows, err := store.db.QueryContext(t.Context(), query)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var schema []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatal(err)
		}
		schema = append(schema, spaces.ReplaceAllString(line, " "))
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	slices.Sort(schema)
	return schema
}

func assertSameSchema(t *testing.T, got, want []string) {
	t.Helper()
	if slices.Equal(got, want) {
		return
	}
	for _, line := range want {
		if !slices.Contains(got, line) {
			t.Errorf("upgraded schema lacks: %s", line)
		}
	}
	for _, line := range got {
		if !slices.Contains(want, line) {
			t.Errorf("upgraded schema has extra: %s", line)
		}
	}
}

func schemaVersions(t *testing.T, store *Store) []int {
	t.Helper()
	rows, err := store.db.QueryContext(t.Context(), `SELECT version FROM schema_migrations ORDER BY version`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var versions []int
	for rows.Next() {
		var version int
		if err := rows.Scan(&version); err != nil {
			t.Fatal(err)
		}
		versions = append(versions, version)
	}
	return versions
}

func TestASQLiteDatabaseFromBeforeVersionedMigrationsUpgradesToTheFreshSchema(t *testing.T) {
	store, err := Open(legacySQLite(t, legacyRows...))
	if err != nil {
		t.Fatalf("open legacy database: %v", err)
	}
	defer store.Close()
	assertLegacyRowsFixed(t, store)
	if got := schemaVersions(t, store); !slices.Equal(got, []int{latestSchemaVersion()}) {
		t.Fatalf("schema versions = %v", got)
	}
	fresh, err := Open(filepath.Join(t.TempDir(), "fresh.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer fresh.Close()
	assertSameSchema(t, schemaOf(t, store), schemaOf(t, fresh))
}

func TestAPostgresDatabaseFromBeforeVersionedMigrationsUpgradesToTheFreshSchema(t *testing.T) {
	pgURL := postgresURL(t)
	fresh := openPostgresTestStore(t, pgURL)
	want := schemaOf(t, fresh)
	// 19 is the last old version, 18 the last one that shipped, and 13 is
	// from when people signed in with GitHub.
	for _, version := range []int{19, 18, 13} {
		t.Run(fmt.Sprintf("v%d", version), func(t *testing.T) {
			store, err := Open(legacyPostgres(t, pgURL, version, legacyRows...))
			if err != nil {
				t.Fatalf("open legacy database: %v", err)
			}
			defer store.Close()
			assertLegacyRowsFixed(t, store)
			versions := schemaVersions(t, store)
			if len(versions) != version+1 || versions[version] != latestSchemaVersion() {
				t.Fatalf("schema versions = %v", versions)
			}
			assertSameSchema(t, schemaOf(t, store), want)
		})
	}
}

// A PostgreSQL database from when people signed in with GitHub opens with no
// people and the admin bootstrap open, as SQLite does.
func TestAPostgresDatabaseWithGitHubSignInsStartsSignInAgain(t *testing.T) {
	pgURL := postgresURL(t)
	dsn := legacyPostgres(t, pgURL, 13,
		`INSERT INTO users (id, role, github_id, github_login, created_at, updated_at) VALUES ('u1', 'admin', '12345', 'alice', '2026-11-01T00:00:00Z', '2026-11-01T00:00:00Z')`,
		`UPDATE auth_state SET bootstrapped_at = '2026-11-01T00:00:00Z'`,
	)
	store, err := Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	var users int
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&users); err != nil || users != 0 {
		t.Fatalf("users = %d, %v; want none", users, err)
	}
	var bootstrapped sql.NullString
	if err := store.db.QueryRow(`SELECT bootstrapped_at FROM auth_state WHERE id = 1`).Scan(&bootstrapped); err != nil || bootstrapped.Valid {
		t.Fatalf("bootstrapped_at = %v, %v; want the bootstrap open again", bootstrapped, err)
	}
}

// The baseline runs in one transaction: when it fails, the database is left
// as it was, GitHub sign-ins included, and opens once the problem is fixed.
func TestAFailedUpgradeLeavesTheDatabaseAsItWas(t *testing.T) {
	// Two jobs of one schedule waiting at a gate, from before the index that
	// forbids it, make the baseline fail on its last step: unlike working
	// duplicates, no data fix resolves them.
	conflict := []string{
		`DROP INDEX IF EXISTS one_active_ticket_per_schedule`,
		`INSERT INTO tickets(id,source,repo,title,state,agent,created_by,created_at,updated_at,origin,seq)
  VALUES('t_wait_1','schedule:weekly','owner/repo','Nightly','waiting','default','alice','2026-11-01T00:00:00Z','2026-11-01T00:00:00Z','schedule',10)`,
		`INSERT INTO tickets(id,source,repo,title,state,agent,created_by,created_at,updated_at,origin,seq)
  VALUES('t_wait_2','schedule:weekly','owner/repo','Nightly','waiting','default','alice','2026-11-01T00:00:00Z','2026-11-01T00:00:00Z','schedule',11)`,
	}
	check := func(t *testing.T, open func() (*Store, error), raw func() *sql.DB, wantVersions int) {
		t.Helper()
		if store, err := open(); err == nil {
			store.Close()
			t.Fatal("Open succeeded on a database whose upgrade must fail")
		}
		db := raw()
		defer db.Close()
		var users, githubIDs, versions int
		var state string
		if err := db.QueryRow(`SELECT COUNT(*) FROM users WHERE github_id = '12345'`).Scan(&githubIDs); err != nil || githubIDs != 1 {
			t.Fatalf("GitHub users = %d, %v; want the one from before", githubIDs, err)
		}
		if err := db.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&users); err != nil || users != 1 {
			t.Fatalf("users = %d, %v", users, err)
		}
		if err := db.QueryRow(`SELECT state FROM tickets WHERE id = 't_needs'`).Scan(&state); err != nil || state != "needs_you" {
			t.Fatalf("t_needs state = %q, %v; want it untouched", state, err)
		}
		if err := db.QueryRow(`SELECT COUNT(*) FROM schema_migrations`).Scan(&versions); err != nil || versions != wantVersions {
			t.Fatalf("schema versions = %d, %v; want %d", versions, err, wantVersions)
		}
		if _, err := db.Exec(`UPDATE tickets SET state = 'cancelled' WHERE id = 't_wait_1'`); err != nil {
			t.Fatal(err)
		}
		store, err := open()
		if err != nil {
			t.Fatalf("Open after the fix: %v", err)
		}
		defer store.Close()
		assertLegacyRowsFixed(t, store)
	}

	t.Run("sqlite", func(t *testing.T) {
		githubUsers := []string{
			`DROP TABLE oauth_transactions`, `DROP TABLE sessions`, `DROP TABLE invites`, `DROP TABLE users`,
			`CREATE TABLE users (id TEXT PRIMARY KEY, role TEXT NOT NULL, github_id TEXT UNIQUE, github_login TEXT NOT NULL DEFAULT '', email TEXT NOT NULL DEFAULT '', name TEXT NOT NULL DEFAULT '', avatar_url TEXT NOT NULL DEFAULT '', invited_by TEXT NOT NULL DEFAULT '', disabled_at TEXT, created_at TEXT NOT NULL, updated_at TEXT NOT NULL)`,
			`INSERT INTO users (id, role, github_id, github_login, created_at, updated_at) VALUES ('u1', 'admin', '12345', 'alice', '2026-11-01T00:00:00Z', '2026-11-01T00:00:00Z')`,
		}
		path := legacySQLite(t, slices.Concat(githubUsers, legacyRows, conflict)...)
		check(t, func() (*Store, error) { return Open(path) }, func() *sql.DB {
			db, err := sql.Open("sqlite", path)
			if err != nil {
				t.Fatal(err)
			}
			return db
		}, 0)
	})
	t.Run("postgres", func(t *testing.T) {
		pgURL := postgresURL(t)
		githubUser := `INSERT INTO users (id, role, github_id, github_login, created_at, updated_at) VALUES ('u1', 'admin', '12345', 'alice', '2026-11-01T00:00:00Z', '2026-11-01T00:00:00Z')`
		dsn := legacyPostgres(t, pgURL, 13, slices.Concat([]string{githubUser}, legacyRows, conflict)...)
		check(t, func() (*Store, error) { return Open(dsn) }, func() *sql.DB {
			cfg, err := pgx.ParseConfig(dsn)
			if err != nil {
				t.Fatal(err)
			}
			cfg.DefaultQueryExecMode = pgx.QueryExecModeExec
			return stdlib.OpenDB(*cfg)
		}, 13)
	})
}

// reopenable opens a store on the configured backend and returns a way to
// open the same database again.
func reopenable(t *testing.T) (*Store, func() (*Store, error)) {
	t.Helper()
	if pgURL := strings.TrimSpace(os.Getenv("TEST_POSTGRES_URL")); pgURL != "" {
		store, dsn := openPostgresTestStoreWithDSN(t, pgURL)
		return store, func() (*Store, error) { return Open(dsn) }
	}
	path := filepath.Join(t.TempDir(), "tickets.db")
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store, func() (*Store, error) { return Open(path) }
}

// Opening a database at the latest version runs nothing again: indexes are
// not rebuilt and no version is recorded twice.
func TestMigrationsRunOnce(t *testing.T) {
	store, reopen := reopenable(t)
	var appliedAt string
	if err := store.db.QueryRow(`SELECT applied_at FROM schema_migrations WHERE version = ` + strconv.Itoa(latestSchemaVersion())).Scan(&appliedAt); err != nil {
		t.Fatal(err)
	}
	before := schemaOf(t, store)
	again, err := reopen()
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	var count int
	var appliedAgain string
	if err := again.db.QueryRow(`SELECT COUNT(*), MAX(applied_at) FROM schema_migrations`).Scan(&count, &appliedAgain); err != nil || count != len(migrations) || appliedAgain != appliedAt {
		t.Fatalf("schema_migrations = %d rows, last applied %q, %v; want %d, %q", count, appliedAgain, err, len(migrations), appliedAt)
	}
	assertSameSchema(t, schemaOf(t, again), before)
}

// An older build refuses a database a newer one migrated, and says what to do.
func TestOpenRefusesASchemaNewerThanTheBuild(t *testing.T) {
	store, reopen := reopenable(t)
	newer := latestSchemaVersion() + 1
	if _, err := store.q().ExecContext(t.Context(), `INSERT INTO schema_migrations(version, applied_at) VALUES(?, ?)`, newer, stamp(store.now())); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := reopen()
	if err == nil {
		reopened.Close()
		t.Fatal("Open accepted a schema newer than the build")
	}
	var tooNew *SchemaTooNewError
	want := fmt.Sprintf("database schema version %d is newer than this m-factory build (max %d); upgrade the binary or restore the pre-upgrade backup", newer, latestSchemaVersion())
	if !errors.As(err, &tooNew) || tooNew.Version != newer || !strings.Contains(err.Error(), want) {
		t.Fatalf("Open error = %v, want %q", err, want)
	}
}

// Both dialects have the same tables, columns and indexes.
func TestSQLiteAndPostgresSchemasHaveTheSameShape(t *testing.T) {
	pgURL := postgresURL(t)
	sqlite, err := Open(filepath.Join(t.TempDir(), "tickets.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer sqlite.Close()
	postgres := openPostgresTestStore(t, pgURL)
	shape := func(store *Store) []string {
		var names []string
		for _, line := range schemaOf(t, store) {
			name, _, _ := strings.Cut(line, " ")
			if name == "index" {
				fields := strings.Fields(line)
				name = "index " + fields[1]
			}
			// Each dialect names the indexes behind primary keys and
			// UNIQUE columns its own way, and SQLite keeps a table of its own.
			if strings.HasPrefix(name, "sqlite_") || strings.HasPrefix(name, "index sqlite_autoindex") ||
				(strings.HasPrefix(name, "index ") && (strings.HasSuffix(name, "_pkey") || strings.HasSuffix(name, "_key"))) {
				continue
			}
			names = append(names, name)
		}
		return names
	}
	assertSameSchema(t, shape(postgres), shape(sqlite))
}
