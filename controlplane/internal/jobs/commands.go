package jobs

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/codedone-organization/m-factory/controlplane/factory"
	"github.com/codedone-organization/m-factory/controlplane/sources"
	"github.com/codedone-organization/m-factory/controlplane/tickets"
	"github.com/codedone-organization/m-factory/shared/protocol"
)

// MaxGateReasonBytes is the longest approval note or denial reason kept.
const MaxGateReasonBytes = protocol.MaxGateAnswerBytes

// Create takes a job from the web app or the API. created is false when the
// request's key names a job that exists, which it returns.
func (s *Service) Create(ctx context.Context, request sources.AssignRequest, by string) (ticket tickets.Ticket, created bool, err error) {
	return s.intake.Assign(ctx, request, by)
}

// Run starts a job from the Run API or MCP. created is false when the
// request's key names a job that exists, which it returns.
func (s *Service) Run(ctx context.Context, request sources.RunRequest, by string) (ticket tickets.Ticket, created bool, err error) {
	return s.intake.Run(ctx, request, by)
}

// RunAutomation starts a job from an automation now, with overrides.
func (s *Service) RunAutomation(ctx context.Context, name, by string, overrides sources.RunOverrides) (ticket tickets.Ticket, created bool, err error) {
	return s.schedule.RunNow(ctx, name, by, overrides)
}

// Edit changes a new job's prompt, which is only allowed before it starts.
func (s *Service) Edit(ctx context.Context, id, prompt string) (tickets.Ticket, error) {
	return s.intake.EditPrompt(ctx, id, prompt)
}

// Start starts a new job, so a runner takes it.
func (s *Service) Start(ctx context.Context, id, by string) (tickets.Ticket, error) {
	return s.store.StartTicket(ctx, id, by)
}

// Cancel ends an active job. Its pull request stays open.
func (s *Service) Cancel(ctx context.Context, id, by string) (tickets.Ticket, error) {
	ticket, err := s.store.Cancel(ctx, id, by)
	if err != nil {
		return tickets.Ticket{}, err
	}
	s.unpinThrough(ticket)
	return ticket, nil
}

// Rerun starts a new attempt of an ended job: from the start, or, with
// fromStep, from the checkpoint its latest run saved before that step.
func (s *Service) Rerun(ctx context.Context, id, by, fromStep string) (tickets.Ticket, error) {
	fromStep = strings.TrimSpace(fromStep)
	var ticket tickets.Ticket
	var err error
	if fromStep == "" {
		ticket, err = s.store.Rerun(ctx, id, by)
	} else {
		ticket, err = s.rerunFromStep(ctx, id, by, fromStep)
	}
	if err != nil {
		return tickets.Ticket{}, err
	}
	s.unpinBefore(ticket)
	return ticket, nil
}

func (s *Service) rerunFromStep(ctx context.Context, id, by, fromStep string) (tickets.Ticket, error) {
	existing, err := s.store.Ticket(ctx, id)
	if err != nil {
		return tickets.Ticket{}, err
	}
	if existing.State == tickets.StateWorking || existing.State == tickets.StateWaiting {
		return tickets.Ticket{}, tickets.ErrStillWorking
	}
	if existing.State == tickets.StateNew {
		return tickets.Ticket{}, tickets.ErrNotStarted
	}
	if preset, ok := s.pipeline(existing); ok {
		resumeIdx := stepIndex(preset, fromStep)
		if resumeIdx < 0 {
			return tickets.Ticket{}, invalid(fmt.Sprintf("step %q is not in pipeline %q", fromStep, existing.Agent))
		}
		checkoutIdx := stepIndex(preset, "checkout")
		if resumeIdx == 0 || (checkoutIdx >= 0 && resumeIdx <= checkoutIdx) {
			return tickets.Ticket{}, invalid(fmt.Sprintf("cannot resume from step %q; use a full rerun instead", fromStep))
		}
		// A job whose pull request is open resumes from the steward step on
		// its pushed branch: the steps before it already did their work.
		if fromStep == preset.StewardFrom && existing.PRNumber > 0 && existing.PRState != tickets.PRMerged && existing.PRState != tickets.PRClosed {
			return s.store.RerunFromStewardStep(ctx, id, by, fromStep)
		}
		_, checkpoint, err := s.store.LatestCheckpoint(ctx, id)
		if err != nil {
			return tickets.Ticket{}, err
		}
		if checkpoint.FailedStep != "" {
			if failedIdx := stepIndex(preset, checkpoint.FailedStep); failedIdx >= 0 && resumeIdx > failedIdx {
				return tickets.Ticket{}, invalid(fmt.Sprintf("cannot resume from step %q after failed step %q", fromStep, checkpoint.FailedStep))
			}
		}
	}
	return s.store.RerunFromStep(ctx, id, by, fromStep)
}

// Archive puts a finished job in the archive right away.
func (s *Service) Archive(ctx context.Context, id string) (tickets.Ticket, error) {
	return s.store.ArchiveTicket(ctx, id)
}

// Delete removes a job that is not working, and everything that belongs to
// it, for good.
func (s *Service) Delete(ctx context.Context, id string) error {
	if err := s.store.DeleteTicket(ctx, id); err != nil {
		return err
	}
	if s.engine != nil {
		s.engine.Unpin(id)
	}
	return nil
}

// SetTags replaces a job's tags, creating tags it names for the first time.
func (s *Service) SetTags(ctx context.Context, id string, names []string) ([]tickets.Tag, error) {
	return s.store.SetTicketTags(ctx, id, names)
}

// NormalizeGateReason trims an approval note or denial reason to valid UTF-8
// text without NUL bytes, of at most MaxGateReasonBytes.
func NormalizeGateReason(reason string) string {
	reason = strings.TrimSpace(reason)
	if !utf8.ValidString(reason) {
		reason = strings.TrimSpace(strings.ToValidUTF8(reason, ""))
	}
	reason = strings.ReplaceAll(reason, "\x00", "")
	return strings.TrimSpace(TruncateUTF8(reason, MaxGateReasonBytes))
}

// TruncateUTF8 cuts value to at most limit bytes without splitting a rune.
func TruncateUTF8(value string, limit int) string {
	if len(value) <= limit {
		return value
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(value[cut]) {
		cut--
	}
	return value[:cut]
}

// Approve approves the gate a job waits at, so the job resumes from the
// step after it.
func (s *Service) Approve(ctx context.Context, id, by, reason string) (tickets.Ticket, error) {
	reason = NormalizeGateReason(reason)
	existing, gate, err := s.waitingGate(ctx, id)
	if err != nil {
		return tickets.Ticket{}, err
	}
	preset, ok := s.pipeline(existing)
	if !ok {
		return tickets.Ticket{}, fmt.Errorf("%w: pipeline %q is no longer in the factory; cancel this job instead", ErrGateUnresumable, existing.Agent)
	}
	gateIdx := stepIndex(preset, gate)
	if gateIdx < 0 {
		return tickets.Ticket{}, fmt.Errorf("%w: gate step %q is no longer in pipeline %q; cancel this job instead", ErrGateUnresumable, gate, existing.Agent)
	}
	if preset.Steps[gateIdx].Gate == nil {
		return tickets.Ticket{}, fmt.Errorf("%w: step %q in pipeline %q is no longer a gate; cancel this job instead", ErrGateUnresumable, gate, existing.Agent)
	}
	if gateIdx+1 >= len(preset.Steps) {
		return tickets.Ticket{}, fmt.Errorf("%w: gate step %q has no following step in pipeline %q; cancel this job instead", ErrGateUnresumable, gate, existing.Agent)
	}
	ticket, err := s.store.ApproveGate(ctx, id, by, reason, gate, preset.Steps[gateIdx+1].Name)
	if err != nil {
		return tickets.Ticket{}, err
	}
	s.unpinBefore(ticket)
	return ticket, nil
}

// Deny denies the gate a job waits at, which cancels the job.
func (s *Service) Deny(ctx context.Context, id, by, reason string) (tickets.Ticket, error) {
	ticket, err := s.store.DenyGate(ctx, id, by, NormalizeGateReason(reason))
	if err != nil {
		return tickets.Ticket{}, err
	}
	s.unpinThrough(ticket)
	return ticket, nil
}

// Answer sends a person's answers to the questions of the gate a job waits
// at back to the gate's answer step, which runs again from the gate's
// checkpoint and brings the job back to the gate. comment is an optional note
// kept in the log with the answers.
func (s *Service) Answer(ctx context.Context, id, by string, answers []tickets.GateAnswer, comment string) (tickets.Ticket, error) {
	if len(answers) == 0 {
		return tickets.Ticket{}, fmt.Errorf("%w: answers are required", tickets.ErrInvalidAnswers)
	}
	if len(answers) > protocol.MaxGateQuestions {
		return tickets.Ticket{}, fmt.Errorf("%w: at most %d answers", tickets.ErrInvalidAnswers, protocol.MaxGateQuestions)
	}
	existing, gate, err := s.waitingGate(ctx, id)
	if err != nil {
		return tickets.Ticket{}, err
	}
	if len(existing.Gate.Questions) == 0 {
		return tickets.Ticket{}, tickets.ErrNoGateQuestions
	}
	answerStep, err := s.GateAnswerStep(existing)
	if err != nil {
		return tickets.Ticket{}, err
	}
	ticket, err := s.store.AnswerGateWithComment(ctx, id, by, gate, answerStep, answers, comment)
	if err != nil {
		return tickets.Ticket{}, err
	}
	s.unpinBefore(ticket)
	return ticket, nil
}

// Revise sends a job waiting at a gate back to the gate's answer step with a
// person's notes on what to rework.
func (s *Service) Revise(ctx context.Context, id, by, notes string) (tickets.Ticket, error) {
	existing, gate, err := s.waitingGate(ctx, id)
	if err != nil {
		return tickets.Ticket{}, err
	}
	answerStep, err := s.GateAnswerStep(existing)
	if err != nil {
		return tickets.Ticket{}, err
	}
	ticket, err := s.store.ReviseGate(ctx, id, by, gate, answerStep, notes)
	if err != nil {
		return tickets.Ticket{}, err
	}
	s.unpinBefore(ticket)
	return ticket, nil
}

// waitingGate loads a job that waits at a gate, and the gate's step.
func (s *Service) waitingGate(ctx context.Context, id string) (tickets.Ticket, string, error) {
	existing, err := s.store.Ticket(ctx, id)
	if err != nil {
		return tickets.Ticket{}, "", err
	}
	if existing.State != tickets.StateWaiting {
		return tickets.Ticket{}, "", tickets.ErrNotWaiting
	}
	if existing.Gate == nil || existing.Gate.Step == "" {
		return tickets.Ticket{}, "", fmt.Errorf("%w: ticket %q has no active gate step", ErrGateUnresumable, existing.ID)
	}
	return existing, existing.Gate.Step, nil
}

// GateAnswerStep is the step the gate a job waits at sends answers and rework
// notes back to, from the pipeline that governs the job.
func (s *Service) GateAnswerStep(existing tickets.Ticket) (string, error) {
	gate := existing.Gate.Step
	preset, ok := s.pipeline(existing)
	if !ok {
		return "", fmt.Errorf("%w: pipeline %q is no longer in the factory; cancel this job instead", ErrGateUnresumable, existing.Agent)
	}
	gateIdx := stepIndex(preset, gate)
	if gateIdx < 0 || preset.Steps[gateIdx].Gate == nil {
		return "", fmt.Errorf("%w: gate step %q is no longer in pipeline %q; approve, deny or cancel this job instead", ErrGateUnresumable, gate, existing.Agent)
	}
	answerStep := preset.Steps[gateIdx].Gate.AnswerStep
	if answerIdx := stepIndex(preset, answerStep); answerStep == "" || answerIdx < 0 || answerIdx >= gateIdx {
		return "", fmt.Errorf("%w: gate %q in pipeline %q no longer takes answers; approve, deny or cancel this job instead", ErrGateUnresumable, gate, existing.Agent)
	}
	return answerStep, nil
}

func stepIndex(preset factory.Preset, name string) int {
	for index, step := range preset.Steps {
		if step.Name == name {
			return index
		}
	}
	return -1
}
