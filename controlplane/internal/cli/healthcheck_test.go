package cli

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHealthcheckExitsZeroWhenReadyAndOneWithTheReasonWhenNot(t *testing.T) {
	ready := true
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/readyz" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if ready {
			_, _ = w.Write([]byte(`{"ready":true}`))
			return
		}
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"ready":false,"error":"the database did not answer a query","fix":"check server.database"}`))
	}))
	defer server.Close()

	var stdout, stderr bytes.Buffer
	if code := Execute(t.Context(), []string{"healthcheck", "--url", server.URL}, strings.NewReader(""), &stdout, &stderr, "test"); code != 0 || !strings.Contains(stdout.String(), "ready") {
		t.Fatalf("ready: exit %d, stdout %q, stderr %q", code, stdout.String(), stderr.String())
	}
	ready = false
	stdout.Reset()
	if code := Execute(t.Context(), []string{"healthcheck", "--url", server.URL}, strings.NewReader(""), &stdout, &stderr, "test"); code != 1 ||
		!strings.Contains(stderr.String(), "the database did not answer a query") || !strings.Contains(stderr.String(), "check server.database") {
		t.Fatalf("not ready: exit %d, stderr %q", code, stderr.String())
	}
}

func TestHealthcheckFindsTheControlPlaneFromServerListen(t *testing.T) {
	t.Setenv("M_FACTORY_URL", "")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"ready":true}`))
	}))
	defer server.Close()
	directory := t.TempDir()
	path := filepath.Join(directory, "config.yaml")
	listen := strings.TrimPrefix(server.URL, "http://")
	body := "server:\n  listen: " + listen + "\n  database: " + filepath.Join(directory, "tickets.db") + "\ngitea:\n  url: https://gitea.example.com\n  handle: m-factory-bot\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if code := Execute(t.Context(), []string{"healthcheck", "--config", path}, strings.NewReader(""), &stdout, &stderr, "test"); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr.String())
	}
	if code := Execute(t.Context(), []string{"healthcheck", "--config", filepath.Join(directory, "missing.yaml")}, strings.NewReader(""), &stdout, &stderr, "test"); code != 1 || !strings.Contains(stderr.String(), "--url") {
		t.Fatalf("missing config: exit %d, stderr %q", code, stderr.String())
	}
}
