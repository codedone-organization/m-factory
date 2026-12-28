package tickets

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/codedone-organization/m-factory/shared/protocol"
)

type edge struct{ from, to State }

// stateSetups bring a fresh ticket to each state through the store's own
// methods, so the table test starts from states real jobs reach.
func stateSetups() map[State]func(t *testing.T, store *Store, key string) Ticket {
	working := func(t *testing.T, store *Store, key string) Ticket { return createTicket(t, store, key) }
	endRun := func(t *testing.T, store *Store, ticket Ticket, transition Transition) Ticket {
		t.Helper()
		claim := claimRunOf(t, store, ticket)
		updated, moved, err := store.CompleteRun(t.Context(), RunCompletion{RunID: claim.Run.ID, Status: RunSucceeded}, func(Ticket, string) Transition { return transition })
		if err != nil || !moved {
			t.Fatalf("CompleteRun to %s = (%v, %v)", transition.State, moved, err)
		}
		return updated
	}
	return map[State]func(t *testing.T, store *Store, key string) Ticket{
		StateNew:     func(t *testing.T, store *Store, key string) Ticket { return createNewTicket(t, store, key) },
		StateWorking: working,
		StateWaiting: func(t *testing.T, store *Store, key string) Ticket {
			waiting, _ := pauseAtGate(t, store, createTicket(t, store, key), Gate{Step: "approve", Message: "Approve?"}, nil, true)
			return waiting
		},
		StatePRReady: func(t *testing.T, store *Store, key string) Ticket {
			return endRun(t, store, createTicket(t, store, key), Transition{State: StatePRReady, PRNumber: 7, Shipping: `{}`})
		},
		StateDone: func(t *testing.T, store *Store, key string) Ticket {
			return endRun(t, store, createTicket(t, store, key), Transition{State: StateDone})
		},
		StateFailed: func(t *testing.T, store *Store, key string) Ticket {
			return endRun(t, store, createTicket(t, store, key), Transition{State: StateFailed, PRNumber: 8})
		},
		StateCancelled: func(t *testing.T, store *Store, key string) Ticket {
			cancelled, err := store.Cancel(t.Context(), createTicket(t, store, key).ID, "alice")
			if err != nil {
				t.Fatal(err)
			}
			return cancelled
		},
	}
}

// claimRunOf queues and claims a run of ticket, whatever other runs wait.
func claimRunOf(t *testing.T, store *Store, ticket Ticket) *Claim {
	t.Helper()
	if _, err := store.QueueRun(t.Context(), ticket.ID, protocol.StepsHarness); err != nil {
		t.Fatal(err)
	}
	claim, err := store.ClaimRun(t.Context(), "runner-1", []string{protocol.StepsHarness}, store.now().Add(time.Hour), func(candidate Ticket) bool {
		return candidate.ID == ticket.ID
	})
	if err != nil || claim == nil {
		t.Fatalf("ClaimRun = (%+v, %v)", claim, err)
	}
	return claim
}

// openPR is the ticket as TicketsWithOpenPRs lists it, which the pull request
// watcher passes back to SetPRState and SetShipping.
func openPR(t *testing.T, store *Store, ticket Ticket) Ticket {
	t.Helper()
	listed, err := store.TicketsWithOpenPRs(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, candidate := range listed {
		if candidate.ID == ticket.ID {
			return candidate
		}
	}
	t.Fatalf("ticket %s has no open pull request", ticket.ID)
	return Ticket{}
}

// edgeMoves make each move of the state machine the way the product makes it.
func edgeMoves() map[edge]func(t *testing.T, store *Store, ticket Ticket) (Ticket, error) {
	completeAs := func(state State) func(t *testing.T, store *Store, ticket Ticket) (Ticket, error) {
		return func(t *testing.T, store *Store, ticket Ticket) (Ticket, error) {
			claim := claimRunOf(t, store, ticket)
			status := RunSucceeded
			if state == StateWorking {
				status = RunInterrupted
			}
			updated, _, err := store.CompleteRun(t.Context(), RunCompletion{RunID: claim.Run.ID, Status: status}, func(Ticket, string) Transition {
				return Transition{State: state, PRNumber: 9}
			})
			return updated, err
		}
	}
	cancel := func(t *testing.T, store *Store, ticket Ticket) (Ticket, error) {
		return store.Cancel(t.Context(), ticket.ID, "alice")
	}
	rerun := func(t *testing.T, store *Store, ticket Ticket) (Ticket, error) {
		return store.Rerun(t.Context(), ticket.ID, "alice")
	}
	merged := func(t *testing.T, store *Store, ticket Ticket) (Ticket, error) {
		updated, _, err := store.SetPRState(t.Context(), openPR(t, store, ticket), PRUpdate{Number: ticket.PRNumber, State: PRMerged, At: store.now()})
		return updated, err
	}
	return map[edge]func(t *testing.T, store *Store, ticket Ticket) (Ticket, error){
		{StateNew, StateWorking}: func(t *testing.T, store *Store, ticket Ticket) (Ticket, error) {
			return store.StartTicket(t.Context(), ticket.ID, "alice")
		},
		{StateNew, StateCancelled}:   cancel,
		{StateWorking, StateWorking}: completeAs(StateWorking),
		{StateWorking, StateWaiting}: completeAs(StateWaiting),
		{StateWorking, StatePRReady}: completeAs(StatePRReady),
		{StateWorking, StateDone}:    completeAs(StateDone),
		{StateWorking, StateFailed}: func(t *testing.T, store *Store, ticket Ticket) (Ticket, error) {
			updated, _, err := store.Apply(t.Context(), ticket.ID, StateWorking, Transition{State: StateFailed, Message: "Preset is gone."})
			return updated, err
		},
		{StateWorking, StateCancelled}: cancel,
		{StateWaiting, StateWorking}: func(t *testing.T, store *Store, ticket Ticket) (Ticket, error) {
			return store.ApproveGate(t.Context(), ticket.ID, "alice", "", "approve", "deploy")
		},
		{StateWaiting, StateCancelled}: func(t *testing.T, store *Store, ticket Ticket) (Ticket, error) {
			return store.DenyGate(t.Context(), ticket.ID, "alice", "")
		},
		{StatePRReady, StateWorking}: func(t *testing.T, store *Store, ticket Ticket) (Ticket, error) {
			updated, _, err := store.AddInput(t.Context(), ticket.ID, Input{Kind: EntryComment, Author: "bob", Body: "One more thing"})
			return updated, err
		},
		{StatePRReady, StateDone}: func(t *testing.T, store *Store, ticket Ticket) (Ticket, error) {
			updated, _, err := store.SetShipping(t.Context(), openPR(t, store, ticket), Shipped{Merged: true, At: store.now()})
			return updated, err
		},
		{StatePRReady, StateFailed}: func(t *testing.T, store *Store, ticket Ticket) (Ticket, error) {
			updated, _, err := store.SetShipping(t.Context(), openPR(t, store, ticket), Shipped{Failed: true})
			return updated, err
		},
		{StatePRReady, StateCancelled}: cancel,
		{StateDone, StateWorking}:      rerun,
		{StateFailed, StateWorking}:    rerun,
		{StateFailed, StateDone}:       merged,
		{StateCancelled, StateWorking}: rerun,
	}
}

// Every edge of the state machine is a move the product makes, and the store
// makes it on both backends.
func TestEveryAllowedTransitionIsMade(t *testing.T) {
	store := openStore(t)
	setups := stateSetups()
	moves := edgeMoves()
	for from, targets := range allowedTransitions {
		for _, to := range targets {
			move, ok := moves[edge{from, to}]
			if !ok {
				t.Errorf("%s -> %s is allowed but no test makes it", from, to)
				continue
			}
			t.Run(fmt.Sprintf("%s_to_%s", from, to), func(t *testing.T) {
				ticket := setups[from](t, store, fmt.Sprintf("edge:%s:%s", from, to))
				if ticket.State != from {
					t.Fatalf("setup left the ticket %s, want %s", ticket.State, from)
				}
				moved, err := move(t, store, ticket)
				if err != nil {
					t.Fatalf("move: %v", err)
				}
				if got := reload(t, store, ticket.ID); got.State != to || moved.State != to {
					t.Fatalf("state = %s (returned %s), want %s", got.State, moved.State, to)
				}
			})
		}
	}
	for move := range moves {
		if !CanTransition(move.from, move.to) {
			t.Errorf("the test makes %s -> %s, which the table does not allow", move.from, move.to)
		}
	}
}

// A move the table does not have fails inside the transaction and changes
// nothing, whichever state the job is in.
func TestForbiddenTransitionsFailAndChangeNothing(t *testing.T) {
	store := openStore(t)
	setups := stateSetups()
	for _, forbidden := range []edge{
		{StateNew, StateDone},
		{StateNew, StateWaiting},
		{StateWaiting, StateDone},
		{StateWaiting, StatePRReady},
		{StatePRReady, StateWaiting},
		{StatePRReady, StatePRReady},
		{StateDone, StateFailed},
		{StateDone, StateCancelled},
		{StateFailed, StateCancelled},
		{StateFailed, StateFailed},
		{StateCancelled, StateDone},
	} {
		t.Run(fmt.Sprintf("%s_to_%s", forbidden.from, forbidden.to), func(t *testing.T) {
			if CanTransition(forbidden.from, forbidden.to) {
				t.Fatalf("the table allows %s -> %s", forbidden.from, forbidden.to)
			}
			ticket := setups[forbidden.from](t, store, fmt.Sprintf("forbidden:%s:%s", forbidden.from, forbidden.to))
			before, err := store.Entries(t.Context(), ticket.ID)
			if err != nil {
				t.Fatal(err)
			}
			_, applied, err := store.Apply(t.Context(), ticket.ID, forbidden.from, Transition{State: forbidden.to, Message: "Should not be written."})
			if !errors.Is(err, ErrInvalidTransition) || applied {
				t.Fatalf("Apply = (%v, %v), want ErrInvalidTransition", applied, err)
			}
			got := reload(t, store, ticket.ID)
			if got.State != forbidden.from || !got.UpdatedAt.Equal(ticket.UpdatedAt) {
				t.Fatalf("ticket = %s at %v, want %s at %v", got.State, got.UpdatedAt, forbidden.from, ticket.UpdatedAt)
			}
			if after, err := store.Entries(t.Context(), ticket.ID); err != nil || len(after) != len(before) {
				t.Fatalf("entries = %d, %v; want %d", len(after), err, len(before))
			}
		})
	}
}

// A job that fails without a run, such as when its pipeline is gone, cancels
// the run it had queued, so no runner starts work for a failed job.
func TestApplyOutOfWorkingCancelsQueuedRuns(t *testing.T) {
	store := openStore(t)
	ticket := createTicket(t, store, "api:queued")
	run, err := store.QueueRun(t.Context(), ticket.ID, protocol.StepsHarness)
	if err != nil {
		t.Fatal(err)
	}
	if _, applied, err := store.Apply(t.Context(), ticket.ID, StateWorking, Transition{State: StateFailed, Message: "Preset is gone."}); err != nil || !applied {
		t.Fatalf("Apply = (%v, %v)", applied, err)
	}
	if got, err := store.Run(t.Context(), run.ID); err != nil || got.Status != RunCancelled || got.EndedAt == nil {
		t.Fatalf("run = %+v, %v; want cancelled", got, err)
	}
	if claim, err := store.ClaimRun(t.Context(), "runner-1", []string{protocol.StepsHarness}, store.now().Add(time.Hour), nil); err != nil || claim != nil {
		t.Fatalf("ClaimRun = (%+v, %v), want nothing to claim", claim, err)
	}
}

// ClaimRun checks the job under its lock: a run left queued on a job that is
// no longer working is cancelled, and the runner gets the next run instead.
func TestClaimRunCancelsARunWhoseJobLeftWorking(t *testing.T) {
	store := openStore(t)
	stale := createTicket(t, store, "api:stale")
	staleRun, err := store.QueueRun(t.Context(), stale.ID, protocol.StepsHarness)
	if err != nil {
		t.Fatal(err)
	}
	next := createTicket(t, store, "api:next")
	nextRun, err := store.QueueRun(t.Context(), next.ID, protocol.StepsHarness)
	if err != nil {
		t.Fatal(err)
	}
	// Only a write that bypassed the state machine can leave this behind,
	// such as a database from an older release.
	if _, err := store.q().ExecContext(t.Context(), `UPDATE tickets SET state=? WHERE id=?`, string(StateFailed), stale.ID); err != nil {
		t.Fatal(err)
	}
	claim, err := store.ClaimRun(t.Context(), "runner-1", []string{protocol.StepsHarness}, store.now().Add(time.Hour), nil)
	if err != nil || claim == nil || claim.Run.ID != nextRun.ID {
		t.Fatalf("ClaimRun = (%+v, %v), want run %s", claim, err, nextRun.ID)
	}
	if got, err := store.Run(t.Context(), staleRun.ID); err != nil || got.Status != RunCancelled {
		t.Fatalf("stale run = %+v, %v; want cancelled", got, err)
	}
}
