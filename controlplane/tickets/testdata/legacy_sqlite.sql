-- The SQLite schema of releases before the unified migration history, as
-- `sqlite3 tickets.db .schema` printed it for a database the last such release
-- opened. Those releases recorded no schema version.
CREATE TABLE tickets (
  id TEXT PRIMARY KEY, source TEXT NOT NULL, repo TEXT NOT NULL, base_branch TEXT NOT NULL DEFAULT '', issue_number INTEGER, title TEXT NOT NULL,
  state TEXT NOT NULL, agent TEXT NOT NULL, harness TEXT NOT NULL DEFAULT '', model TEXT NOT NULL DEFAULT '',
  runs_on TEXT NOT NULL DEFAULT '', vars TEXT NOT NULL DEFAULT '',
  pr_number INTEGER, previous_pr_number INTEGER NOT NULL DEFAULT 0, created_by TEXT NOT NULL, human_commits INTEGER,
  merged_at TEXT, created_at TEXT NOT NULL, updated_at TEXT NOT NULL, pr_state TEXT, pr_state_at TEXT,
  origin TEXT NOT NULL DEFAULT '', source_url TEXT NOT NULL DEFAULT '', shipping TEXT,
  merge_gate_decision TEXT NOT NULL DEFAULT '', merge_gate_risk TEXT NOT NULL DEFAULT '', merge_gate_reason TEXT NOT NULL DEFAULT '',
  steward_retries INTEGER NOT NULL DEFAULT 0, resume_from_step TEXT NOT NULL DEFAULT '', resume_checkpoint_run TEXT NOT NULL DEFAULT '',
  gate_step TEXT NOT NULL DEFAULT '', gate_message TEXT NOT NULL DEFAULT '', gate_details TEXT NOT NULL DEFAULT '',
  gate_waiting_since TEXT, gate_timeout_at TEXT, gate_decided_by TEXT NOT NULL DEFAULT '', gate_decided_at TEXT,
  gate_decision TEXT NOT NULL DEFAULT '', gate_reason TEXT NOT NULL DEFAULT '', remaining_timeout_ms BIGINT,
  parent_ticket_id TEXT NOT NULL DEFAULT '', merge_sha TEXT NOT NULL DEFAULT '', forge TEXT NOT NULL DEFAULT 'gitea',
  gate_questions TEXT NOT NULL DEFAULT '', seq INTEGER NOT NULL DEFAULT 0, pr_opened_at TEXT, first_review_at TEXT, human_reviews INTEGER, archived_at TEXT);
CREATE INDEX tickets_created_at ON tickets(created_at DESC, id DESC);
CREATE INDEX tickets_updated_at ON tickets(updated_at DESC, id DESC);
CREATE TABLE ticket_entries (
  id INTEGER PRIMARY KEY AUTOINCREMENT, ticket_id TEXT NOT NULL, kind TEXT NOT NULL, author TEXT NOT NULL,
  body TEXT NOT NULL, source_key TEXT UNIQUE, created_at TEXT NOT NULL, consumed_by_run TEXT, posted_at TEXT);
CREATE INDEX ticket_entries_ticket ON ticket_entries(ticket_id, id);
CREATE TABLE runs (
  id TEXT PRIMARY KEY, ticket_id TEXT NOT NULL, kind TEXT NOT NULL, reviewer TEXT NOT NULL DEFAULT '', harness TEXT NOT NULL, runner TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL, lease_expires_at TEXT, tokens INTEGER, cost REAL, report TEXT, failed_step TEXT NOT NULL DEFAULT '',
  resume_from_step TEXT NOT NULL DEFAULT '', checkpoint_run_id TEXT NOT NULL DEFAULT '', queued_at TEXT, started_at TEXT, ended_at TEXT,
  cancel_requested_at TEXT, seq INTEGER NOT NULL DEFAULT 0);
CREATE UNIQUE INDEX one_active_agent_run ON runs(ticket_id) WHERE kind='agent' AND status IN ('queued','running');
CREATE INDEX runs_status ON runs(status);
CREATE INDEX runs_ticket_status ON runs(ticket_id, status);
CREATE TABLE tokens (
  id TEXT PRIMARY KEY, name TEXT NOT NULL, token_hash TEXT NOT NULL UNIQUE, created_at TEXT NOT NULL, last_used_at TEXT, revoked_at TEXT,
  role TEXT NOT NULL DEFAULT '', prefix TEXT NOT NULL DEFAULT '', scope TEXT NOT NULL DEFAULT '');
CREATE UNIQUE INDEX one_active_token_per_name ON tokens(name) WHERE revoked_at IS NULL;
CREATE TABLE runners (
  name TEXT PRIMARY KEY, kind TEXT NOT NULL DEFAULT '', harnesses TEXT NOT NULL DEFAULT '', labels TEXT NOT NULL DEFAULT '', slots INTEGER NOT NULL DEFAULT 1, last_contact TEXT NOT NULL, probed INTEGER NOT NULL DEFAULT 0);
CREATE TABLE source_cursors (source TEXT NOT NULL, repo TEXT NOT NULL, cursor TEXT NOT NULL, PRIMARY KEY(source, repo));
CREATE TABLE tracker_reports (ticket_id TEXT NOT NULL, kind TEXT NOT NULL, reported_at TEXT NOT NULL, PRIMARY KEY(ticket_id, kind));
CREATE TABLE ignored_source_keys (key TEXT PRIMARY KEY, created_at TEXT NOT NULL);
CREATE TABLE run_activity_events (run TEXT NOT NULL, sequence INTEGER NOT NULL, body TEXT NOT NULL, event_type TEXT NOT NULL DEFAULT '', PRIMARY KEY(run, sequence));
CREATE TABLE run_progress (run TEXT PRIMARY KEY, step TEXT NOT NULL DEFAULT '', step_started_at TEXT, action TEXT NOT NULL DEFAULT '', partial TEXT NOT NULL DEFAULT '');
CREATE TABLE run_stages (
  run TEXT NOT NULL, position INTEGER NOT NULL, name TEXT NOT NULL, kind TEXT NOT NULL, state TEXT NOT NULL, outcome TEXT NOT NULL DEFAULT '',
  tokens INTEGER, cost REAL, duration_millis INTEGER NOT NULL DEFAULT 0, error TEXT NOT NULL DEFAULT '', agents TEXT NOT NULL DEFAULT '', cost_unknown INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY(run, position));
CREATE TABLE projects (repo TEXT PRIMARY KEY COLLATE NOCASE, added_by TEXT NOT NULL, added_at TEXT NOT NULL, forge TEXT NOT NULL DEFAULT 'gitea');
CREATE UNIQUE INDEX idx_projects_repo_lower ON projects(LOWER(repo));
CREATE TABLE run_patches (run TEXT PRIMARY KEY, body BLOB NOT NULL);
CREATE TABLE run_checkpoints (
  run TEXT PRIMARY KEY,
  failed_step TEXT NOT NULL DEFAULT '',
  head_sha TEXT NOT NULL DEFAULT '',
  base_ref TEXT NOT NULL DEFAULT '',
  base_sha TEXT NOT NULL DEFAULT '',
  patch BLOB,
  worktree BLOB,
  control_files TEXT NOT NULL DEFAULT '');
CREATE TABLE human_touches (ticket_id TEXT NOT NULL, kind TEXT NOT NULL, author TEXT NOT NULL, at TEXT NOT NULL);
CREATE INDEX human_touches_ticket ON human_touches(ticket_id, at);
CREATE TABLE auth_state (
  id INTEGER PRIMARY KEY CHECK (id = 1),
  bootstrapped_at TEXT);
CREATE TABLE users (
  id TEXT PRIMARY KEY,
  role TEXT NOT NULL CHECK (role IN ('admin', 'member', 'viewer')),
  gitea_id TEXT UNIQUE CHECK (gitea_id IS NULL OR gitea_id != ''),
  gitea_login TEXT NOT NULL DEFAULT '',
  email TEXT NOT NULL DEFAULT '',
  name TEXT NOT NULL DEFAULT '',
  avatar_url TEXT NOT NULL DEFAULT '',
  invited_by TEXT NOT NULL DEFAULT '',
  disabled_at TEXT,
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL);
CREATE TABLE invites (
  id TEXT PRIMARY KEY,
  role TEXT NOT NULL CHECK (role IN ('admin', 'member', 'viewer')),
  gitea_login TEXT NOT NULL DEFAULT '',
  email TEXT NOT NULL DEFAULT '',
  token_hash TEXT NOT NULL UNIQUE,
  created_by TEXT NOT NULL,
  expires_at TEXT NOT NULL,
  accepted_by TEXT REFERENCES users(id),
  accepted_at TEXT,
  revoked_at TEXT,
  created_at TEXT NOT NULL,
  CHECK (gitea_login != '' OR email != ''));
CREATE INDEX idx_invites_gitea_login ON invites(gitea_login) WHERE accepted_at IS NULL AND revoked_at IS NULL;
CREATE INDEX idx_invites_email ON invites(email) WHERE accepted_at IS NULL AND revoked_at IS NULL;
CREATE TABLE sessions (
  id TEXT PRIMARY KEY,
  token_hash TEXT NOT NULL UNIQUE,
  auth_method TEXT NOT NULL CHECK (auth_method IN ('gitea', 'token')),
  user_id TEXT REFERENCES users(id),
  token_id TEXT REFERENCES tokens(id),
  user_agent TEXT NOT NULL DEFAULT '',
  ip_address TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL,
  last_seen_at TEXT NOT NULL,
  idle_expires_at TEXT NOT NULL,
  expires_at TEXT NOT NULL,
  revoked_at TEXT,
  CHECK (
    (auth_method = 'gitea' AND user_id IS NOT NULL AND token_id IS NULL) OR
    (auth_method = 'token' AND token_id IS NOT NULL AND user_id IS NULL)
  ));
CREATE INDEX idx_sessions_user ON sessions(user_id, revoked_at);
CREATE INDEX idx_sessions_token ON sessions(token_id, revoked_at);
CREATE TABLE oauth_transactions (
  id_hash TEXT PRIMARY KEY,
  provider TEXT NOT NULL CHECK (provider IN ('gitea')),
  state TEXT NOT NULL,
  pkce_verifier TEXT NOT NULL,
  return_to TEXT NOT NULL DEFAULT '/',
  invite_id TEXT REFERENCES invites(id),
  expires_at TEXT NOT NULL,
  created_at TEXT NOT NULL);
CREATE TABLE schema_migrations (
  version INTEGER PRIMARY KEY,
  applied_at TEXT NOT NULL);
CREATE TABLE leader_leases (
  name TEXT PRIMARY KEY,
  holder_id TEXT NOT NULL,
  lease_expires_at TEXT NOT NULL);
CREATE TABLE automations (
  name TEXT PRIMARY KEY,
  repo TEXT NOT NULL,
  base_branch TEXT NOT NULL DEFAULT '',
  preset TEXT NOT NULL,
  prompt TEXT NOT NULL,
  schedule TEXT NOT NULL DEFAULT '',
  timezone TEXT NOT NULL DEFAULT '',
  harness TEXT NOT NULL DEFAULT '',
  model TEXT NOT NULL DEFAULT '',
  runs_on TEXT NOT NULL DEFAULT '',
  vars TEXT NOT NULL DEFAULT '',
  created_by TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL);
CREATE TABLE pending_triggers (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  source_key TEXT NOT NULL UNIQUE,
  parent_ticket_id TEXT NOT NULL,
  preset TEXT NOT NULL,
  repo TEXT NOT NULL,
  prompt TEXT NOT NULL,
  vars TEXT NOT NULL DEFAULT '',
  merge_sha TEXT NOT NULL DEFAULT '',
  source_url TEXT NOT NULL DEFAULT '',
  created_by TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL,
  delivered_at TEXT);
CREATE INDEX idx_pending_triggers_undelivered ON pending_triggers(id) WHERE delivered_at IS NULL;
CREATE INDEX idx_pending_triggers_parent ON pending_triggers(parent_ticket_id);
CREATE TABLE tags (name TEXT PRIMARY KEY, color TEXT NOT NULL, created_at TEXT NOT NULL);
CREATE TABLE ticket_tags (ticket_id TEXT NOT NULL, tag TEXT NOT NULL, PRIMARY KEY(ticket_id, tag));
CREATE INDEX ticket_tags_tag ON ticket_tags(tag);
CREATE INDEX idx_tickets_seq ON tickets(seq DESC);
CREATE INDEX idx_runs_seq ON runs(seq DESC);
CREATE INDEX idx_runs_queued_seq ON runs(status, kind, seq, id);
CREATE INDEX idx_tickets_source_seq ON tickets(source, seq DESC);
CREATE INDEX idx_tickets_parent ON tickets(parent_ticket_id) WHERE parent_ticket_id <> '';
CREATE INDEX idx_ticket_entries_unposted ON ticket_entries(id) WHERE kind='message' AND posted_at IS NULL;
CREATE INDEX idx_tickets_state_created ON tickets(state, created_at);
CREATE INDEX idx_tickets_gate_timeout ON tickets(gate_timeout_at, id) WHERE state='waiting' AND gate_timeout_at IS NOT NULL;
CREATE INDEX idx_tickets_open_prs ON tickets(created_at) WHERE pr_number IS NOT NULL AND pr_number > 0 AND (pr_state IS NULL OR pr_state = '' OR pr_state = 'open');
CREATE INDEX idx_runs_ended_at ON runs(ended_at) WHERE ended_at IS NOT NULL;
CREATE INDEX idx_tickets_repo_created ON tickets(repo, created_at DESC, id DESC);
CREATE INDEX idx_tickets_merged_at ON tickets(merged_at) WHERE merged_at IS NOT NULL;
CREATE INDEX idx_run_activity_events_step_started ON run_activity_events(run, sequence) WHERE event_type IN ('step.started', 'stage.started', '');
CREATE UNIQUE INDEX one_active_ticket_per_issue ON tickets(repo, issue_number) WHERE issue_number IS NOT NULL AND state IN ('working','waiting','needs_you','pr_ready');
CREATE UNIQUE INDEX one_active_ticket_per_schedule ON tickets(source) WHERE source LIKE 'schedule:%' AND state IN ('working','waiting');
INSERT INTO auth_state (id, bootstrapped_at) VALUES (1, NULL);
