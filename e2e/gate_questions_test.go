package e2e

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/codedone-organization/m-factory/controlplane/tickets"
)

// A gate with questions waits for answers. Answering runs the answer step
// again with the answers in its prompt, from the gate's checkpoint, and brings
// the job back to the gate, as many times as it asks. Approving then goes on.
func TestAnsweringGateQuestionsRunsTheAnswerStepAgain(t *testing.T) {
	seen := t.TempDir()
	s := startWith(t, options{factory: func(t *testing.T, directory string) {
		setPipeline(t, directory, "bdd", fmt.Sprintf(`description: Test.
timeout: 1m
steps:
  - name: spec
    run: |
      n=$(( $(cat %[1]q/count 2>/dev/null || echo 0) + 1 ))
      echo "$n" > %[1]q/count
      if [ -e "$M_FACTORY_DIR/questions.json" ]; then echo stale > %[1]q/stale-$n; fi
      if [ -e "$M_FACTORY_DIR/spec.md" ]; then cp "$M_FACTORY_DIR/spec.md" %[1]q/spec-before-$n.md; fi
      cp "$M_FACTORY_DIR/prompt.md" %[1]q/prompt-$n.tmp && mv %[1]q/prompt-$n.tmp %[1]q/prompt-$n.md
      printf 'Draft %%s\n' "$n" > "$M_FACTORY_DIR/spec.md"
      if [ "$n" -le 2 ]; then
        printf '[{"id":"Q-1","question":"Which login methods?","options":["SSO","Password"]},{"id":"Q-2","question":"Round %%s?"}]' "$n" > "$M_FACTORY_DIR/questions.json"
      fi
  - name: approve-bdd
    gate:
      message: Approve the scenarios?
      details: spec.md
      questions: questions.json
      answer_step: spec
  - name: develop
    run: cp "$M_FACTORY_DIR/spec.md" "$M_FACTORY_DIR/result.md"
`, seen))
	}})
	status, body := s.call(t, http.MethodPost, "/m-factory/run", map[string]any{
		"key": "bdd-1", "preset": "bdd", "vars": map[string]string{"repo": "owner/repo"}, "prompt": "Build the login page",
	})
	var created jobView
	if err := json.Unmarshal(body, &created); err != nil || status != http.StatusCreated {
		t.Fatalf("status = %d: %s", status, body)
	}

	for round := 1; round <= 2; round++ {
		waiting := s.waitForState(t, created.ID, tickets.StateWaiting)
		if waiting.Gate == nil || waiting.Gate.Details != fmt.Sprintf("Draft %d", round) || len(waiting.Gate.Questions) != 2 || waiting.Gate.Questions[1].Question != fmt.Sprintf("Round %d?", round) {
			t.Fatalf("round %d: gate = %+v", round, waiting.Gate)
		}
		answer := fmt.Sprintf("SSO only, round %d", round)
		status, body := s.call(t, http.MethodPost, "/api/v1/tickets/"+created.ID+"/answer", map[string]any{
			"answers": []map[string]string{{"id": "Q-1", "answer": answer}, {"id": "Q-2", "answer": "Yes"}},
		})
		if status != http.StatusOK {
			t.Fatalf("round %d: answer = %d: %s", round, status, body)
		}
		// The answer step runs again before the gate shows its questions again.
		eventually(t, fmt.Sprintf("spec to run a %d. time", round+1), func() bool {
			_, err := os.Stat(filepath.Join(seen, fmt.Sprintf("prompt-%d.md", round+1)))
			return err == nil
		})
		prompt, err := os.ReadFile(filepath.Join(seen, fmt.Sprintf("prompt-%d.md", round+1)))
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"Build the login page", `Ответы на вопросы gate "approve-bdd":`, "Q-1. Which login methods?", "Варианты: SSO; Password", "Ответ: " + answer} {
			if !strings.Contains(string(prompt), want) {
				t.Fatalf("round %d: prompt has no %q:\n%s", round, want, prompt)
			}
		}
		if round == 2 && !strings.Contains(string(prompt), "Ответ: SSO only, round 1") {
			t.Fatalf("the second answer step lost the first answers:\n%s", prompt)
		}
		if before, err := os.ReadFile(filepath.Join(seen, fmt.Sprintf("spec-before-%d.md", round+1))); err != nil || string(before) != fmt.Sprintf("Draft %d\n", round) {
			t.Fatalf("round %d: the answer step did not start from the gate's checkpoint: %q, %v", round, before, err)
		}
		if _, err := os.Stat(filepath.Join(seen, fmt.Sprintf("stale-%d", round+1))); err == nil {
			t.Fatalf("round %d: the answered questions file came back", round)
		}
	}

	waiting := s.waitForState(t, created.ID, tickets.StateWaiting)
	if waiting.Gate == nil || waiting.Gate.Details != "Draft 3" || waiting.Gate.Questions != nil {
		t.Fatalf("final gate = %+v", waiting.Gate)
	}
	if status, body := s.call(t, http.MethodPost, "/api/v1/tickets/"+created.ID+"/answer", map[string]any{
		"answers": []map[string]string{{"id": "Q-1", "answer": "SSO"}},
	}); status != http.StatusConflict {
		t.Fatalf("answer without questions = %d: %s", status, body)
	}
	if status, body := s.call(t, http.MethodPost, "/api/v1/tickets/"+created.ID+"/approve", nil); status != http.StatusOK {
		t.Fatalf("approve = %d: %s", status, body)
	}
	s.waitForState(t, created.ID, tickets.StateDone)
	runs, err := s.store.Runs(t.Context(), created.ID)
	if err != nil || len(runs) != 4 {
		t.Fatalf("runs = %+v, err = %v", runs, err)
	}
	last := runs[len(runs)-1]
	if last.Report == nil || last.Report.Summary != "Draft 3" || last.ResumeFromStep != "develop" {
		t.Fatalf("last run = %+v", last)
	}
	if count, _ := os.ReadFile(filepath.Join(seen, "count")); strings.TrimSpace(string(count)) != "3" {
		t.Fatalf("spec ran %s times, want 3", count)
	}
}
