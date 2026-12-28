package engine

import (
	"bytes"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/codedone-organization/m-factory/controlplane/tickets"
	"github.com/codedone-organization/m-factory/shared/metrics"
)

func TestTicksBackOffWhileTheDatabaseIsUnreachable(t *testing.T) {
	e := newEngine(t)
	log := &bytes.Buffer{}
	e.Log = log
	now := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	e.now = func() time.Time { return now }
	if err := e.Store.Close(); err != nil {
		t.Fatal(err)
	}
	errorsBefore := metrics.EngineTickErrors.Value()

	var waits []time.Duration
	for range 7 {
		err := e.Tick(t.Context())
		if err == nil {
			t.Fatal("a tick on a closed database succeeded")
		}
		waits = append(waits, e.afterTick(t.Context(), err))
		now = now.Add(waits[len(waits)-1])
	}
	want := []time.Duration{2 * time.Second, 4 * time.Second, 8 * time.Second, 16 * time.Second, 30 * time.Second, 30 * time.Second, 30 * time.Second}
	if !slices.Equal(waits, want) {
		t.Fatalf("waits = %v, want %v", waits, want)
	}
	if got := metrics.EngineTickErrors.Value() - errorsBefore; got < 7 {
		t.Fatalf("m_factory_engine_tick_errors_total grew by %d, want at least 7", got)
	}
	if got := strings.Count(log.String(), "database is unreachable since 2026-12-01T09:00:00Z"); got != 1 {
		t.Fatalf("outage logged %d times in its first two minutes, want once:\n%s", got, log)
	}
	if !strings.Contains(log.String(), "DATABASE_URL") {
		t.Fatalf("the outage log does not say what to check:\n%s", log)
	}

	// An outage that goes on is logged again now and then, with when it began.
	now = now.Add(outageLogInterval)
	e.afterTick(t.Context(), errors.New("database is closed"))
	if got := strings.Count(log.String(), "database is unreachable since 2026-12-01T09:00:00Z"); got != 2 {
		t.Fatalf("outage logged %d times after %s, want twice:\n%s", got, outageLogInterval, log)
	}

	// Once the database answers, ticks come every second again.
	store, err := tickets.Open(filepath.Join(t.TempDir(), "tickets.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	e.Store = store
	if wait := e.afterTick(t.Context(), e.Tick(t.Context())); wait != tickInterval {
		t.Fatalf("wait after the database came back = %s, want %s", wait, tickInterval)
	}
	if !strings.Contains(log.String(), "the database answers again after") {
		t.Fatalf("recovery not logged:\n%s", log)
	}
	if wait := e.afterTick(t.Context(), errors.New("ticket t_1: boom")); wait != tickInterval {
		t.Fatalf("a failure with the database up waits %s, want %s", wait, tickInterval)
	}
	if !strings.Contains(log.String(), "m-factory: engine: ticket t_1: boom") {
		t.Fatalf("a failure with the database up is not logged:\n%s", log)
	}
}
