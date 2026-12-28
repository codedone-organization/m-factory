// Package jobs runs the commands and queries on jobs that every transport of
// the control plane offers: the web app's REST API, the Run API and MCP. It
// knows nothing of HTTP. Transports parse a request, authorize the caller,
// call the Service and render what it returns.
//
// The Service is the only place that keeps the engine's reload pins coherent
// after a job changes, and the only place that checks a gate against the
// pipeline that governs the job.
package jobs

import (
	"errors"

	"github.com/codedone-organization/m-factory/controlplane/engine"
	"github.com/codedone-organization/m-factory/controlplane/factory"
	"github.com/codedone-organization/m-factory/controlplane/sources"
	"github.com/codedone-organization/m-factory/controlplane/tickets"
)

// ErrGateUnresumable says the pipeline no longer has the gate a job waits at,
// or the step the gate goes on to, so the job can only be cancelled (or
// approved or denied, for answers and rework).
var ErrGateUnresumable = errors.New("gate cannot be resumed")

// ErrInvalid marks a request the Service refuses because of what it asks for,
// such as a rerun from a step the pipeline does not have.
var ErrInvalid = errors.New("invalid request")

// invalidError is an ErrInvalid whose text is only its own message.
type invalidError struct{ message string }

func (e invalidError) Error() string { return e.message }
func (e invalidError) Unwrap() error { return ErrInvalid }

func invalid(message string) error { return invalidError{message: message} }

// Service runs job commands and queries for every transport.
type Service struct {
	store  *tickets.Store
	engine *engine.Engine
	intake *sources.Intake
	// schedule runs automations now.
	schedule *sources.Schedule
	// factory is the factory the control plane serves now. It changes on
	// reload.
	factory func() *factory.Factory
}

// NewService makes a Service. engine may be nil, when nothing pins jobs to a
// factory from before a reload.
func NewService(store *tickets.Store, eng *engine.Engine, intake *sources.Intake, schedule *sources.Schedule, current func() *factory.Factory) *Service {
	return &Service{store: store, engine: eng, intake: intake, schedule: schedule, factory: current}
}

// FactoryFor returns the factory that governs a job: the factory it was
// pinned to at a reload while it is still working in that generation, or the
// current factory otherwise.
func (s *Service) FactoryFor(ticket tickets.Ticket) *factory.Factory {
	if s.engine != nil && ticket.State == tickets.StateWorking {
		if pinned := s.engine.PinnedFactory(ticket.ID, ticket.UpdatedAt); pinned != nil {
			return pinned
		}
	}
	if s.factory == nil {
		return nil
	}
	return s.factory()
}

// pipeline is the pipeline that governs a job, if its factory still has it.
func (s *Service) pipeline(ticket tickets.Ticket) (factory.Preset, bool) {
	loaded := s.FactoryFor(ticket)
	if loaded == nil {
		return factory.Preset{}, false
	}
	return loaded.Preset(ticket.Agent)
}

// A job that changed starts a new generation. These drop the engine's reload
// pin of the generation it left, so the job runs with the current factory.

// unpinBefore drops a pin older than the job's new generation, after a
// command that sends the job back to work.
func (s *Service) unpinBefore(ticket tickets.Ticket) {
	if s.engine != nil {
		s.engine.UnpinBefore(ticket.ID, ticket.UpdatedAt)
	}
}

// unpinThrough drops a pin up to and including the job's new generation,
// after a command that ends the job.
func (s *Service) unpinThrough(ticket tickets.Ticket) {
	if s.engine != nil {
		s.engine.UnpinThrough(ticket.ID, ticket.UpdatedAt)
	}
}
