package runner

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/codedone-organization/m-factory/shared/protocol"
)

// stepOutput is everything the steps of a run wrote, from its event log.
func stepOutput(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var said strings.Builder
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var event struct {
			Type string `json:"type"`
			Data string `json:"data"`
		}
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			t.Fatal(err)
		}
		if event.Type == "process.output" {
			data, err := base64.StdEncoding.DecodeString(event.Data)
			if err != nil {
				t.Fatal(err)
			}
			said.Write(data)
		}
	}
	return said.String()
}

func questionsGate() *protocol.Gate {
	return &protocol.Gate{Message: "Approve the scenarios?", Details: "spec.md", Questions: "questions.json", AnswerStep: "spec"}
}

func TestGateSendsQuestionsAndKeepsThemInTheCheckpoint(t *testing.T) {
	req := stepsRequest(
		protocol.Step{Name: "spec", Run: `
printf 'Feature: login\n' > "$M_FACTORY_DIR/spec.md"
cat > "$M_FACTORY_DIR/questions.json" <<'EOF'
[{"id": " Q-1 ", "question": " Which login methods? ", "options": ["Password", " SSO "]},
 {"id": "Q-2", "question": "Lock accounts after failed attempts?"}]
EOF
`},
		protocol.Step{Name: "approve-bdd", Gate: questionsGate()},
		protocol.Step{Name: "develop", Run: `exit 99`},
	)
	res, _ := run(t, req)
	if res.State != StateWaiting || res.GateStep != "approve-bdd" || res.GateDetails != "Feature: login" {
		t.Fatalf("res = %+v", res)
	}
	want := []protocol.GateQuestion{
		{ID: "Q-1", Question: "Which login methods?", Options: []string{"Password", "SSO"}},
		{ID: "Q-2", Question: "Lock accounts after failed attempts?"},
	}
	if !reflect.DeepEqual(res.GateQuestions, want) {
		t.Fatalf("questions = %+v", res.GateQuestions)
	}
	if res.Checkpoint == nil || !strings.Contains(res.Checkpoint.ControlFiles["questions.json"], "Which login methods?") {
		t.Fatalf("checkpoint = %+v", res.Checkpoint)
	}
}

func TestGateIgnoresQuestionsItCannotRead(t *testing.T) {
	for _, tc := range []struct{ name, write string }{
		{"not JSON", `printf 'Q-1: which?' > "$M_FACTORY_DIR/questions.json"`},
		{"no id", `printf '[{"question": "Which?"}]' > "$M_FACTORY_DIR/questions.json"`},
		{"repeated id", `printf '[{"id":"Q","question":"A?"},{"id":"Q","question":"B?"}]' > "$M_FACTORY_DIR/questions.json"`},
		{"symlink", `ln -s /etc/hosts "$M_FACTORY_DIR/questions.json"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := stepsRequest(
				protocol.Step{Name: "spec", Run: tc.write},
				protocol.Step{Name: "approve-bdd", Gate: questionsGate()},
				protocol.Step{Name: "develop", Run: `true`},
			)
			workspace := prepare(t, req)
			data := t.TempDir()
			res := RunSteps(t.Context(), req, workspace, data)
			if res.State != StateWaiting || res.GateQuestions != nil {
				t.Fatalf("res = %+v", res)
			}
			if _, kept := res.Checkpoint.ControlFiles["questions.json"]; kept {
				t.Fatalf("checkpoint kept questions it could not read: %+v", res.Checkpoint.ControlFiles)
			}
			if said := stepOutput(t, filepath.Join(data, "runs", req.RunID, "events.jsonl")); !strings.Contains(said, "m-runner: gate approve-bdd: ignoring questions in questions.json: ") {
				t.Fatalf("output = %q", said)
			}
		})
	}

	t.Run("no file and an empty list mean no questions", func(t *testing.T) {
		for _, write := range []string{`true`, `printf '[]' > "$M_FACTORY_DIR/questions.json"`} {
			req := stepsRequest(
				protocol.Step{Name: "spec", Run: write},
				protocol.Step{Name: "approve-bdd", Gate: questionsGate()},
				protocol.Step{Name: "develop", Run: `true`},
			)
			if res, _ := run(t, req); res.State != StateWaiting || res.GateQuestions != nil {
				t.Fatalf("%s: res = %+v", write, res)
			}
		}
	})
}

// Answering sends the job back to the answer step, which runs again from the
// gate's checkpoint without the questions it was answered, and the job comes
// back to the gate.
func TestResumeAtTheAnswerStepRunsItAgainAndReturnsToTheGate(t *testing.T) {
	first := stepsRequest(
		protocol.Step{Name: "spec", Run: `
printf 'Draft 1\n' > "$M_FACTORY_DIR/spec.md"
printf '[{"id":"Q-1","question":"Which?"}]' > "$M_FACTORY_DIR/questions.json"
`},
		protocol.Step{Name: "approve-bdd", Gate: questionsGate()},
		protocol.Step{Name: "develop", Run: `exit 99`},
	)
	res1, _ := run(t, first)
	if res1.State != StateWaiting || len(res1.GateQuestions) != 1 {
		t.Fatalf("res1 = %+v", res1)
	}

	second := stepsRequest(
		protocol.Step{Name: "spec", Run: `
grep -q "Draft 1" "$M_FACTORY_DIR/spec.md"
test ! -e "$M_FACTORY_DIR/questions.json"
grep -q "Ответ: SSO" "$M_FACTORY_DIR/prompt.md"
printf 'Draft 2\n' > "$M_FACTORY_DIR/spec.md"
`},
		protocol.Step{Name: "approve-bdd", Gate: questionsGate()},
		protocol.Step{Name: "develop", Run: `exit 99`},
	)
	second.Prompt = "THE PROMPT\nОтвет: SSO"
	second.ResumeFromStep = "spec"
	second.Checkpoint = res1.Checkpoint
	res2, _ := run(t, second)
	if res2.State != StateWaiting || res2.GateStep != "approve-bdd" || res2.GateDetails != "Draft 2" || res2.GateQuestions != nil {
		t.Fatalf("res2 = %+v", res2)
	}
	if res2.Stages[0].State != string(StateSucceeded) || res2.Stages[1].State != protocol.StageWaiting {
		t.Fatalf("res2.Stages = %+v", res2.Stages)
	}
}

func TestGateKeepsTheControlFilesItNames(t *testing.T) {
	req := stepsRequest(
		protocol.Step{Name: "spec", Run: `printf 'abc123\n' > "$M_FACTORY_DIR/bdd-checksum"; printf 'scenarios\n' > "$M_FACTORY_DIR/scenarios.md"`},
		protocol.Step{Name: "approve", Gate: &protocol.Gate{Message: "Approve?", Details: "scenarios.md", Keep: []string{"bdd-checksum", "missing-file"}}},
		protocol.Step{Name: "develop", Run: `exit 99`},
	)
	res, _ := run(t, req)
	if res.State != StateWaiting || res.GateDetails != "scenarios" {
		t.Fatalf("res = %+v", res)
	}
	if res.Checkpoint == nil || res.Checkpoint.ControlFiles["bdd-checksum"] != "abc123\n" {
		t.Fatalf("checkpoint = %+v", res.Checkpoint)
	}
	if _, ok := res.Checkpoint.ControlFiles["missing-file"]; ok {
		t.Fatal("a missing kept file was captured")
	}
}
