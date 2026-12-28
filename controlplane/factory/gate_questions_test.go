package factory

import (
	"strings"
	"testing"
)

func TestGateQuestionsAndAnswerStep(t *testing.T) {
	files := map[string]string{
		"presets/bdd.yaml": `description: Spec with questions.
steps:
  - name: checkout
    run: checkout.sh
  - name: spec
    run: spec.sh
  - name: review-spec
    run: review.sh
  - name: approve-bdd
    gate:
      message: Approve the scenarios?
      details: spec.md
      questions: questions.json
      answer_step: spec
  - name: develop
    run: develop.sh
`,
		"presets/bdd-default.yaml": `description: Answers go to the step before the gate.
steps:
  - name: checkout
    run: checkout.sh
  - name: spec
    run: spec.sh
  - name: approve-bdd
    gate:
      message: Approve?
      questions: questions.json
  - name: develop
    run: develop.sh
`,
		"presets/bdd-child.yaml": `extends: bdd
steps:
  - name: approve-bdd
    gate:
      answer_step: review-spec
`,
		"presets/plain.yaml": `description: No questions.
steps:
  - name: spec
    run: spec.sh
  - name: approve
    gate: Go?
  - name: develop
    run: develop.sh
`,
	}
	loaded, err := Load(writeFiles(t, files))
	if err != nil {
		t.Fatalf("Load() err = %v", err)
	}
	gate := loaded.Presets["bdd"].Steps[3].Gate
	if gate == nil || gate.Questions != "questions.json" || gate.AnswerStep != "spec" || gate.Details != "spec.md" {
		t.Fatalf("bdd gate = %+v", gate)
	}
	if gate := loaded.Presets["bdd-default"].Steps[2].Gate; gate == nil || gate.AnswerStep != "spec" {
		t.Fatalf("default answer step gate = %+v", gate)
	}
	if gate := loaded.Presets["bdd-child"].Steps[3].Gate; gate == nil || gate.Questions != "questions.json" || gate.AnswerStep != "review-spec" || gate.Message != "Approve the scenarios?" {
		t.Fatalf("extended gate = %+v", gate)
	}
	if gate := loaded.Presets["plain"].Steps[1].Gate; gate == nil || gate.Questions != "" || gate.AnswerStep != "" {
		t.Fatalf("plain gate = %+v", gate)
	}

	pipeline := func(gate string) string {
		return "description: Bad.\nsteps:\n  - name: checkout\n    run: true\n  - name: spec\n    run: true\n  - name: hold\n    gate: Hold?\n  - name: review\n    run: true\n" +
			"  - name: approve\n    gate:\n      message: Go?\n" + gate + "  - name: develop\n    run: true\n"
	}
	for _, tc := range []struct {
		name, gate, want string
	}{
		{"questions path traversal", "      questions: ../q.json\n", "invalid gate questions filename"},
		{"questions not a string", "      questions: [a]\n", "gate questions must be a filename string"},
		{"answer step without questions", "      answer_step: review\n", "gate answer_step needs gate questions"},
		{"unknown answer step", "      questions: q.json\n      answer_step: nope\n", `gate answer_step "nope" is not a step of this pipeline`},
		{"answer step after the gate", "      questions: q.json\n      answer_step: develop\n", `gate answer_step "develop" must come before the gate`},
		{"answer step is the gate", "      questions: q.json\n      answer_step: approve\n", `gate answer_step "approve" must come before the gate`},
		{"answer step is checkout", "      questions: q.json\n      answer_step: checkout\n", `gate answer_step "checkout" must come after checkout`},
		{"answer step is a gate", "      questions: q.json\n      answer_step: hold\n", `gate answer_step "hold" must be a run or agent step`},
		{"answer step behind another gate", "      questions: q.json\n      answer_step: spec\n", `answering must not go back past another gate`},
		{"questions same as details", "      details: q.json\n      questions: q.json\n", "gate questions and details must be different files"},
		{"duplicate questions key", "      questions: q.json\n      questions: r.json\n", `duplicate gate key "questions"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := map[string]string{"presets/default.yaml": pipeline(tc.gate)}
			if _, err := Load(writeFiles(t, files)); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Load() err = %v, want %q", err, tc.want)
			}
		})
	}
	// The step right before a gate right after checkout is checkout itself.
	files = map[string]string{"presets/default.yaml": "description: Bad.\nsteps:\n  - name: checkout\n    run: true\n  - name: approve\n    gate:\n      message: Go?\n      questions: q.json\n  - name: develop\n    run: true\n"}
	if _, err := Load(writeFiles(t, files)); err == nil || !strings.Contains(err.Error(), `gate answer_step "checkout" must come after checkout`) {
		t.Fatalf("Load() err = %v", err)
	}
}
