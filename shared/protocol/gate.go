package protocol

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Limits on the questions a gate asks and the answers a person gives.
const (
	MaxGateQuestions       = 50
	MaxGateQuestionIDBytes = 64
	MaxGateQuestionBytes   = 4 << 10
	MaxGateOptions         = 20
	MaxGateOptionBytes     = 1 << 10
	MaxGateAnswerBytes     = 8 << 10
)

// GateQuestion is one question a step leaves for a person at a gate, read
// from the gate's questions file. Options are suggested answers; the person
// may still write their own.
type GateQuestion struct {
	ID       string   `json:"id"`
	Question string   `json:"question"`
	Options  []string `json:"options,omitempty"`
}

// ParseGateQuestions reads a gate's questions file: a JSON array of
// {"id", "question", "options"} objects. Surrounding space is trimmed. An empty
// file or an empty array means no questions and returns nil.
func ParseGateQuestions(body string) ([]GateQuestion, error) {
	if strings.TrimSpace(body) == "" {
		return nil, nil
	}
	var questions []GateQuestion
	decoder := json.NewDecoder(strings.NewReader(body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&questions); err != nil {
		return nil, fmt.Errorf("not a JSON array of questions: %w", err)
	}
	if decoder.More() {
		return nil, errors.New("not a JSON array of questions: text after the array")
	}
	if len(questions) == 0 {
		return nil, nil
	}
	for i := range questions {
		questions[i].ID = strings.TrimSpace(questions[i].ID)
		questions[i].Question = strings.TrimSpace(questions[i].Question)
		for j := range questions[i].Options {
			questions[i].Options[j] = strings.TrimSpace(questions[i].Options[j])
		}
		if len(questions[i].Options) == 0 {
			questions[i].Options = nil
		}
	}
	if err := ValidateGateQuestions(questions); err != nil {
		return nil, err
	}
	return questions, nil
}

// ValidateGateQuestions checks questions against the gate limits: each has a
// unique one-line id and a question, and options are non-empty.
func ValidateGateQuestions(questions []GateQuestion) error {
	if len(questions) > MaxGateQuestions {
		return fmt.Errorf("%d questions; at most %d", len(questions), MaxGateQuestions)
	}
	seen := make(map[string]bool, len(questions))
	for i, question := range questions {
		where := fmt.Sprintf("question %d", i+1)
		if question.ID == "" {
			return fmt.Errorf("%s: id is required", where)
		}
		if len(question.ID) > MaxGateQuestionIDBytes || !utf8.ValidString(question.ID) || strings.IndexFunc(question.ID, unicode.IsControl) >= 0 {
			return fmt.Errorf("%s: id must be one line of at most %d bytes", where, MaxGateQuestionIDBytes)
		}
		if seen[question.ID] {
			return fmt.Errorf("%s: id %q is used twice", where, question.ID)
		}
		seen[question.ID] = true
		if strings.TrimSpace(question.Question) == "" {
			return fmt.Errorf("question %s: text is required", question.ID)
		}
		if len(question.Question) > MaxGateQuestionBytes || !validText(question.Question) {
			return fmt.Errorf("question %s: text must be UTF-8 of at most %d bytes", question.ID, MaxGateQuestionBytes)
		}
		if len(question.Options) > MaxGateOptions {
			return fmt.Errorf("question %s: %d options; at most %d", question.ID, len(question.Options), MaxGateOptions)
		}
		for _, option := range question.Options {
			if strings.TrimSpace(option) == "" {
				return fmt.Errorf("question %s: options must not be empty", question.ID)
			}
			if len(option) > MaxGateOptionBytes || !validText(option) {
				return fmt.Errorf("question %s: each option must be UTF-8 of at most %d bytes", question.ID, MaxGateOptionBytes)
			}
		}
	}
	return nil
}

func validText(value string) bool {
	return utf8.ValidString(value) && !strings.ContainsRune(value, '\x00')
}
