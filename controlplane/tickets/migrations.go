package tickets

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// One schema history serves SQLite and PostgreSQL. Each migration runs in its
// own transaction and is recorded in schema_migrations with its version, on
// both dialects. On PostgreSQL every migration transaction holds an advisory
// lock, so control planes starting together migrate once; on SQLite the
// transaction begins IMMEDIATE, which takes the database's write lock first.
//
// Versions 1 to 19 were the PostgreSQL-only history of releases before this
// one; SQLite recorded none. The unified history starts at baselineVersion,
// above them, so a database from either old history simply has the baseline
// still to run, and the baseline brings it to the same layout a fresh
// database gets.
//
// To change the schema, append a migration with the next version. Give it
// statements when both dialects take the same SQL, sqlite and postgres when
// they differ, or apply for anything SQL alone cannot say. Never edit a
// migration that has shipped.

const baselineVersion = 20

type migration struct {
	version int
	// statements run on both dialects, then the dialect's own, then apply.
	statements []string
	sqlite     []string
	postgres   []string
	apply      func(ctx context.Context, q querier, d dbDialect) error
}

var migrations = []migration{
	{version: baselineVersion, apply: applyBaseline},
}

// latestSchemaVersion is the newest schema this build knows.
func latestSchemaVersion() int { return migrations[len(migrations)-1].version }

// SchemaTooNewError means the database was migrated by a newer M-Factory. An
// older build could misread or damage it, so it refuses to start.
type SchemaTooNewError struct {
	Version, Latest int
}

func (e *SchemaTooNewError) Error() string {
	return fmt.Sprintf("database schema version %d is newer than this m-factory build (max %d); upgrade the binary or restore the pre-upgrade backup", e.Version, e.Latest)
}

const (
	migrationTimeout = 2 * time.Minute
	// migrationLockID is the PostgreSQL advisory lock migrations hold.
	migrationLockID = int64(73310202601)
)

// migrate brings the database to the latest schema version, or returns a
// SchemaTooNewError when it is already past it.
func migrate(db *sql.DB, d dbDialect) error {
	ctx, cancel := context.WithTimeout(context.Background(), migrationTimeout)
	defer cancel()
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()

	var current int
	if err := inMigrationTx(ctx, conn, d, func(q querier) error {
		if _, err := q.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (version INTEGER PRIMARY KEY, applied_at TEXT NOT NULL)`); err != nil {
			return fmt.Errorf("ensure schema_migrations table: %w", err)
		}
		if err := q.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&current); err != nil {
			return fmt.Errorf("read schema version: %w", err)
		}
		return nil
	}); err != nil {
		return err
	}
	if latest := latestSchemaVersion(); current > latest {
		return &SchemaTooNewError{Version: current, Latest: latest}
	}
	for _, m := range migrations {
		if m.version <= current {
			continue
		}
		if err := inMigrationTx(ctx, conn, d, func(q querier) error {
			// Another control plane may have run it while this one waited
			// for the lock.
			var done int
			if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM schema_migrations WHERE version=?`, m.version).Scan(&done); err != nil || done > 0 {
				return err
			}
			if err := m.run(ctx, q, d); err != nil {
				return err
			}
			_, err := q.ExecContext(ctx, `INSERT INTO schema_migrations(version, applied_at) VALUES(?, ?)`, m.version, stamp(time.Now()))
			return err
		}); err != nil {
			return fmt.Errorf("migration v%d: %w", m.version, err)
		}
	}
	return nil
}

func (m migration) run(ctx context.Context, q querier, d dbDialect) error {
	own := m.sqlite
	if d == dialectPostgres {
		own = m.postgres
	}
	for _, statements := range [][]string{m.statements, own} {
		if err := execAll(ctx, q, statements); err != nil {
			return err
		}
	}
	if m.apply != nil {
		return m.apply(ctx, q, d)
	}
	return nil
}

func execAll(ctx context.Context, q querier, statements []string) error {
	for _, statement := range statements {
		if _, err := q.ExecContext(ctx, statement); err != nil {
			return fmt.Errorf("%s: %w", firstLine(statement), err)
		}
	}
	return nil
}

func firstLine(statement string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(statement), "\n")
	return line
}

// inMigrationTx runs work in one transaction on conn that holds the
// migration lock: PostgreSQL's advisory lock, or SQLite's write lock.
func inMigrationTx(ctx context.Context, conn *sql.Conn, d dbDialect, work func(querier) error) error {
	if d == dialectPostgres {
		tx, err := conn.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock($1)`, migrationLockID); err != nil {
			return fmt.Errorf("acquire migration advisory lock: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `SET LOCAL lock_timeout = '5s'`); err != nil {
			return fmt.Errorf("set migration lock_timeout: %w", err)
		}
		if err := work(txQuerier{tx: tx, dialect: d}); err != nil {
			return err
		}
		return tx.Commit()
	}
	// database/sql cannot begin an IMMEDIATE transaction, so this one is
	// spelled out on the connection.
	if _, err := conn.ExecContext(ctx, `BEGIN IMMEDIATE`); err != nil {
		return err
	}
	if err := work(connQuerier{conn: conn, dialect: d}); err != nil {
		_, rollbackErr := conn.ExecContext(context.Background(), `ROLLBACK`)
		return errors.Join(err, rollbackErr)
	}
	_, err := conn.ExecContext(ctx, `COMMIT`)
	return err
}

type connQuerier struct {
	conn    *sql.Conn
	dialect dbDialect
}

func (q connQuerier) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	return q.conn.QueryContext(ctx, q.dialect.rebind(query), args...)
}

func (q connQuerier) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	return q.conn.QueryRowContext(ctx, q.dialect.rebind(query), args...)
}

func (q connQuerier) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return q.conn.ExecContext(ctx, q.dialect.rebind(query), args...)
}

// legacyColumns are the columns releases before the unified history added to
// existing tables over time. A database from such a release may lack any of
// them; the baseline adds the ones it lacks.
var legacyColumns = []struct{ table, sqlite, postgres string }{
	{"run_stages", "agents TEXT NOT NULL DEFAULT ''", ""},
	{"run_stages", "cost_unknown INTEGER NOT NULL DEFAULT 0", ""},
	{"tokens", "role TEXT NOT NULL DEFAULT ''", ""},
	{"tokens", "prefix TEXT NOT NULL DEFAULT ''", ""},
	{"tokens", "scope TEXT NOT NULL DEFAULT ''", ""},
	{"tickets", "pr_state TEXT", ""},
	{"tickets", "pr_state_at TEXT", ""},
	{"tickets", "shipping TEXT", ""},
	{"tickets", "origin TEXT NOT NULL DEFAULT ''", ""},
	{"tickets", "source_url TEXT NOT NULL DEFAULT ''", ""},
	{"tickets", "pr_opened_at TEXT", ""},
	{"tickets", "first_review_at TEXT", ""},
	{"tickets", "human_reviews INTEGER", ""},
	{"tickets", "merge_gate_decision TEXT NOT NULL DEFAULT ''", ""},
	{"tickets", "merge_gate_risk TEXT NOT NULL DEFAULT ''", ""},
	{"tickets", "merge_gate_reason TEXT NOT NULL DEFAULT ''", ""},
	{"tickets", "steward_retries INTEGER NOT NULL DEFAULT 0", ""},
	{"tickets", "seq INTEGER NOT NULL DEFAULT 0", "seq BIGSERIAL NOT NULL"},
	{"tickets", "harness TEXT NOT NULL DEFAULT ''", ""},
	{"tickets", "model TEXT NOT NULL DEFAULT ''", ""},
	{"tickets", "runs_on TEXT NOT NULL DEFAULT ''", ""},
	{"tickets", "resume_from_step TEXT NOT NULL DEFAULT ''", ""},
	{"tickets", "resume_checkpoint_run TEXT NOT NULL DEFAULT ''", ""},
	{"tickets", "archived_at TEXT", ""},
	{"tickets", "vars TEXT NOT NULL DEFAULT ''", ""},
	{"tickets", "previous_pr_number INTEGER NOT NULL DEFAULT 0", ""},
	{"tickets", "gate_step TEXT NOT NULL DEFAULT ''", ""},
	{"tickets", "gate_message TEXT NOT NULL DEFAULT ''", ""},
	{"tickets", "gate_details TEXT NOT NULL DEFAULT ''", ""},
	{"tickets", "gate_waiting_since TEXT", ""},
	{"tickets", "gate_timeout_at TEXT", ""},
	{"tickets", "gate_decided_by TEXT NOT NULL DEFAULT ''", ""},
	{"tickets", "gate_decided_at TEXT", ""},
	{"tickets", "gate_decision TEXT NOT NULL DEFAULT ''", ""},
	{"tickets", "gate_reason TEXT NOT NULL DEFAULT ''", ""},
	{"tickets", "remaining_timeout_ms BIGINT", ""},
	{"tickets", "parent_ticket_id TEXT NOT NULL DEFAULT ''", ""},
	{"tickets", "merge_sha TEXT NOT NULL DEFAULT ''", ""},
	{"tickets", "base_branch TEXT NOT NULL DEFAULT ''", ""},
	{"tickets", "forge TEXT NOT NULL DEFAULT 'gitea'", ""},
	{"tickets", "gate_questions TEXT NOT NULL DEFAULT ''", ""},
	{"runners", "probed INTEGER NOT NULL DEFAULT 0", ""},
	{"runners", "labels TEXT NOT NULL DEFAULT ''", ""},
	{"runs", "cancel_requested_at TEXT", ""},
	{"runs", "seq INTEGER NOT NULL DEFAULT 0", "seq BIGSERIAL NOT NULL"},
	{"runs", "failed_step TEXT NOT NULL DEFAULT ''", ""},
	{"runs", "resume_from_step TEXT NOT NULL DEFAULT ''", ""},
	{"runs", "checkpoint_run_id TEXT NOT NULL DEFAULT ''", ""},
	{"automations", "runs_on TEXT NOT NULL DEFAULT ''", ""},
	{"automations", "vars TEXT NOT NULL DEFAULT ''", ""},
	{"automations", "base_branch TEXT NOT NULL DEFAULT ''", ""},
	{"run_checkpoints", "base_ref TEXT NOT NULL DEFAULT ''", ""},
	{"run_checkpoints", "base_sha TEXT NOT NULL DEFAULT ''", ""},
	{"run_activity_events", "event_type TEXT NOT NULL DEFAULT ''", ""},
	{"projects", "forge TEXT NOT NULL DEFAULT 'gitea'", ""},
}

// legacyDataFixes repair rows that releases before the unified history left
// behind. Earlier releases ran them on SQLite only, at every start.
var legacyDataFixes = []string{
	// An automation runs one job at a time. Of several working jobs for the
	// same schedule, the newest stays and the others are cancelled, so the
	// unique index on the schedule can be built.
	`UPDATE runs SET status='cancelled' WHERE status='queued' AND ticket_id IN (
  SELECT t.id FROM tickets t
  WHERE t.source LIKE 'schedule:%' AND t.state='working'
    AND EXISTS (SELECT 1 FROM tickets newer WHERE newer.source = t.source AND newer.state='working' AND newer.seq > t.seq))`,
	`UPDATE tickets SET state='cancelled'
  WHERE source LIKE 'schedule:%' AND state='working'
    AND EXISTS (SELECT 1 FROM tickets newer WHERE newer.source = tickets.source AND newer.state='working' AND newer.seq > tickets.seq)`,
	// Reviewer runs are gone, so a queued one would never be claimed.
	`UPDATE runs SET status='cancelled' WHERE status='queued' AND kind<>'agent'`,
	// Jobs no longer wait for answers, so one left waiting has failed.
	`UPDATE tickets SET state='failed' WHERE state='needs_you'`,
}

// applyBaseline creates the schema of baselineVersion on an empty database,
// and brings a database from before the unified history to the same layout:
// it adds what is missing, repairs old rows and rebuilds the indexes whose
// definition changed.
func applyBaseline(ctx context.Context, q querier, d dbDialect) error {
	if err := dropGitHubIdentities(ctx, q, d); err != nil {
		return fmt.Errorf("remove GitHub sign-ins: %w", err)
	}
	tables := sqliteBaselineTables
	if d == dialectPostgres {
		tables = postgresBaselineTables
	}
	if err := execAll(ctx, q, tables); err != nil {
		return err
	}
	if _, err := q.ExecContext(ctx, `INSERT INTO auth_state (id, bootstrapped_at) VALUES (1, NULL) ON CONFLICT (id) DO NOTHING`); err != nil {
		return err
	}
	if err := addLegacyColumns(ctx, q, d); err != nil {
		return err
	}
	if d == dialectSQLite {
		// Rows from before seq existed are ordered as they were inserted.
		if err := execAll(ctx, q, []string{
			`UPDATE tickets SET seq = rowid WHERE seq = 0`,
			`UPDATE runs SET seq = rowid WHERE seq = 0`,
		}); err != nil {
			return err
		}
	}
	if err := backfillOrigins(ctx, q); err != nil {
		return fmt.Errorf("record where existing jobs came from: %w", err)
	}
	if err := execAll(ctx, q, legacyDataFixes); err != nil {
		return err
	}
	// Older releases defined these two with other states; the rest kept
	// their definition.
	if err := execAll(ctx, q, []string{
		`DROP INDEX IF EXISTS one_active_ticket_per_issue`,
		`DROP INDEX IF EXISTS one_active_ticket_per_schedule`,
	}); err != nil {
		return err
	}
	return execAll(ctx, q, baselineIndexes)
}

// dropGitHubIdentities removes the people, invites, sessions and sign-in
// attempts of a database from when people signed in with GitHub, and opens
// the one-time admin bootstrap again: a GitHub account's ID and login name a
// different person on Gitea. Operator tokens stay. It runs inside the
// baseline's transaction, so a failure leaves the old tables as they were.
func dropGitHubIdentities(ctx context.Context, q querier, d dbDialect) error {
	columns, err := tableColumns(ctx, q, d, "users")
	if err != nil || !columns["github_id"] {
		return err
	}
	return execAll(ctx, q, []string{
		`DROP TABLE IF EXISTS oauth_transactions`,
		`DROP TABLE IF EXISTS sessions`,
		`DROP TABLE IF EXISTS invites`,
		`DROP TABLE IF EXISTS users`,
		`UPDATE auth_state SET bootstrapped_at = NULL`,
	})
}

func addLegacyColumns(ctx context.Context, q querier, d dbDialect) error {
	have := map[string]map[string]bool{}
	for _, column := range legacyColumns {
		definition := column.sqlite
		if d == dialectPostgres && column.postgres != "" {
			definition = column.postgres
		}
		if have[column.table] == nil {
			columns, err := tableColumns(ctx, q, d, column.table)
			if err != nil {
				return err
			}
			have[column.table] = columns
		}
		name, _, _ := strings.Cut(definition, " ")
		if have[column.table][name] {
			continue
		}
		if _, err := q.ExecContext(ctx, `ALTER TABLE `+column.table+` ADD COLUMN `+definition); err != nil {
			return fmt.Errorf("add %s.%s: %w", column.table, name, err)
		}
		have[column.table][name] = true
	}
	return nil
}

// tableColumns names the columns of a table in the current schema. A table
// that does not exist has none.
func tableColumns(ctx context.Context, q querier, d dbDialect, table string) (map[string]bool, error) {
	query := `SELECT name FROM pragma_table_info(?)`
	if d == dialectPostgres {
		query = `SELECT column_name FROM information_schema.columns WHERE table_schema = current_schema() AND table_name = ?`
	}
	rows, err := q.QueryContext(ctx, query, table)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	columns := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		columns[name] = true
	}
	return columns, rows.Err()
}

// backfillOrigins records the source and original link of every ticket from
// before M-Factory recorded them, out of the ticket's own data.
func backfillOrigins(ctx context.Context, q querier) error {
	rows, err := q.QueryContext(ctx, `SELECT t.id,t.source,t.repo,COALESCE(t.issue_number,0),COALESCE(e.source_key,''),COALESCE(e.body,'')
  FROM tickets t LEFT JOIN ticket_entries e ON e.id=(SELECT MIN(id) FROM ticket_entries WHERE ticket_id=t.id AND kind='request')
  WHERE t.origin=''`)
	if err != nil {
		return err
	}
	type update struct{ id, origin, link string }
	var updates []update
	for rows.Next() {
		var id, intake, repo, key, prompt string
		var issue int
		if err := rows.Scan(&id, &intake, &repo, &issue, &key, &prompt); err != nil {
			rows.Close()
			return err
		}
		origin := originOf(intake, key)
		updates = append(updates, update{id, origin, sourceLinkOf(origin, repo, issue, prompt)})
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for _, found := range updates {
		if _, err := q.ExecContext(ctx, `UPDATE tickets SET origin=?,source_url=? WHERE id=?`, found.origin, found.link, found.id); err != nil {
			return err
		}
	}
	return nil
}
