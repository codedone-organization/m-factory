package tickets

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/codedone-organization/m-factory/shared/protocol"
)

var bddQuestions = []protocol.GateQuestion{
	{ID: "Q-1", Question: "Which login methods?", Options: []string{"Password", "SSO"}},
	{ID: "Q-2", Question: "Lock accounts after failed attempts?"},
}

func TestAnswerGateSendsTheJobBackToTheAnswerStep(t *testing.T) {
	store := openStore(t)
	ctx := t.Context()
	now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	store.SetClock(func() time.Time { return now })
	ticket := createTicket(t, store, "api:answer")

	if _, err := store.AnswerGate(ctx, ticket.ID, "alice", "approve-bdd", "spec", nil); !errors.Is(err, ErrNotWaiting) {
		t.Fatalf("AnswerGate while working = %v, want ErrNotWaiting", err)
	}

	gate := Gate{Step: "approve-bdd", Message: "Approve?", Details: "spec", Questions: bddQuestions}
	paused, gateRun := pauseAtGate(t, store, ticket, gate, nil, true)
	for round := 1; round <= 2; round++ {
		if !reflect.DeepEqual(paused.Gate.Questions, bddQuestions) {
			t.Fatalf("round %d: questions = %+v", round, paused.Gate.Questions)
		}
		if err := store.MarkReported(ctx, ticket.ID, ReportGate); err != nil {
			t.Fatal(err)
		}

		for _, bad := range [][]GateAnswer{
			{{ID: "Q-1", Answer: "SSO"}},
			{{ID: "Q-1", Answer: "SSO"}, {ID: "Q-2", Answer: "   "}},
			{{ID: "Q-1", Answer: "SSO"}, {ID: "Q-2", Answer: "Yes"}, {ID: "Q-3", Answer: "?"}},
			{{ID: "Q-1", Answer: "SSO"}, {ID: "Q-1", Answer: "Password"}, {ID: "Q-2", Answer: "Yes"}},
			{{ID: "Q-1", Answer: strings.Repeat("a", protocol.MaxGateAnswerBytes+1)}, {ID: "Q-2", Answer: "Yes"}},
		} {
			if _, err := store.AnswerGate(ctx, ticket.ID, "alice", "approve-bdd", "spec", bad); !errors.Is(err, ErrInvalidAnswers) {
				t.Fatalf("round %d: AnswerGate(%+v) = %v, want ErrInvalidAnswers", round, bad, err)
			}
		}
		if _, err := store.AnswerGate(ctx, ticket.ID, "alice", "approve-bdd", " ", []GateAnswer{{ID: "Q-1", Answer: "SSO"}, {ID: "Q-2", Answer: "Yes"}}); !errors.Is(err, ErrInvalidResumeStep) {
			t.Fatalf("AnswerGate without a step = %v", err)
		}
		if got := reload(t, store, ticket.ID); got.State != StateWaiting {
			t.Fatalf("a refused answer moved the job to %s", got.State)
		}

		now = now.Add(time.Minute)
		answered, err := store.AnswerGate(ctx, ticket.ID, "alice", "approve-bdd", "spec", []GateAnswer{{ID: " Q-2 ", Answer: " Yes, after 5\n"}, {ID: "Q-1", Answer: "SSO"}})
		if err != nil {
			t.Fatalf("round %d: AnswerGate: %v", round, err)
		}
		if answered.State != StateWorking || answered.Gate == nil || answered.Gate.Decision != GateDecisionAnswered || answered.Gate.DecidedBy != "alice" || answered.Gate.DecidedAt == nil {
			t.Fatalf("round %d: answered = %+v", round, answered)
		}
		if answered.Gate.Step != "" || answered.Gate.Details != "" || answered.Gate.Questions != nil || answered.Gate.WaitingSince != nil {
			t.Fatalf("round %d: gate not cleared: %+v", round, answered.Gate)
		}
		entries, err := store.Entries(ctx, ticket.ID)
		if err != nil {
			t.Fatal(err)
		}
		last := entries[len(entries)-1]
		want := "Ответы на вопросы gate \"approve-bdd\":\n\nQ-1. Which login methods?\nВарианты: Password; SSO\nОтвет: SSO\n\nQ-2. Lock accounts after failed attempts?\nОтвет: Yes, after 5"
		if last.Kind != EntryComment || last.Author != "alice" || last.Body != want {
			t.Fatalf("round %d: last entry = %+v", round, last)
		}
		if !strings.Contains(RenderLog(entries), "Ответ: SSO") {
			t.Fatal("the answers are not in the next run's prompt")
		}
		if turns, err := store.TurnsSinceHuman(ctx, ticket.ID); err != nil || turns != 0 {
			t.Fatalf("TurnsSinceHuman = (%d, %v)", turns, err)
		}
		var reports int
		if err := store.q().QueryRowContext(ctx, `SELECT COUNT(*) FROM tracker_reports WHERE ticket_id=? AND kind=?`, ticket.ID, ReportGate).Scan(&reports); err != nil || reports != 0 {
			t.Fatalf("gate reports kept = (%d, %v); the next gate must report again", reports, err)
		}
		next, err := store.QueueRun(ctx, ticket.ID, protocol.StepsHarness)
		if err != nil {
			t.Fatal(err)
		}
		if next.ResumeFromStep != "spec" || next.CheckpointRunID != gateRun.ID {
			t.Fatalf("round %d: next run = %+v, want resume spec/%s", round, next, gateRun.ID)
		}
		// The answer step runs again and the job comes back to the gate.
		paused, gateRun = waitAgainAtGate(t, store, ticket, next, gate)
	}
}

func waitAgainAtGate(t *testing.T, store *Store, ticket Ticket, run Run, gate Gate) (Ticket, Run) {
	t.Helper()
	claim, err := store.ClaimRun(t.Context(), "runner-1", []string{protocol.StepsHarness}, store.now().Add(time.Hour), func(cand Ticket) bool {
		return cand.ID == ticket.ID
	})
	if err != nil || claim == nil || claim.Run.ID != run.ID {
		t.Fatalf("ClaimRun = (%+v, %v)", claim, err)
	}
	updated, transitioned, err := store.CompleteRun(t.Context(), RunCompletion{
		RunID:      run.ID,
		Status:     RunWaiting,
		Checkpoint: &protocol.Checkpoint{FailedStep: gate.Step, HeadSHA: "cafe", Patch: []byte("patch 2")},
	}, func(Ticket, string) Transition {
		g := gate
		return Transition{State: StateWaiting, Gate: &g}
	})
	if err != nil || !transitioned || updated.State != StateWaiting {
		t.Fatalf("CompleteRun(RunWaiting) = (%+v, %v, %v)", updated, transitioned, err)
	}
	return updated, run
}

func TestAnswerGateNeedsQuestionsAndACheckpoint(t *testing.T) {
	store := openStore(t)
	ctx := t.Context()
	answers := []GateAnswer{{ID: "Q-1", Answer: "SSO"}, {ID: "Q-2", Answer: "Yes"}}

	plain := createTicket(t, store, "api:answer-plain")
	pauseAtGate(t, store, plain, Gate{Step: "approve-bdd", Message: "Approve?"}, nil, true)
	if _, err := store.AnswerGate(ctx, plain.ID, "alice", "approve-bdd", "spec", answers); !errors.Is(err, ErrNoGateQuestions) {
		t.Fatalf("AnswerGate without questions = %v, want ErrNoGateQuestions", err)
	}

	noCheckpoint := createTicket(t, store, "api:answer-no-cp")
	pauseAtGate(t, store, noCheckpoint, Gate{Step: "approve-bdd", Message: "Approve?", Questions: bddQuestions}, nil, false)
	if _, err := store.AnswerGate(ctx, noCheckpoint.ID, "alice", "approve-bdd", "spec", answers); !errors.Is(err, ErrNoCheckpoint) {
		t.Fatalf("AnswerGate without checkpoint = %v, want ErrNoCheckpoint", err)
	}
	if got := reload(t, store, noCheckpoint.ID); got.State != StateWaiting || len(got.Gate.Questions) != 2 {
		t.Fatalf("ticket changed on a failed answer: %+v", got)
	}

	// Approving or denying a gate with questions clears them too.
	approved, err := store.ApproveGate(ctx, plain.ID, "alice", "", "approve-bdd", "develop")
	if err != nil || approved.Gate.Questions != nil {
		t.Fatalf("approved = %+v, %v", approved, err)
	}
	denied := createTicket(t, store, "api:answer-deny")
	pauseAtGate(t, store, denied, Gate{Step: "approve-bdd", Message: "Approve?", Questions: bddQuestions}, nil, true)
	if got, err := store.DenyGate(ctx, denied.ID, "alice", ""); err != nil || got.Gate.Questions != nil {
		t.Fatalf("denied = %+v, %v", got, err)
	}
}

// A database from before gate questions opens with no questions on its
// waiting gates, and keeps the questions of gates that wait after.
func TestOpenAddsGateQuestionsToAnOlderDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tickets.db")
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	old := createTicket(t, store, "api:old-gate")
	pauseAtGate(t, store, old, Gate{Step: "approve-spec", Message: "Build?", Details: "spec"}, nil, true)
	store.Close()

	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`ALTER TABLE tickets DROP COLUMN gate_questions; ` + forgetSchemaVersion); err != nil {
		t.Fatal(err)
	}
	db.Close()

	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	got, err := reopened.Ticket(context.Background(), old.ID)
	if err != nil || got.State != StateWaiting || got.Gate == nil || got.Gate.Details != "spec" || got.Gate.Questions != nil {
		t.Fatalf("old ticket = %+v, %v", got, err)
	}
	asking := createTicket(t, reopened, "api:new-gate")
	if paused, _ := pauseAtGate(t, reopened, asking, Gate{Step: "approve-bdd", Message: "Approve?", Questions: bddQuestions}, nil, true); !reflect.DeepEqual(paused.Gate.Questions, bddQuestions) {
		t.Fatalf("questions = %+v", paused.Gate.Questions)
	}
}
