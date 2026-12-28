package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/codedone-organization/m-factory/controlplane/tickets"
)

func writeConfigFile(t *testing.T, directory, name, body string) string {
	t.Helper()
	path := filepath.Join(directory, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func writeStartConfig(t *testing.T) string {
	t.Helper()
	directory := t.TempDir()
	writeConfigFile(t, directory, "factory/presets/default.yaml", "description: Test.\nsteps:\n  - name: work\n    run: \"true\"\n")
	return writeConfigFile(t, directory, "config.yaml", "server:\n  listen: 127.0.0.1:0\n  database: tickets.db\n  factory: factory\n\ngitea:\n  url: http://127.0.0.1:1\n  handle: m-factory-bot\n")
}

type cancelOnListen struct {
	mu     sync.Mutex
	body   bytes.Buffer
	cancel context.CancelFunc
}

func (w *cancelOnListen) Write(body []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.body.Write(body)
	if strings.Contains(w.body.String(), "listening on") {
		w.cancel()
	}
	return len(body), nil
}

func TestStartReportsListeningAfterBindAndStopsOnCancellation(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	stderr := &cancelOnListen{cancel: cancel}
	exitCode := Execute(ctx, []string{"start", "--config=" + writeStartConfig(t)}, strings.NewReader(""), &bytes.Buffer{}, stderr, "test")
	listening := regexp.MustCompile(`(?m)^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d\.\d{3}Z m-factory: control plane listening on http://127\.0\.0\.1:\d+$`)
	if exitCode != 0 || !listening.MatchString(stderr.body.String()) {
		t.Fatalf("exit code = %d, stderr = %q", exitCode, stderr.body.String())
	}
}

func runStartUntilListening(t *testing.T, configPath string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	stderr := &cancelOnListen{cancel: cancel}
	exitCode := Execute(ctx, []string{"start", "--config=" + configPath}, strings.NewReader(""), &bytes.Buffer{}, stderr, "test")
	if exitCode != 0 {
		t.Fatalf("start exit code = %d, stderr = %q", exitCode, stderr.body.String())
	}
	return stderr.body.String()
}

func TestStartStartupDiagnostics(t *testing.T) {
	t.Run("warns about missing operator token and missing Gitea token", func(t *testing.T) {
		t.Setenv("GITEA_TOKEN", "")
		logs := runStartUntilListening(t, writeStartConfig(t))
		for _, want := range []string{
			"control plane listening on http://127.0.0.1:",
			"m-factory token create <name>",
			"GITEA_TOKEN is not set",
		} {
			if !strings.Contains(logs, want) {
				t.Fatalf("logs missing %q:\n%s", want, logs)
			}
		}
	})

	t.Run("runner token and revoked operator token still hint to create operator token", func(t *testing.T) {
		t.Setenv("GITEA_TOKEN", "fixture")
		configPath := writeStartConfig(t)
		store, err := tickets.Open(filepath.Join(filepath.Dir(configPath), "tickets.db"))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.CreateToken(t.Context(), "local", tickets.RoleRunner); err != nil {
			t.Fatal(err)
		}
		if _, err := store.CreateToken(t.Context(), "old-op", tickets.RoleOperator); err != nil {
			t.Fatal(err)
		}
		if err := store.RevokeToken(t.Context(), "old-op"); err != nil {
			t.Fatal(err)
		}
		store.Close()

		logs := runStartUntilListening(t, configPath)
		if !strings.Contains(logs, "m-factory token create <name>") {
			t.Fatalf("expected missing operator token hint:\n%s", logs)
		}
		if strings.Contains(logs, "GITEA_TOKEN is not set") {
			t.Fatalf("unexpected Gitea token warning when GITEA_TOKEN is set:\n%s", logs)
		}
	})

	t.Run("active operator token and GITEA_TOKEN suppress hints", func(t *testing.T) {
		t.Setenv("GITEA_TOKEN", "fixture")
		configPath := writeStartConfig(t)
		store, err := tickets.Open(filepath.Join(filepath.Dir(configPath), "tickets.db"))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.CreateToken(t.Context(), "alice", tickets.RoleOperator); err != nil {
			t.Fatal(err)
		}
		store.Close()

		logs := runStartUntilListening(t, configPath)
		if strings.Contains(logs, "m-factory token create") {
			t.Fatalf("unexpected missing-token hint:\n%s", logs)
		}
		if strings.Contains(logs, "GITEA_TOKEN is not set") {
			t.Fatalf("unexpected Gitea token warning:\n%s", logs)
		}
	})

	t.Run("OAuth enabled suppresses missing operator token hint", func(t *testing.T) {
		t.Setenv("GITEA_TOKEN", "fixture")
		t.Setenv("GITEA_OAUTH_CLIENT_ID", "client-id")
		t.Setenv("GITEA_OAUTH_CLIENT_SECRET", "client-secret")
		directory := t.TempDir()
		writeConfigFile(t, directory, "factory/presets/default.yaml", "description: Test.\nsteps:\n  - name: work\n    run: \"true\"\n")
		configPath := writeConfigFile(t, directory, "config.yaml", "server:\n  listen: 127.0.0.1:0\n  public_url: http://127.0.0.1:7331\n  database: tickets.db\n  factory: factory\n\nauth:\n  gitea:\n    enabled: true\n\ngitea:\n  url: http://127.0.0.1:1\n  handle: m-factory-bot\n")

		logs := runStartUntilListening(t, configPath)
		if strings.Contains(logs, "m-factory token create") {
			t.Fatalf("unexpected missing-token hint when OAuth is enabled:\n%s", logs)
		}
	})
}

func TestStartRejectsInvalidFactory(t *testing.T) {
	directory := t.TempDir()
	path := writeConfigFile(t, directory, "config.yaml", "server:\n  factory: missing\n  database: tickets.db\n\ngitea:\n  url: http://127.0.0.1:1\n  handle: bot\n")
	var stderr bytes.Buffer
	if exitCode := Execute(t.Context(), []string{"start", "--config=" + path}, strings.NewReader(""), &bytes.Buffer{}, &stderr, "test"); exitCode != 2 || !strings.Contains(stderr.String(), "load factory") {
		t.Fatalf("exit code = %d, stderr = %q", exitCode, stderr.String())
	}
}
