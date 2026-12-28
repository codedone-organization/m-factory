package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/codedone-organization/m-factory/controlplane/factory"
	"github.com/codedone-organization/m-factory/controlplane/internal/jobs"
	"github.com/codedone-organization/m-factory/controlplane/tickets"
	"github.com/codedone-organization/m-factory/shared/protocol"
)

var bddQuestions = []protocol.GateQuestion{
	{ID: "Q-1", Question: "Which login methods?", Options: []string{"Password", "SSO"}},
	{ID: "Q-2", Question: "Lock accounts after failed attempts?"},
}

func questionsFactory() *factory.Factory {
	return &factory.Factory{
		Presets: map[string]factory.Preset{
			"default": {
				Name: "default",
				Steps: []protocol.Step{
					{Name: "checkout", Run: "true"},
					{Name: "spec", Run: "true"},
					{Name: "approve-bdd", Gate: &protocol.Gate{Message: "Approve the scenarios?", Details: "spec.md", Questions: "questions.json", AnswerStep: "spec"}},
					{Name: "develop", Run: "true"},
				},
			},
		},
		Files: map[string]string{},
	}
}

// pauseAtQuestionsGate runs a job to the approve-bdd gate with questions. A
// job already queued (after an answer) is assigned instead of a new one.
func pauseAtQuestionsGate(t *testing.T, f *fixture, id string, questions []protocol.GateQuestion) tickets.Ticket {
	t.Helper()
	if _, err := f.store.QueueRun(t.Context(), id, protocol.StepsHarness); err != nil && !strings.Contains(err.Error(), "UNIQUE") {
		t.Fatal(err)
	}
	runReq, err := f.server.engine.Assign(t.Context(), "runner-1", []string{protocol.StepsHarness}, nil, false)
	if err != nil || runReq == nil || runReq.TicketID != id {
		t.Fatalf("assign = %+v (want ticket %s), err = %v", runReq, id, err)
	}
	completion := protocol.Completion{
		State:         tickets.RunWaiting,
		GateStep:      "approve-bdd",
		GateDetails:   "Feature: login",
		GateQuestions: questions,
		Checkpoint:    &protocol.Checkpoint{FailedStep: "approve-bdd", HeadSHA: "1111111", Patch: []byte("spec-patch")},
		Stages: []protocol.StageResult{
			{Name: "checkout", Kind: "step", State: "succeeded"},
			{Name: "spec", Kind: "step", State: "succeeded"},
			{Name: "approve-bdd", Kind: "gate", State: protocol.StageWaiting},
			{Name: "develop", Kind: "step", State: protocol.StageSkipped},
		},
	}
	if resp, body := f.call(t, http.MethodPost, "/api/v1/runs/"+runReq.RunID+"/complete", f.token, completion); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("complete waiting status = %d: %s", resp.StatusCode, body)
	}
	ticket, err := f.store.Ticket(t.Context(), id)
	if err != nil || ticket.State != tickets.StateWaiting {
		t.Fatalf("ticket = %+v, %v", ticket, err)
	}
	return ticket
}

func TestGateAnswerHTTP(t *testing.T) {
	f := newFixture(t)
	var auditBuf bytes.Buffer
	f.server.auditLog = newAuditLogger(&auditBuf)
	loaded := questionsFactory()
	f.server.factory = loaded
	f.server.engine.Factory = loaded
	answers := map[string]any{"answers": []map[string]string{{"id": "Q-1", "answer": "SSO"}, {"id": "Q-2", "answer": "Yes, after 5"}}}
	answer := func(id string, body any) (*http.Response, []byte) {
		return f.call(t, http.MethodPost, "/api/v1/tickets/"+id+"/answer", f.token, body)
	}

	job := f.run(t, "answer-job")
	if resp, body := answer(job.ID, answers); resp.StatusCode != http.StatusConflict {
		t.Fatalf("answer on a working job = %d: %s, want 409", resp.StatusCode, body)
	}
	if resp, body := answer("t_missing", answers); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("answer on a missing job = %d: %s, want 404", resp.StatusCode, body)
	}

	waiting := pauseAtQuestionsGate(t, f, job.ID, bddQuestions)
	if !reflect.DeepEqual(waiting.Gate.Questions, bddQuestions) {
		t.Fatalf("stored questions = %+v", waiting.Gate.Questions)
	}
	resp, body := f.call(t, http.MethodGet, "/api/v1/tickets/"+job.ID, f.token, nil)
	var detail struct {
		Ticket struct {
			Gate struct {
				Questions []protocol.GateQuestion `json:"questions"`
			} `json:"gate"`
		} `json:"ticket"`
	}
	if err := json.Unmarshal(body, &detail); err != nil || resp.StatusCode != http.StatusOK || !reflect.DeepEqual(detail.Ticket.Gate.Questions, bddQuestions) {
		t.Fatalf("ticket API = %d: %s", resp.StatusCode, body)
	}

	for _, tc := range []struct {
		name string
		body any
		want string
	}{
		{"no answers", map[string]any{}, "answers are required"},
		{"missing answer", map[string]any{"answers": []map[string]string{{"id": "Q-1", "answer": "SSO"}}}, `question \"Q-2\" needs an answer`},
		{"blank answer", map[string]any{"answers": []map[string]string{{"id": "Q-1", "answer": "SSO"}, {"id": "Q-2", "answer": "  \n "}}}, `question \"Q-2\" needs an answer`},
		{"unknown question", map[string]any{"answers": []map[string]string{{"id": "Q-1", "answer": "SSO"}, {"id": "Q-2", "answer": "Yes"}, {"id": "Q-9", "answer": "?"}}}, `does not ask question \"Q-9\"`},
		{"too long", map[string]any{"answers": []map[string]string{{"id": "Q-1", "answer": strings.Repeat("a", protocol.MaxGateAnswerBytes+1)}, {"id": "Q-2", "answer": "Yes"}}}, "longer than"},
		{"not JSON", "{bad", "invalid request body"},
	} {
		var resp *http.Response
		var body []byte
		if raw, ok := tc.body.(string); ok {
			resp, body = f.callRaw(t, http.MethodPost, "/api/v1/tickets/"+job.ID+"/answer", f.token, "application/json", []byte(raw))
		} else {
			resp, body = answer(job.ID, tc.body)
		}
		if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), tc.want) {
			t.Fatalf("%s = %d: %s, want 400 with %q", tc.name, resp.StatusCode, body, tc.want)
		}
	}
	if ticket, _ := f.store.Ticket(t.Context(), job.ID); ticket.State != tickets.StateWaiting {
		t.Fatalf("a refused answer moved the job to %s", ticket.State)
	}

	// Answering twice: each time the job goes back to spec and returns to the gate.
	for round := 1; round <= 2; round++ {
		resp, body := answer(job.ID, answers)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("round %d: answer = %d: %s", round, resp.StatusCode, body)
		}
		answered := decodeTicket(t, body)
		if answered.State != tickets.StateWorking || answered.Gate == nil || answered.Gate.Decision != tickets.GateDecisionAnswered || answered.Gate.Questions != nil {
			t.Fatalf("round %d: answered = %+v", round, answered)
		}
		entries, err := f.store.Entries(t.Context(), job.ID)
		if err != nil {
			t.Fatal(err)
		}
		if last := entries[len(entries)-1]; last.Kind != tickets.EntryComment || !strings.HasPrefix(last.Body, "Ответы на вопросы gate \"approve-bdd\":") || !strings.Contains(last.Body, "Ответ: Yes, after 5") {
			t.Fatalf("round %d: last entry = %+v", round, last)
		}
		if _, err := f.store.QueueRun(t.Context(), job.ID, protocol.StepsHarness); err != nil {
			t.Fatal(err)
		}
		resumed, err := f.server.engine.Assign(t.Context(), "runner-1", []string{protocol.StepsHarness}, nil, false)
		if err != nil || resumed == nil || resumed.ResumeFromStep != "spec" || resumed.Checkpoint == nil || string(resumed.Checkpoint.Patch) != "spec-patch" {
			t.Fatalf("round %d: resumed run = %+v, %v", round, resumed, err)
		}
		if !strings.Contains(resumed.Prompt, "Ответ: SSO") {
			t.Fatalf("round %d: the answers are not in the prompt:\n%s", round, resumed.Prompt)
		}
		completion := protocol.Completion{
			State:         tickets.RunWaiting,
			GateStep:      "approve-bdd",
			GateQuestions: bddQuestions,
			Checkpoint:    &protocol.Checkpoint{FailedStep: "approve-bdd", HeadSHA: "1111111", Patch: []byte("spec-patch")},
			Stages:        []protocol.StageResult{{Name: "approve-bdd", Kind: "gate", State: protocol.StageWaiting}},
		}
		if resp, body := f.call(t, http.MethodPost, "/api/v1/runs/"+resumed.RunID+"/complete", f.token, completion); resp.StatusCode != http.StatusNoContent {
			t.Fatalf("round %d: complete = %d: %s", round, resp.StatusCode, body)
		}
	}

	// The run API answers the same way and returns the job.
	resp, body = f.call(t, http.MethodPost, "/m-factory/jobs/"+job.ID+"/answer", f.token, answers)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("run API answer = %d: %s", resp.StatusCode, body)
	}
	if answeredJob := decodeJob(t, body); answeredJob.State != jobs.Queued || answeredJob.Gate == nil || answeredJob.Gate.Decision != tickets.GateDecisionAnswered {
		t.Fatalf("run API answered job = %+v", answeredJob)
	}

	// Without questions, answering is refused and approving still works.
	plain := f.run(t, "answer-plain")
	pauseAtQuestionsGate(t, f, plain.ID, nil)
	if resp, body := answer(plain.ID, answers); resp.StatusCode != http.StatusConflict {
		t.Fatalf("answer without questions = %d: %s, want 409", resp.StatusCode, body)
	}
	if resp, body := f.callRaw(t, http.MethodPost, "/api/v1/tickets/"+plain.ID+"/approve", f.token, "", nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("approve = %d: %s", resp.StatusCode, body)
	}

	if !hasAudit(parseAuditRecords(t, auditBuf.String()), "gate.answered", job.ID, "runner-1") {
		t.Fatalf("missing gate.answered audit in %s", auditBuf.String())
	}
}

// A gate whose pipeline no longer says where answers go keeps no questions,
// and a reload that drops the answer step refuses answers already waiting.
func TestGateQuestionsNeedAnAnswerStep(t *testing.T) {
	f := newFixture(t)
	loaded := questionsFactory()
	loaded.Presets["default"].Steps[2].Gate.AnswerStep = ""
	f.server.factory = loaded
	f.server.engine.Factory = loaded
	job := f.run(t, "answer-no-step")
	if waiting := pauseAtQuestionsGate(t, f, job.ID, bddQuestions); waiting.Gate.Questions != nil {
		t.Fatalf("questions kept without an answer step: %+v", waiting.Gate)
	}

	withStep := questionsFactory()
	f.server.factory = withStep
	f.server.engine.Factory = withStep
	asking := f.run(t, "answer-reloaded")
	pauseAtQuestionsGate(t, f, asking.ID, bddQuestions)
	f.server.factory = loaded
	resp, body := f.call(t, http.MethodPost, "/api/v1/tickets/"+asking.ID+"/answer", f.token, map[string]any{"answers": []map[string]string{{"id": "Q-1", "answer": "SSO"}, {"id": "Q-2", "answer": "Yes"}}})
	if resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), "no longer takes answers") {
		t.Fatalf("answer after reload = %d: %s", resp.StatusCode, body)
	}
}
