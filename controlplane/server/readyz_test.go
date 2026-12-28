package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestReadyzIsOpenAndReportsTheDatabase(t *testing.T) {
	f := newFixture(t)
	response, body := f.call(t, http.MethodGet, "/readyz", "", nil)
	var answer struct {
		Ready    bool   `json:"ready"`
		Database string `json:"database"`
		Leader   bool   `json:"leader"`
	}
	if err := json.Unmarshal(body, &answer); err != nil {
		t.Fatalf("readyz body %s: %v", body, err)
	}
	if response.StatusCode != http.StatusOK || !answer.Ready || answer.Database != "ok" || answer.Leader {
		t.Fatalf("readyz = %d: %s", response.StatusCode, body)
	}
}

func TestReadyzFailsWithAFixWhenTheDatabaseIsDown(t *testing.T) {
	f := newFixture(t)
	log := &syncBuffer{}
	f.server.log = log
	if err := f.store.Close(); err != nil {
		t.Fatal(err)
	}
	f.call(t, http.MethodGet, "/readyz", "", nil)
	response, body := f.call(t, http.MethodGet, "/readyz", "", nil)
	if got := strings.Count(log.String(), "readyz: not ready"); got != 1 {
		t.Fatalf("two failed probes logged %d times, want once:\n%s", got, log.String())
	}
	var answer struct {
		Ready    bool   `json:"ready"`
		Database string `json:"database"`
		Error    string `json:"error"`
		Fix      string `json:"fix"`
	}
	if err := json.Unmarshal(body, &answer); err != nil {
		t.Fatalf("readyz body %s: %v", body, err)
	}
	if response.StatusCode != http.StatusServiceUnavailable || answer.Ready || answer.Database != "unreachable" || answer.Error == "" || !strings.Contains(answer.Fix, "server.database") {
		t.Fatalf("readyz = %d: %s", response.StatusCode, body)
	}
	// The driver's error can name the database host and user; it stays in the log.
	if strings.Contains(string(body), "sql:") || strings.Contains(string(body), "closed") {
		t.Fatalf("readyz leaks the driver's error: %s", body)
	}
	// Liveness does not depend on the database.
	if response, body := f.call(t, http.MethodGet, "/healthz", "", nil); response.StatusCode != http.StatusOK {
		t.Fatalf("healthz with the database down = %d: %s", response.StatusCode, body)
	}
}

func TestDatabaseFixNamesTheBackend(t *testing.T) {
	if fix := databaseFix("postgres://u:secret@db.internal/m"); !strings.Contains(fix, "DATABASE_URL") || strings.Contains(fix, "secret") || strings.Contains(fix, "db.internal") {
		t.Fatalf("postgres fix = %q", fix)
	}
	if fix := databaseFix("/var/lib/m-factory/tickets.db"); !strings.Contains(fix, "SQLite") || strings.Contains(fix, "/var/lib") {
		t.Fatalf("sqlite fix = %q", fix)
	}
}
