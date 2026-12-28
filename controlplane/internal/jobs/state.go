package jobs

import (
	"encoding/json"
	"strings"

	"github.com/codedone-organization/m-factory/controlplane/tickets"
)

// Job states, as the Run API and MCP show them.
const (
	New       = "new"
	Queued    = "queued"
	Running   = "running"
	Waiting   = "waiting"
	Done      = "done"
	Failed    = "failed"
	Cancelled = "cancelled"
	// WaitingForCI and NeedsReview split done for a job whose pull request
	// is open: M-Factory merges it once checks pass, or it is held for a
	// person. Only the detailed state shows them.
	WaitingForCI = "waiting_for_ci"
	NeedsReview  = "needs_review"
)

// StateFunc maps a job and its runs to the state a view shows.
type StateFunc func(tickets.Ticket, []tickets.Run) string

// State maps a job to its Run API state. A job with an open pull request and
// nothing running is done. Its pull request's own state is pr_state.
func State(ticket tickets.Ticket, runs []tickets.Run) string {
	switch ticket.State {
	case tickets.StateNew:
		return New
	case tickets.StateWorking:
		for _, run := range runs {
			if run.Status == tickets.RunRunning {
				return Running
			}
		}
		return Queued
	case tickets.StateWaiting:
		return Waiting
	case tickets.StatePRReady, tickets.StateDone:
		return Done
	case tickets.StateCancelled:
		return Cancelled
	default:
		return Failed
	}
}

// DetailedState is State, with a pull-request-ready job that waits for CI
// to auto-merge (WaitingForCI) told apart from one held or left for review
// (NeedsReview).
func DetailedState(ticket tickets.Ticket, runs []tickets.Run) string {
	if ticket.State == tickets.StatePRReady {
		if IsWaitingForCI(ticket) {
			return WaitingForCI
		}
		return NeedsReview
	}
	return State(ticket, runs)
}

// IsWaitingForCI reports whether a pr_ready job waits on CI checks to
// auto-merge rather than being held for human review. A JSON-encoded
// ship.Watch with an empty or absent hold means M-Factory will merge once
// checks pass.
func IsWaitingForCI(ticket tickets.Ticket) bool {
	if ticket.State != tickets.StatePRReady {
		return false
	}
	raw := strings.TrimSpace(ticket.Shipping)
	if raw == "" || raw[0] != '{' {
		return false
	}
	var watch struct {
		Hold string `json:"hold"`
	}
	if err := json.Unmarshal([]byte(raw), &watch); err != nil {
		return false
	}
	return watch.Hold == ""
}
