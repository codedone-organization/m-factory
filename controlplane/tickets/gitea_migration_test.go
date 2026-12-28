package tickets

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"
)

// A store that signed people in with GitHub opens with no people, invites or
// sessions, keeps its operator tokens, and lets the first Gitea admin
// bootstrap, because a GitHub account names a different person on Gitea.
func TestOpenDropsGitHubIdentities(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tickets.db")
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := store.CreateToken(ctx, "ops", RoleOperator); err != nil {
		t.Fatal(err)
	}
	store.Close()

	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	now := stamp(time.Now().UTC())
	for _, statement := range []string{
		`DROP TABLE oauth_transactions`, `DROP TABLE sessions`, `DROP TABLE invites`, `DROP TABLE users`,
		`CREATE TABLE users (id TEXT PRIMARY KEY, role TEXT NOT NULL, github_id TEXT UNIQUE, github_login TEXT NOT NULL DEFAULT '', email TEXT NOT NULL DEFAULT '', name TEXT NOT NULL DEFAULT '', avatar_url TEXT NOT NULL DEFAULT '', invited_by TEXT NOT NULL DEFAULT '', disabled_at TEXT, created_at TEXT NOT NULL, updated_at TEXT NOT NULL)`,
		`CREATE TABLE invites (id TEXT PRIMARY KEY, role TEXT NOT NULL, github_login TEXT NOT NULL DEFAULT '', email TEXT NOT NULL DEFAULT '', token_hash TEXT NOT NULL UNIQUE, created_by TEXT NOT NULL, expires_at TEXT NOT NULL, accepted_by TEXT, accepted_at TEXT, revoked_at TEXT, created_at TEXT NOT NULL)`,
		`CREATE TABLE sessions (id TEXT PRIMARY KEY, token_hash TEXT NOT NULL UNIQUE, auth_method TEXT NOT NULL CHECK (auth_method IN ('github', 'token')), user_id TEXT, token_id TEXT, user_agent TEXT NOT NULL DEFAULT '', ip_address TEXT NOT NULL DEFAULT '', created_at TEXT NOT NULL, last_seen_at TEXT NOT NULL, idle_expires_at TEXT NOT NULL, expires_at TEXT NOT NULL, revoked_at TEXT)`,
		`CREATE TABLE oauth_transactions (id_hash TEXT PRIMARY KEY, provider TEXT NOT NULL CHECK (provider IN ('github')), state TEXT NOT NULL, pkce_verifier TEXT NOT NULL, return_to TEXT NOT NULL DEFAULT '/', invite_id TEXT, expires_at TEXT NOT NULL, created_at TEXT NOT NULL)`,
		`INSERT INTO users (id, role, github_id, github_login, created_at, updated_at) VALUES ('u1', 'admin', '12345', 'alice', '` + now + `', '` + now + `')`,
		`UPDATE auth_state SET bootstrapped_at = '` + now + `'`,
		forgetSchemaVersion,
	} {
		if _, err := db.Exec(statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	db.Close()

	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	var users, legacy int
	if err := reopened.db.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&users); err != nil || users != 0 {
		t.Fatalf("users = %d, %v; want none", users, err)
	}
	if err := reopened.db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('users') WHERE name = 'github_id'`).Scan(&legacy); err != nil || legacy != 0 {
		t.Fatalf("users still has github_id: %d, %v", legacy, err)
	}
	var bootstrapped sql.NullString
	if err := reopened.db.QueryRow(`SELECT bootstrapped_at FROM auth_state WHERE id = 1`).Scan(&bootstrapped); err != nil || bootstrapped.Valid {
		t.Fatalf("bootstrapped_at = %v, %v; want the bootstrap open again", bootstrapped, err)
	}
	tokens, err := reopened.ListTokens(ctx)
	if err != nil || len(tokens) != 1 || tokens[0].Name != "ops" {
		t.Fatalf("tokens = %+v, %v; want the operator token kept", tokens, err)
	}
	if _, err := reopened.db.Exec(`INSERT INTO sessions (id, token_hash, auth_method, user_id, created_at, last_seen_at, idle_expires_at, expires_at) VALUES ('s', 'h', 'gitea', NULL, 'x', 'x', 'x', 'x')`); err == nil {
		t.Fatal("a gitea session without a user was accepted")
	}
}
