package tickets

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"
)

// State is where a job is in its life. It is stored in tickets.state and is
// the same string in the API.
type State string

const (
	// StateNew is a job that was created but not started: no runner takes it
	// until a person starts it, and its prompt can still be edited.
	StateNew State = "new"
	// StateWorking has a run queued or running, or is about to get one.
	StateWorking State = "working"
	// StateWaiting stopped at an approval gate with a saved checkpoint.
	StateWaiting State = "waiting"
	// StatePRReady has an open pull request and no active run.
	StatePRReady State = "pr_ready"
	// StateDone finished, with no open pull request.
	StateDone State = "done"
	// StateFailed stopped on an error. Its pull request, if any, stays open.
	StateFailed State = "failed"
	// StateCancelled was cancelled or denied by a person, or its gate timed out.
	StateCancelled State = "cancelled"
)

// States are every job state, in the order a job usually moves through them.
var States = []State{StateNew, StateWorking, StateWaiting, StatePRReady, StateDone, StateFailed, StateCancelled}

// allowedTransitions is the job state machine: every move of tickets.state the
// store makes, keyed by the state a job leaves. Store methods keep their own
// preconditions (who may move a job, and when); this table is the outer bound
// that setState enforces on every write, so a new code path cannot move a job
// along an edge nobody designed.
var allowedTransitions = map[State][]State{
	StateNew: {
		StateWorking,   // StartTicket
		StateCancelled, // Cancel
	},
	StateWorking: {
		StateWorking,   // CompleteRun: the runner was lost, so the job runs again
		StateWaiting,   // CompleteRun: the run stopped at an approval gate
		StatePRReady,   // CompleteRun: the run left a pull request open
		StateDone,      // CompleteRun: finished, or merged its own pull request
		StateFailed,    // CompleteRun or Apply: a step failed, the pipeline is gone, or the runner was lost three times
		StateCancelled, // Cancel
	},
	StateWaiting: {
		StateWorking,   // ApproveGate, AnswerGate, ReviseGate
		StateCancelled, // DenyGate, ExpireGates, Cancel
	},
	StatePRReady: {
		StateWorking,   // AddInput, StewardRequeue, Rerun, Reply
		StateDone,      // SetPRState or SetShipping: the pull request merged or closed
		StateFailed,    // SetShipping: a check failed
		StateCancelled, // Cancel
	},
	StateDone: {
		StateWorking, // Rerun, Reply
	},
	StateFailed: {
		StateWorking, // Rerun, RerunFromStep, Reply
		StateDone,    // SetPRState: its pull request merged
	},
	StateCancelled: {
		StateWorking, // Rerun, Reply
	},
}

// CanTransition reports whether the state machine lets a job move from one
// state to another.
func CanTransition(from, to State) bool {
	return slices.Contains(allowedTransitions[from], to)
}

// ErrInvalidTransition means a write would move a job along an edge the state
// machine does not have. It is a bug in the caller, never a user error.
var ErrInvalidTransition = errors.New("invalid job state transition")

// errStateChanged means the job left the state a write expected. Callers hold
// the ticket's row lock, so it is a bug in the caller too.
var errStateChanged = errors.New("job state changed under a write")

// setState moves ticket to state to, with extra column assignments set (for
// example "shipping=NULL,pr_state=?") and their args, and stamps updated_at.
// It is the only code that writes tickets.state outside migrations. It checks
// the move against allowedTransitions and guards the write with the state the
// caller read, so it never moves a job that changed in between. A job that
// leaves working also has its queued runs cancelled: no runner may start work
// for a job that is no longer working.
func setState(ctx context.Context, q querier, ticket Ticket, to State, now time.Time, set string, args ...any) error {
	if !CanTransition(ticket.State, to) {
		return fmt.Errorf("%w: job %s from %s to %s", ErrInvalidTransition, ticket.ID, ticket.State, to)
	}
	query := `UPDATE tickets SET state=?`
	if set != "" {
		query += `,` + set
	}
	query += `,updated_at=? WHERE id=? AND state=?`
	arguments := make([]any, 0, len(args)+4)
	arguments = append(arguments, string(to))
	arguments = append(arguments, args...)
	arguments = append(arguments, stamp(now), ticket.ID, string(ticket.State))
	result, err := q.ExecContext(ctx, query, arguments...)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected != 1 {
		return fmt.Errorf("%w: job %s is no longer %s", errStateChanged, ticket.ID, ticket.State)
	}
	if ticket.State == StateWorking && to != StateWorking {
		return cancelQueuedRuns(ctx, q, ticket.ID, now)
	}
	return nil
}
