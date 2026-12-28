package tickets

import (
	"testing"
)

func TestCountsGroupsJobsByStateAndCountsQueuedAndRunningRuns(t *testing.T) {
	store := openStore(t)
	empty, err := store.Counts(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(empty.Jobs) != 0 || empty.QueuedRuns != 0 || empty.ActiveRuns != 0 {
		t.Fatalf("empty store counts = %+v", empty)
	}

	running := createTicket(t, store, "running")
	claimRun(t, store, running)
	queued := createTicket(t, store, "queued")
	if _, err := store.QueueRun(t.Context(), queued.ID, "claude"); err != nil {
		t.Fatal(err)
	}
	createTicket(t, store, "idle")

	counts, err := store.Counts(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if counts.Jobs[StateWorking] != 3 || len(counts.Jobs) != 1 {
		t.Fatalf("jobs by state = %v, want 3 working", counts.Jobs)
	}
	if counts.QueuedRuns != 1 || counts.ActiveRuns != 1 {
		t.Fatalf("queued = %d active = %d, want 1 and 1", counts.QueuedRuns, counts.ActiveRuns)
	}
}

func TestPingAnswersUntilTheStoreCloses(t *testing.T) {
	store := openStore(t)
	if err := store.Ping(t.Context()); err != nil {
		t.Fatalf("Ping on an open store: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	if err := store.Ping(t.Context()); err == nil {
		t.Fatal("Ping on a closed store succeeded")
	}
}
