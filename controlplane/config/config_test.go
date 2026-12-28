package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/codedone-organization/m-factory/shared/configfile"
	"github.com/codedone-organization/m-factory/shared/forge"
)

func writeTestFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestLoadConfigAppliesDefaults(t *testing.T) {
	directory := t.TempDir()
	path := filepath.Join(directory, "config.yaml")
	writeTestFile(t, path, "")
	loaded, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	server := loaded.Server
	if server.Listen != "127.0.0.1:7331" || server.DefaultPreset != "default" || server.RunDeadline() != time.Hour {
		t.Fatalf("server = %+v", server)
	}
	if server.Database != filepath.Join(directory, ".m-factory", "tickets.db") || server.Factory != filepath.Join(directory, "factory") {
		t.Fatalf("paths = %q, %q", server.Database, server.Factory)
	}
	if loaded.Path() != path {
		t.Fatalf("path = %q", loaded.Path())
	}
	if !loaded.Gitea.AutoMerges() {
		t.Fatal("auto-merge is off by default")
	}
	if loaded.Gitea.StewardRetryLimit() != DefaultStewardRetries {
		t.Fatalf("steward_retries default = %d, want %d", loaded.Gitea.StewardRetryLimit(), DefaultStewardRetries)
	}
	if server.EffectiveArchiveAfterDays() != DefaultArchiveAfterDays || server.ArchiveAfter() != 7*24*time.Hour {
		t.Fatalf("archive after = (%d, %s), want a week", server.EffectiveArchiveAfterDays(), server.ArchiveAfter())
	}
	if server.EffectiveRetentionDays() != DefaultRetentionDays || server.BlobRetention() != 30*24*time.Hour {
		t.Fatalf("retention defaults = (%d, %s)", server.EffectiveRetentionDays(), server.BlobRetention())
	}
	if server.EffectiveCheckpointRetentionDays() != DefaultCheckpointRetentionDays || server.CheckpointRetention() != 7*24*time.Hour {
		t.Fatalf("checkpoint retention defaults = (%d, %s)", server.EffectiveCheckpointRetentionDays(), server.CheckpointRetention())
	}
}

func TestLoadConfigReadsTheCurrentDirectoryByDefault(t *testing.T) {
	directory := t.TempDir()
	t.Chdir(directory)
	writeTestFile(t, filepath.Join(directory, "config.yaml"), "gitea:\n  url: https://gitea.test\n  handle: bot\n")
	loaded, err := LoadConfig("")
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Path() != filepath.Join(directory, "config.yaml") || loaded.Gitea.Handle != "bot" {
		t.Fatalf("loaded %q with handle %q", loaded.Path(), loaded.Gitea.Handle)
	}
}

func TestLoadConfigReadsEveryKeyAndResolvesPaths(t *testing.T) {
	directory := t.TempDir()
	path := filepath.Join(directory, "config.yaml")
	writeTestFile(t, path, `server:
  listen: 10.0.0.5:7331
  public_url: https://m-factory.example.com/
  database: data/tickets.db
  factory: factory
  default_preset: maintainer
  run_timeout: 15m
  retention_days: 14
  checkpoint_retention_days: 3
  archive_after_days: 14
  tls_cert: tls.crt
  tls_key: tls.key

gitea:
  url: https://gitea.test
  handle: m-factory-bot
  repositories: [owner/one, owner/two]
  auto_merge: false
  steward_retries: 3

notify:
  webhook: https://hooks.slack.com/services/T000/B000/secret
`)
	loaded, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	server := loaded.Server
	if server.Listen != "10.0.0.5:7331" || server.PublicURL != "https://m-factory.example.com" || server.DefaultPreset != "maintainer" || server.RunDeadline() != 15*time.Minute {
		t.Fatalf("server = %+v", server)
	}
	if server.EffectiveRetentionDays() != 14 || server.BlobRetention() != 14*24*time.Hour {
		t.Fatalf("retention = (%d, %s)", server.EffectiveRetentionDays(), server.BlobRetention())
	}
	if server.EffectiveCheckpointRetentionDays() != 3 || server.CheckpointRetention() != 3*24*time.Hour {
		t.Fatalf("checkpoint retention = (%d, %s)", server.EffectiveCheckpointRetentionDays(), server.CheckpointRetention())
	}
	if server.EffectiveArchiveAfterDays() != 14 || server.ArchiveAfter() != 14*24*time.Hour {
		t.Fatalf("archive after = (%d, %s)", server.EffectiveArchiveAfterDays(), server.ArchiveAfter())
	}
	for got, want := range map[string]string{server.Database: "data/tickets.db", server.Factory: "factory", server.TLSCert: "tls.crt", server.TLSKey: "tls.key"} {
		if got != filepath.Join(directory, filepath.FromSlash(want)) {
			t.Fatalf("path = %q, want it under %q", got, directory)
		}
	}
	if loaded.Gitea.Handle != "m-factory-bot" || strings.Join(loaded.Gitea.Repositories, ",") != "owner/one,owner/two" || loaded.Gitea.AutoMerges() || loaded.Gitea.StewardRetryLimit() != 3 {
		t.Fatalf("gitea = %+v", loaded.Gitea)
	}
	if loaded.Notify.Webhook != "https://hooks.slack.com/services/T000/B000/secret" {
		t.Fatalf("notify = %+v", loaded.Notify)
	}
}

func TestLoadConfigNamesOldKeys(t *testing.T) {
	for _, test := range []struct{ body, key string }{
		{"server:\n  state: factory\n", "state on line 2"},
		{"server:\n  worker_token_file: worker.token\n", "worker_token_file"},
		{"server:\n  max_concurrent_jobs: 2\n", "max_concurrent_jobs"},
		{"commands:\n  plan:\n    executor: codex\n", "commands on line 1"},
		{"workflows:\n  factory: {}\n", "workflows"},
		{"storage:\n  backend: local\n", "storage"},
		{"server:\n  max_turns_without_human: 5\n", "max_turns_without_human"},
	} {
		path := filepath.Join(t.TempDir(), "config.yaml")
		writeTestFile(t, path, test.body)
		if _, err := LoadConfig(path); err == nil || !strings.Contains(err.Error(), "unknown key "+test.key) {
			t.Fatalf("%q: error = %v", test.body, err)
		}
	}
}

func TestLoadConfigRejectsInvalidValues(t *testing.T) {
	for _, test := range []struct{ body, want string }{
		{"server:\n  run_timeout: soon\n", "server.run_timeout"},
		{"server:\n  run_timeout: -1m\n", "server.run_timeout"},
		{"server:\n  listen: 7331\n", "server.listen"},
		{"server:\n  listen: http://127.0.0.1:7331\n", "server.listen"},
		{"server:\n  listen: 127.0.0.1:99999\n", "server.listen"},
		{"server:\n  retention_days: 0\n", "server.retention_days"},
		{"server:\n  retention_days: -5\n", "server.retention_days"},
		{"server:\n  retention_days: 3651\n", "server.retention_days"},
		{"server:\n  checkpoint_retention_days: 0\n", "server.checkpoint_retention_days"},
		{"server:\n  checkpoint_retention_days: -1\n", "server.checkpoint_retention_days"},
		{"server:\n  checkpoint_retention_days: 3651\n", "server.checkpoint_retention_days"},
		{"server:\n  archive_after_days: 0\n", "server.archive_after_days"},
		{"server:\n  archive_after_days: 3651\n", "server.archive_after_days"},
		{"server:\n  language: de\n", "server.language must be one of ru, en"},
		{"server:\n  tls_cert: tls.crt\n", "tls_cert and tls_key"},
		{"server:\n  public_url: m-factory.example.com\n", "server.public_url"},
		{"server:\n  public_url: ftp://m-factory.example.com\n", "server.public_url"},
		{"notify:\n  webhook: hooks.slack.com/services/a/b/c\n", "notify.webhook"},
		{"notify:\n  webhook: ftp://hooks.example.com/hook\n", "notify.webhook"},
		{"notify:\n  email: ops@example.com\n", "unknown key email"},
		{"gitea:\n  url: https://gitea.test\n  repositories: [https://github.com/owner/repo]\n", "gitea.repositories"},
		{"gitea:\n  url: https://gitea.test\n  repositories: [owner/..]\n", "gitea.repositories"},
		{"gitea:\n  url: https://gitea.test\n  repositories: [owner/.]\n", "gitea.repositories"},
		{"gitea:\n  steward_retries: -1\n", "gitea.steward_retries"},
		{"gitea:\n  steward_retries: 11\n", "gitea.steward_retries"},
		{"server: [", "parse config"},
		{"server:\n  run_timeout: [1]\n", "parse config"},
		{"gitea:\n  url: https://gitea.test\n  handle: one\n---\ngitea:\n  url: https://gitea.test\n  handle: two\n", "only one YAML document"},
	} {
		path := filepath.Join(t.TempDir(), "config.yaml")
		writeTestFile(t, path, test.body)
		if _, err := LoadConfig(path); err == nil || !strings.Contains(err.Error(), test.want) {
			t.Fatalf("%q: error = %v", test.body, err)
		}
	}
}

func TestLoadConfigReadsGitea(t *testing.T) {
	directory := t.TempDir()
	path := filepath.Join(directory, "config.yaml")
	t.Setenv(configfile.GiteaTokenEnv, " merger-token ")
	writeTestFile(t, path, "gitea:\n  url: https://gitea.example.com/\n  handle: bot\n  repositories: [owner/repo]\n  ca_file: certs/ca.pem\n")
	loaded, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	g := loaded.Gitea
	if !g.Configured() || g.URL != "https://gitea.example.com" || g.Token != "merger-token" || g.CAFile != filepath.Join(directory, "certs", "ca.pem") {
		t.Fatalf("gitea = %+v", g)
	}
	if err := g.CheckCredentials(); err != nil {
		t.Fatal(err)
	}
	t.Setenv(configfile.GiteaTokenEnv, "")
	loaded, err = LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig without GITEA_TOKEN: %v", err)
	}
	if err := loaded.Gitea.CheckCredentials(); err == nil || !strings.Contains(err.Error(), configfile.GiteaTokenEnv) {
		t.Fatalf("CheckCredentials without a token = %v", err)
	}
	if err := (Gitea{}).CheckCredentials(); err != nil {
		t.Fatalf("CheckCredentials without Gitea = %v", err)
	}
	for _, test := range []struct{ body, want string }{
		{"gitea:\n  repositories: [owner/repo]\n", "gitea.url"},
		{"gitea:\n  url: gitea.example.com\n", "gitea.url"},
		{"gitea:\n  url: ftp://gitea.example.com\n", "gitea.url"},
		{"gitea:\n  url: https://gitea.test\n  app:\n    id: 1\n", "no GitHub App"},
	} {
		writeTestFile(t, path, test.body)
		if _, err := LoadConfig(path); err == nil || !strings.Contains(err.Error(), test.want) {
			t.Fatalf("%q: error = %v, want %q", test.body, err, test.want)
		}
	}
}

func TestExampleConfigurationLoads(t *testing.T) {
	loaded, err := LoadConfig(filepath.Join("..", "templates", "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Server.DefaultPreset != "default" || loaded.Gitea.Handle == "" {
		t.Fatalf("example = %+v", loaded)
	}
}

func TestLoadConfigExplainsAnOldTOMLFile(t *testing.T) {
	directory := t.TempDir()
	t.Chdir(directory)
	writeTestFile(t, filepath.Join(directory, "config.toml"), "[gitea]\nhandle = \"bot\"\n")
	for _, path := range []string{"", filepath.Join(directory, "config.toml")} {
		if _, err := LoadConfig(path); err == nil || !strings.Contains(err.Error(), "is TOML, and M-Factory now reads YAML. Rewrite it as "+filepath.Join(directory, "config.yaml")) {
			t.Fatalf("%q: error = %v", path, err)
		}
	}
}

func TestLoadConfigStewardRetriesBounds(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
		want int
	}{
		{"disabled", "gitea:\n  steward_retries: 0\n", 0},
		{"default omitted", "gitea:\n  url: https://gitea.test\n  handle: bot\n", DefaultStewardRetries},
		{"max allowed", "gitea:\n  steward_retries: 10\n", MaxStewardRetries},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.yaml")
			writeTestFile(t, path, tc.body)
			loaded, err := LoadConfig(path)
			if err != nil {
				t.Fatalf("LoadConfig failed: %v", err)
			}
			if got := loaded.Gitea.StewardRetryLimit(); got != tc.want {
				t.Fatalf("StewardRetryLimit() = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestPostgresURLAndRedaction(t *testing.T) {
	for _, dsn := range []string{
		"postgres://user:secret@db.example.com:5432/m-factory?sslmode=require",
		"POSTGRESQL://user:secret@db.example.com/m-factory",
		"postgres://user:secret@/m-factory?host=/cloudsql/proj:us-central1:inst",
	} {
		if !IsPostgresURL(dsn) {
			t.Fatalf("IsPostgresURL(%q) = false, want true", dsn)
		}
		redacted := RedactDatabaseURL(dsn)
		if strings.Contains(redacted, "secret") {
			t.Fatalf("RedactDatabaseURL(%q) leaked password: %q", dsn, redacted)
		}
	}
	if IsPostgresURL(".m-factory/tickets.db") || IsPostgresURL("/var/lib/m-factory/tickets.db") {
		t.Fatal("IsPostgresURL matched sqlite file path")
	}
	if got := RedactDatabaseURL(".m-factory/tickets.db"); got != ".m-factory/tickets.db" {
		t.Fatalf("RedactDatabaseURL sqlite path = %q", got)
	}
	// Malformed URL with unescaped special characters in password must still redact cleanly.
	malformed := "postgres://user:p@ss%ZZ#word@db.example.com:5432/m-factory?password=leak"
	redactedMalformed := RedactDatabaseURL(malformed)
	if strings.Contains(redactedMalformed, "p@ss") || strings.Contains(redactedMalformed, "word") || strings.Contains(redactedMalformed, "leak") {
		t.Fatalf("RedactDatabaseURL malformed leaked secret: %q", redactedMalformed)
	}
	// Query-param password redaction, including malformed query encodings.
	queryPass := "postgres://user@db.example.com/m-factory?password=topsecret&sslmode=require"
	if got := RedactDatabaseURL(queryPass); strings.Contains(got, "topsecret") {
		t.Fatalf("RedactDatabaseURL query password leaked: %q", got)
	}
	malformedQuery := "postgres://user@db.example.com/m-factory?password=secret%ZZ"
	if got := RedactDatabaseURL(malformedQuery); strings.Contains(got, "secret") {
		t.Fatalf("RedactDatabaseURL malformed query leaked secret: %q", got)
	}
}

func TestDatabaseURLEnvOverridesConfigAndSkipsPathResolution(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	writeTestFile(t, path, "server:\n  database: .m-factory/tickets.db\ngitea:\n  url: https://gitea.test\n  handle: bot\n")

	wantDSN := "postgres://m-factory:pass@/m-factory?host=/cloudsql/proj:region:inst"
	t.Setenv(DatabaseURLEnv, wantDSN)

	loaded, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if loaded.Server.Database != wantDSN {
		t.Fatalf("Server.Database = %q, want %q", loaded.Server.Database, wantDSN)
	}
}

func TestPortFallbackSafetyAndNotifyWebhookEnv(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")

	// 1. Local dev (no K_SERVICE, no public_url): PORT is ignored to avoid accidental 0.0.0.0 exposure.
	writeTestFile(t, path, "gitea:\n  url: https://gitea.test\n  handle: bot\n")
	t.Setenv("PORT", "8080")
	t.Setenv("K_SERVICE", "")
	loaded, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("local PORT LoadConfig: %v", err)
	}
	if loaded.Server.Listen != defaultListen {
		t.Fatalf("local listen = %q, want %q", loaded.Server.Listen, defaultListen)
	}

	// 2. Cloud Run (K_SERVICE set, listen omitted): PORT binds :8080.
	t.Setenv("K_SERVICE", "m-factory")
	loaded, err = LoadConfig(path)
	if err != nil {
		t.Fatalf("Cloud Run PORT LoadConfig: %v", err)
	}
	if loaded.Server.Listen != ":8080" {
		t.Fatalf("Cloud Run listen = %q, want :8080", loaded.Server.Listen)
	}

	// 3. Explicit server.listen always wins over PORT.
	writeTestFile(t, path, "server:\n  listen: 127.0.0.1:9000\ngitea:\n  url: https://gitea.test\n  handle: bot\n")
	loaded, err = LoadConfig(path)
	if err != nil {
		t.Fatalf("explicit listen LoadConfig: %v", err)
	}
	if loaded.Server.Listen != "127.0.0.1:9000" {
		t.Fatalf("explicit listen = %q, want 127.0.0.1:9000", loaded.Server.Listen)
	}

	// 4. public_url set with omitted listen honors PORT.
	t.Setenv("K_SERVICE", "")
	writeTestFile(t, path, "server:\n  public_url: https://m-factory.example.com\ngitea:\n  url: https://gitea.test\n  handle: bot\n")
	loaded, err = LoadConfig(path)
	if err != nil {
		t.Fatalf("public_url PORT LoadConfig: %v", err)
	}
	if loaded.Server.Listen != ":8080" {
		t.Fatalf("public_url listen = %q, want :8080", loaded.Server.Listen)
	}

	// 5. Invalid PORT fails closed when gated on.
	for _, bad := range []string{"0", "70000", "abc"} {
		t.Setenv("PORT", bad)
		if _, err := LoadConfig(path); err == nil {
			t.Fatalf("expected error for invalid PORT=%q", bad)
		}
	}
	t.Setenv("PORT", "8080")

	// 6. NOTIFY_WEBHOOK_URL overrides notify.webhook and validates URL.
	t.Setenv(NotifyWebhookEnv, "https://hooks.example.com/secret-token")
	loaded, err = LoadConfig(path)
	if err != nil {
		t.Fatalf("NOTIFY_WEBHOOK_URL LoadConfig: %v", err)
	}
	if loaded.Notify.Webhook != "https://hooks.example.com/secret-token" {
		t.Fatalf("Notify.Webhook = %q", loaded.Notify.Webhook)
	}
	t.Setenv(NotifyWebhookEnv, "ftp://bad.example.com/hook")
	if _, err := LoadConfig(path); err == nil {
		t.Fatal("expected error for invalid NOTIFY_WEBHOOK_URL scheme")
	}
}

func TestCloudRunConfigExampleLoads(t *testing.T) {
	t.Setenv("K_SERVICE", "m-factory")
	t.Setenv("PORT", "8080")
	t.Setenv(DatabaseURLEnv, "postgres://m-factory:pass@/m-factory?host=/cloudsql/proj:us-central1:inst")
	t.Setenv(GiteaOAuthClientIDEnv, "client-id")
	t.Setenv(GiteaOAuthClientSecretEnv, "client-secret")

	loaded, err := LoadConfig(filepath.Join("..", "..", "deploy", "cloudrun", "config.example.yaml"))
	if err != nil {
		t.Fatalf("LoadConfig(deploy/cloudrun/config.example.yaml): %v", err)
	}
	if loaded.Server.Listen != ":8080" {
		t.Fatalf("Listen = %q, want :8080", loaded.Server.Listen)
	}
	if loaded.Server.TrustedProxyHops != 1 {
		t.Fatalf("TrustedProxyHops = %d, want 1", loaded.Server.TrustedProxyHops)
	}
	if !IsPostgresURL(loaded.Server.Database) {
		t.Fatalf("Database = %q, want postgres URL", loaded.Server.Database)
	}
	if !loaded.Auth.Gitea.Enabled {
		t.Fatal("expected auth.gitea.enabled = true")
	}
	if loaded.Gitea.URL == "" {
		t.Fatalf("Gitea = %+v", loaded.Gitea)
	}
}

func TestGiteaIssuesDefaultsAndValidation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")

	// Omitted gitea_issues is disabled cleanly.
	writeTestFile(t, path, "gitea:\n  url: https://gitea.test\n  handle: m-factory-bot\n  repositories: [owner/one, owner/two]\n")
	loaded, err := LoadConfig(path)
	if err != nil || loaded.GiteaIssues.Enabled() {
		t.Fatalf("disabled gitea_issues = %+v, err = %v", loaded.GiteaIssues, err)
	}

	// Minimal gitea_issues with allowed_users applies all defaults.
	writeTestFile(t, path, "gitea:\n  url: https://gitea.test\n  handle: m-factory-bot\n  repositories: [owner/one, owner/two]\ngitea_issues:\n  allowed_users: [alice, \" bob \"]\n")
	loaded, err = LoadConfig(path)
	if err != nil {
		t.Fatalf("minimal gitea_issues: %v", err)
	}
	gi := loaded.GiteaIssues
	if !gi.Enabled() || gi.Label != "m-factory" || gi.PollSeconds != 60 || gi.PollInterval() != 60*time.Second || gi.MaxJobsPerHour != 10 {
		t.Fatalf("gitea_issues defaults = %+v", gi)
	}
	if strings.Join(gi.AllowedUsers, ",") != "alice,bob" || len(gi.Repositories) != 0 {
		t.Fatalf("allowed=%v repos=%v", gi.AllowedUsers, gi.Repositories)
	}

	// Explicit fields and case-insensitive repository subset.
	writeTestFile(t, path, `gitea:
  url: https://gitea.test
  handle: m-factory-bot
  repositories: [owner/one, owner/two]
gitea_issues:
  label: auto-fix
  in_progress_label: working
  allowed_users: [alice]
  repositories: [Owner/Two, owner/two]
  preset: fast
  poll_seconds: 30
  max_jobs_per_hour: 5
`)
	loaded, err = LoadConfig(path)
	if err != nil {
		t.Fatalf("explicit gitea_issues: %v", err)
	}
	gi = loaded.GiteaIssues
	if gi.Label != "auto-fix" || gi.InProgressLabel != "working" || gi.Preset != "fast" || gi.PollSeconds != 30 || gi.MaxJobsPerHour != 5 {
		t.Fatalf("explicit gitea_issues = %+v", gi)
	}
	if strings.Join(gi.Repositories, ",") != "owner/two" {
		t.Fatalf("repositories = %v, want [owner/two]", gi.Repositories)
	}

	// Validation errors.
	for _, tc := range []struct{ body, want string }{
		{"gitea:\n  url: https://gitea.test\n  repositories: [owner/one]\ngitea_issues:\n  label: m-factory\n", "allowed_users"},
		{"gitea:\n  url: https://gitea.test\n  repositories: [owner/one]\ngitea_issues:\n  allowed_users: []\n", "allowed_users"},
		{"gitea:\n  url: https://gitea.test\n  repositories: [owner/one]\ngitea_issues:\n  allowed_users: [\"bad user\"]\n", "invalid Gitea login"},
		{"gitea:\n  url: https://gitea.test\n  repositories: [owner/one]\ngitea_issues:\n  allowed_users: [alice]\n  poll_seconds: 5\n", "poll_seconds"},
		{"gitea:\n  url: https://gitea.test\n  repositories: [owner/one]\ngitea_issues:\n  allowed_users: [alice]\n  poll_seconds: -1\n", "poll_seconds"},
		{"gitea:\n  url: https://gitea.test\n  repositories: [owner/one]\ngitea_issues:\n  allowed_users: [alice]\n  max_jobs_per_hour: -1\n", "max_jobs_per_hour"},
		{"gitea:\n  url: https://gitea.test\n  repositories: [owner/one]\ngitea_issues:\n  allowed_users: [alice]\n  repositories: [owner/other]\n", "must also be listed in gitea.repositories"},
		{"gitea:\n  url: https://gitea.test\n  repositories: [owner/one]\ngitea_issues:\n  allowed_users: [alice]\n  repositories: [not-a-repo]\n", "invalid repository"},
		{"gitea:\n  url: https://gitea.test\n  handle: bot\ngitea_issues:\n  allowed_users: [alice]\n", "gitea.repositories"},
		{"gitea:\n  url: https://gitea.test\n  repositories: [owner/one]\ngitea_issues:\n  allowed_users: [alice]\n  label: m-factory\n  in_progress_label: M-Factory\n", "in_progress_label"},
		{"gitea:\n  url: https://gitea.test\n  repositories: [owner/one]\ngitea_issues:\n  allowed_users: [alice]\n  token: secret\n", "unknown key token"},
	} {
		writeTestFile(t, path, tc.body)
		if _, err := LoadConfig(path); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%q: err = %v, want %q", tc.body, err, tc.want)
		}
	}
}

func TestLoadConfigReadsGitHubAlone(t *testing.T) {
	directory := t.TempDir()
	path := filepath.Join(directory, "config.yaml")
	t.Setenv(configfile.GiteaTokenEnv, "gitea-token")
	t.Setenv(configfile.GitHubTokenEnv, " github-token ")
	writeTestFile(t, path, "github:\n  handle: bot\n  repositories: [acme/app]\n  auto_merge: false\n  steward_retries: 1\n")
	loaded, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	g := loaded.GitHub
	if g.URL != "https://github.com" || g.Token != "github-token" || g.ForgeKind() != forge.GitHub || g.AutoMerges() || g.StewardRetryLimit() != 1 || g.Handle != "bot" {
		t.Fatalf("github = %+v", g)
	}
	if loaded.Gitea.Configured() {
		t.Fatalf("gitea = %+v; want it unset", loaded.Gitea)
	}
	if forges := loaded.Forges(); len(forges) != 1 || forges[0].ForgeKind() != forge.GitHub {
		t.Fatalf("Forges = %+v", forges)
	}
	if kind, name, ok := loaded.RepositoryForge("ACME/app"); !ok || kind != forge.GitHub || name != "acme/app" {
		t.Fatalf("RepositoryForge = %q, %q, %v", kind, name, ok)
	}
	if loaded.IssuesSettings(forge.GitHub).Enabled() || loaded.GiteaIssues.Enabled() {
		t.Fatalf("issues enabled without gitea_issues")
	}
	t.Setenv(configfile.GitHubTokenEnv, "")
	loaded, _ = LoadConfig(path)
	if err := loaded.GitHub.CheckCredentials(); err == nil || !strings.Contains(err.Error(), "github: set GITHUB_TOKEN") {
		t.Fatalf("CheckCredentials = %v", err)
	}
}

func TestLoadConfigReadsGiteaAndGitHub(t *testing.T) {
	directory := t.TempDir()
	path := filepath.Join(directory, "config.yaml")
	writeTestFile(t, path, "gitea:\n  url: https://gitea.test\n  handle: bot\n  repositories: [team/service]\ngithub:\n  url: https://ghe.example.com/\n  handle: gh-bot\n  repositories: [acme/app]\n")
	loaded, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.GitHub.URL != "https://ghe.example.com" || strings.Join(loaded.Repositories(), ",") != "team/service,acme/app" {
		t.Fatalf("config = %+v", loaded)
	}
	if kind, _, _ := loaded.RepositoryForge("team/service"); kind != forge.Gitea {
		t.Fatalf("team/service on %q", kind)
	}
	if forges := loaded.Forges(); len(forges) != 2 || forges[0].Section() != "gitea" || forges[1].Section() != "github" {
		t.Fatalf("Forges = %+v", forges)
	}
}

func TestLoadConfigRejectsARepositoryOnBothForges(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	writeTestFile(t, path, "gitea:\n  url: https://gitea.test\n  repositories: [acme/app]\ngithub:\n  repositories: [Acme/App]\n")
	if _, err := LoadConfig(path); err == nil || !strings.Contains(err.Error(), "listed in both gitea.repositories and github.repositories") {
		t.Fatalf("err = %v", err)
	}
}

func TestLoadConfigChecksGitHubSections(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	for _, test := range []struct{ body, want string }{
		{"github:\n  url: ftp://github.com\n", "github.url"},
		{"github:\n  repositories: [bad]\n", "github.repositories: invalid repository"},
		{"github:\n  steward_retries: 11\n", "github.steward_retries"},
		{"github:\n  repositories: [acme/app]\ngithub_issues:\n  allowed_users: [alice]\n", "unknown key github_issues"},
	} {
		writeTestFile(t, path, test.body)
		if _, err := LoadConfig(path); err == nil || !strings.Contains(err.Error(), test.want) {
			t.Fatalf("%q: error = %v, want %q", test.body, err, test.want)
		}
	}
}

func TestLoadConfigReadsSingleAccount(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	writeTestFile(t, path, "github:\n  handle: bot\n  repositories: [acme/app]\n  single_account: true\ngitea:\n  url: https://gitea.test\n  handle: bot\n  repositories: [team/svc]\n")
	loaded, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if !loaded.GitHub.SingleAccount || loaded.Gitea.SingleAccount {
		t.Fatalf("single_account github=%v gitea=%v", loaded.GitHub.SingleAccount, loaded.Gitea.SingleAccount)
	}
}

func TestLoadConfigReadsDefaultRepository(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	writeTestFile(t, path, "server:\n  default_repository: \" acme/app \"\ngithub:\n  handle: bot\n  repositories: [acme/app]\n")
	loaded, err := LoadConfig(path)
	if err != nil || loaded.Server.DefaultRepository != "acme/app" {
		t.Fatalf("default_repository = %q, err = %v", loaded.Server.DefaultRepository, err)
	}
	writeTestFile(t, path, "server:\n  default_repository: app\ngithub:\n  handle: bot\n  repositories: [acme/app]\n")
	if _, err := LoadConfig(path); err == nil || !strings.Contains(err.Error(), "server.default_repository") {
		t.Fatalf("err = %v", err)
	}
}

// installed is a lookPath that finds only the named programs.
func installed(names ...string) func(string) (string, error) {
	return func(name string) (string, error) {
		for _, found := range names {
			if found == name {
				return "/usr/bin/" + name, nil
			}
		}
		return "", os.ErrNotExist
	}
}

func TestAIHarnessAutoSelection(t *testing.T) {
	cases := []struct {
		name       string
		ai         AI
		installed  []string
		wantResult string
	}{
		{"codex first", AI{}, []string{"pi", "claude", "codex"}, "codex"},
		{"claude when codex is missing", AI{}, []string{"pi", "claude"}, "claude"},
		{"pi when only pi is installed", AI{}, []string{"pi"}, "pi"},
		{"codex is reported when nothing is installed", AI{}, nil, "codex"},
		{"an explicit harness wins", AI{Harness: "claude"}, []string{"codex"}, "claude"},
		{"an explicit harness is not checked", AI{Harness: "pi"}, nil, "pi"},
	}
	for _, tc := range cases {
		if got := tc.ai.EffectiveHarness(installed(tc.installed...)); got != tc.wantResult {
			t.Errorf("%s: EffectiveHarness = %q, want %q", tc.name, got, tc.wantResult)
		}
	}
}

func TestAISection(t *testing.T) {
	load := func(t *testing.T, ai string) (Config, error) {
		t.Helper()
		path := filepath.Join(t.TempDir(), "config.yaml")
		if err := os.WriteFile(path, []byte("server:\n  listen: 127.0.0.1:0\n"+ai), 0o600); err != nil {
			t.Fatal(err)
		}
		return LoadConfig(path)
	}
	loaded, err := load(t, "")
	if err != nil {
		t.Fatal(err)
	}
	if loaded.AI.EffectiveHarness(installed("codex")) != "codex" || loaded.AI.AnswerTimeout() != 15*time.Minute || loaded.AI.Model != "" {
		t.Errorf("defaults = %+v, want codex, 15m", loaded.AI)
	}
	loaded, err = load(t, "ai:\n  harness: claude\n  model: opus\n  timeout: 2m\n")
	if err != nil {
		t.Fatal(err)
	}
	if loaded.AI.EffectiveHarness(installed()) != "claude" || loaded.AI.Model != "opus" || loaded.AI.AnswerTimeout() != 2*time.Minute {
		t.Errorf("ai = %+v", loaded.AI)
	}
	for name, ai := range map[string]string{
		"an unknown harness":               "ai:\n  harness: nothing\n",
		"a timeout that is not a duration": "ai:\n  timeout: soon\n",
		"a zero timeout":                   "ai:\n  timeout: 0s\n",
		"a timeout over two hours":         "ai:\n  timeout: 3h\n",
		"an unknown key":                   "ai:\n  sandbox: off\n",
	} {
		if _, err := load(t, ai); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

func TestServerLanguage(t *testing.T) {
	for _, tc := range []struct{ yaml, want string }{
		{"server: {}\n", "ru"},
		{"server:\n  language: en\n", "en"},
		{"server:\n  language: \" ru \"\n", "ru"},
	} {
		path := filepath.Join(t.TempDir(), "config.yaml")
		if err := os.WriteFile(path, []byte(tc.yaml), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, err := LoadConfig(path)
		if err != nil {
			t.Fatalf("%q: %v", tc.yaml, err)
		}
		if got := cfg.Server.EffectiveLanguage(); got != tc.want {
			t.Errorf("%q: language = %q, want %q", tc.yaml, got, tc.want)
		}
	}
}
