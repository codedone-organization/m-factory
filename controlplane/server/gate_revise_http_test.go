package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/codedone-organization/m-factory/controlplane/tickets"
	"github.com/codedone-organization/m-factory/shared/protocol"
)

func TestGateReviseSendsTheNotesBackToTheAnswerStep(t *testing.T) {
	f := newFixture(t)
	loaded := questionsFactory()
	f.server.factory = loaded
	f.server.engine.Factory = loaded
	revise := func(id string, body any) (*http.Response, []byte) {
		return f.call(t, http.MethodPost, "/api/v1/tickets/"+id+"/revise", f.token, body)
	}

	job := f.run(t, "revise-job")
	if resp, body := revise(job.ID, map[string]string{"notes": "Rework"}); resp.StatusCode != http.StatusConflict {
		t.Fatalf("revise on a working job = %d: %s, want 409", resp.StatusCode, body)
	}

	// A gate with no questions this time can still be sent back for rework.
	pauseAtQuestionsGate(t, f, job.ID, nil)
	resp, body := f.call(t, http.MethodGet, "/api/v1/tickets/"+job.ID, f.token, nil)
	var detail struct {
		GateAnswerStep string `json:"gate_answer_step"`
	}
	if err := json.Unmarshal(body, &detail); err != nil || resp.StatusCode != http.StatusOK || detail.GateAnswerStep != "spec" {
		t.Fatalf("ticket API = %d: %s", resp.StatusCode, body)
	}
	for _, tc := range []struct {
		name string
		body any
		want string
	}{
		{"no notes", map[string]string{}, "say what to rework"},
		{"blank notes", map[string]string{"notes": "  \n "}, "say what to rework"},
		{"too long", map[string]string{"notes": strings.Repeat("a", protocol.MaxGateAnswerBytes+1)}, "longer than"},
	} {
		if resp, body := revise(job.ID, tc.body); resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), tc.want) {
			t.Fatalf("%s = %d: %s, want 400 with %q", tc.name, resp.StatusCode, body, tc.want)
		}
	}

	resp, body = revise(job.ID, map[string]string{"notes": "  Сценарий входа должен проверять блокировку после 5 попыток.  "})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("revise = %d: %s", resp.StatusCode, body)
	}
	ticket, err := f.store.Ticket(t.Context(), job.ID)
	if err != nil || ticket.State != tickets.StateWorking || ticket.Gate == nil || ticket.Gate.Decision != tickets.GateDecisionRevised {
		t.Fatalf("ticket = %+v, err = %v", ticket, err)
	}
	entries, err := f.store.Entries(t.Context(), job.ID)
	if err != nil {
		t.Fatal(err)
	}
	last := entries[len(entries)-1]
	if last.Kind != tickets.EntryComment || last.Body != "Возврат на доработку с gate \"approve-bdd\":\n\nСценарий входа должен проверять блокировку после 5 попыток." {
		t.Fatalf("last entry = %+v", last)
	}
	// The next run resumes from the gate's answer step.
	if _, err := f.store.QueueRun(t.Context(), job.ID, protocol.StepsHarness); err != nil {
		t.Fatal(err)
	}
	runReq, err := f.server.engine.Assign(t.Context(), "runner-1", []string{protocol.StepsHarness}, nil, false)
	if err != nil || runReq == nil || runReq.TicketID != job.ID || runReq.ResumeFromStep != "spec" {
		t.Fatalf("assign = %+v, err = %v", runReq, err)
	}
	if !strings.Contains(runReq.Prompt, "Возврат на доработку") {
		t.Fatalf("the notes are not in the prompt: %q", runReq.Prompt)
	}
	if resp, body := revise(job.ID, map[string]string{"notes": "Again"}); resp.StatusCode != http.StatusConflict {
		t.Fatalf("revise after revise = %d: %s, want 409", resp.StatusCode, body)
	}
}

func TestGateAnswerKeepsTheComment(t *testing.T) {
	f := newFixture(t)
	loaded := questionsFactory()
	f.server.factory = loaded
	f.server.engine.Factory = loaded
	job := f.run(t, "answer-comment-job")
	pauseAtQuestionsGate(t, f, job.ID, bddQuestions)
	body := map[string]any{
		"answers": []map[string]string{{"id": "Q-1", "answer": "SSO"}, {"id": "Q-2", "answer": "Да"}},
		"comment": "  Учтите корпоративный SSO.  ",
	}
	if resp, raw := f.call(t, http.MethodPost, "/api/v1/tickets/"+job.ID+"/answer", f.token, body); resp.StatusCode != http.StatusOK {
		t.Fatalf("answer = %d: %s", resp.StatusCode, raw)
	}
	entries, err := f.store.Entries(t.Context(), job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if last := entries[len(entries)-1].Body; !strings.HasSuffix(last, "\n\nКомментарий: Учтите корпоративный SSO.") || !strings.HasPrefix(last, "Ответы на вопросы gate") {
		t.Fatalf("answer entry = %q", last)
	}
}
