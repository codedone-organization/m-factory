package aichat

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeAgent puts a program called name on PATH, in place of the real agent.
func fakeAgent(t *testing.T, name, script string) {
	t.Helper()
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func collect(events *[]Event) func(Event) {
	return func(event Event) { *events = append(*events, event) }
}

func texts(events []Event, kind string) string {
	var out []string
	for _, event := range events {
		if event.Type == kind {
			out = append(out, event.Text)
		}
	}
	return strings.Join(out, "|")
}

func TestValidate(t *testing.T) {
	user := Message{Role: "user", Content: "hi"}
	cases := map[string]struct {
		messages []Message
		ok       bool
	}{
		"one user message":    {[]Message{user}, true},
		"a conversation":      {[]Message{user, {Role: "assistant", Content: "hello"}, user}, true},
		"none":                {nil, false},
		"ends with assistant": {[]Message{user, {Role: "assistant", Content: "hello"}}, false},
		"blank question":      {[]Message{{Role: "user", Content: "  \n"}}, false},
		"unknown role":        {[]Message{{Role: "system", Content: "x"}, user}, false},
		"too many":            {make([]Message, MaxMessages+1), false},
		"too large":           {[]Message{{Role: "user", Content: strings.Repeat("x", MaxBytes+1)}}, false},
	}
	for name, test := range cases {
		if err := Validate(test.messages); (err == nil) != test.ok {
			t.Errorf("%s: Validate = %v, want ok=%v", name, err, test.ok)
		}
	}
}

func TestClassify(t *testing.T) {
	cases := []struct {
		line string
		want Event
		ok   bool
	}{
		{"▸ Read config.yaml", Event{"action", "Read config.yaml"}, true},
		{"Hello there", Event{"text", "Hello there"}, true},
		{"", Event{"text", ""}, true},
		{"Error: boom", Event{"error", "Error: boom"}, true},
		{"Stopped: turn failed", Event{"error", "Stopped: turn failed"}, true},
		{"  failed: Bash denied", Event{}, false},
		{"  failed with status 2", Event{}, false},
		{`{"type":"system","subtype":"permission_denied"}`, Event{}, false},
		{"Codex started", Event{}, false},
		{"Claude Code started with opus", Event{}, false},
		{"Finished turn 1", Event{}, false},
		{"Finished after 3 turns in 2s", Event{}, false},
	}
	for _, test := range cases {
		got, ok := classify(test.line)
		if ok != test.ok || got != test.want {
			t.Errorf("classify(%q) = %v, %v; want %v, %v", test.line, got, ok, test.want, test.ok)
		}
	}
}

func TestConversationPutsTheNewMessageLast(t *testing.T) {
	prompt := conversation([]Message{{Role: "user", Content: "first"}, {Role: "assistant", Content: "answer"}, {Role: "user", Content: "second"}})
	for _, want := range []string{"## User\n\nfirst", "## You\n\nanswer", "# The user's new message\n\nsecond"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt lacks %q:\n%s", want, prompt)
		}
	}
	if strings.Index(prompt, "first") > strings.Index(prompt, "second") {
		t.Errorf("history comes after the new message:\n%s", prompt)
	}
	if single := conversation([]Message{{Role: "user", Content: "only"}}); strings.Contains(single, "conversation so far") {
		t.Errorf("a first message has no history:\n%s", single)
	}
}

func TestProcessEnvironmentKeepsProviderLoginsButNotForgeTokens(t *testing.T) {
	values := map[string]string{"PATH": "/bin", "HOME": "/home/me", "OPENAI_API_KEY": "sk-1", "GITEA_TOKEN": "merge-token", "GITHUB_TOKEN": "gh", "DATABASE_URL": "postgres://secret"}
	environment := strings.Join(processEnvironment(func(name string) string { return values[name] }, "/config"), "\n")
	for _, want := range []string{"PATH=/bin", "HOME=/home/me", "OPENAI_API_KEY=sk-1", "PWD=/config"} {
		if !strings.Contains(environment, want) {
			t.Errorf("environment lacks %s:\n%s", want, environment)
		}
	}
	for _, leaked := range []string{"merge-token", "gh\n", "postgres://"} {
		if strings.Contains(environment+"\n", leaked) {
			t.Errorf("environment leaks %q:\n%s", leaked, environment)
		}
	}
}

func TestRunStreamsTheAnswerInASandbox(t *testing.T) {
	config := t.TempDir()
	record := filepath.Join(t.TempDir(), "record")
	fakeAgent(t, "codex", `
{ printf 'cwd=%s\n' "$PWD"; printf 'args=%s\n' "$*"; printf 'token=%s\n' "$GITEA_TOKEN"; cat; } > '`+record+`'
printf '%s\n' '{"type":"thread.started"}'
printf '%s\n' '{"type":"item.started","item":{"type":"command_execution","command":"ls"}}'
printf '%s\n' '{"type":"item.completed","item":{"type":"agent_message","text":"Line one\nLine two"}}'
printf '%s\n' '{"type":"turn.completed","usage":{"input_tokens":1,"output_tokens":1}}'
`)
	t.Setenv("GITEA_TOKEN", "merge-token")
	var events []Event
	err := (&Service{}).Run(context.Background(), Options{
		Dir: config, Harness: "codex", Model: "gpt-x", Timeout: time.Minute,
		Messages: []Message{{Role: "user", Content: "what is configured?"}},
	}, collect(&events))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := texts(events, "text"); got != "Line one|Line two" {
		t.Errorf("answer = %q", got)
	}
	if got := texts(events, "action"); got != "Run ls" {
		t.Errorf("actions = %q", got)
	}
	body, err := os.ReadFile(record)
	if err != nil {
		t.Fatal(err)
	}
	recorded := string(body)
	for _, want := range []string{
		"cwd=" + config, "--sandbox workspace-write", "--cd " + config, "network_access=false",
		"exclude_slash_tmp=true", "--model gpt-x", "token=\n", "# The user's new message\n\nwhat is configured?",
	} {
		if !strings.Contains(recorded, want) {
			t.Errorf("the agent did not get %q:\n%s", want, recorded)
		}
	}
	if strings.Contains(recorded, "dangerously") || strings.Contains(recorded, "merge-token") {
		t.Errorf("the agent got more than it should:\n%s", recorded)
	}
}

func TestRunReportsAnAgentThatFails(t *testing.T) {
	fakeAgent(t, "codex", "echo 'not logged in' >&2\nexit 3\n")
	var events []Event
	err := (&Service{}).Run(context.Background(), Options{Dir: t.TempDir(), Harness: "codex", Timeout: time.Minute, Messages: []Message{{Role: "user", Content: "hi"}}}, collect(&events))
	if err == nil || !strings.Contains(texts(events, "error"), "not logged in") {
		t.Fatalf("Run = %v, events %v; want the agent's own explanation", err, events)
	}
}

func TestRunReportsAnAgentThatSaysNothing(t *testing.T) {
	fakeAgent(t, "codex", "printf '%s\\n' '{\"type\":\"thread.started\"}'\n")
	var events []Event
	err := (&Service{}).Run(context.Background(), Options{Dir: t.TempDir(), Harness: "codex", Timeout: time.Minute, Messages: []Message{{Role: "user", Content: "hi"}}}, collect(&events))
	if err == nil || !strings.Contains(texts(events, "error"), "without an answer") {
		t.Fatalf("Run = %v, events %v", err, events)
	}
}

func TestRunStopsAnAnswerThatTakesTooLong(t *testing.T) {
	fakeAgent(t, "codex", "sleep 30\n")
	var events []Event
	started := time.Now()
	err := (&Service{}).Run(context.Background(), Options{Dir: t.TempDir(), Harness: "codex", Timeout: 200 * time.Millisecond, Messages: []Message{{Role: "user", Content: "hi"}}}, collect(&events))
	if err == nil || !strings.Contains(texts(events, "error"), "took longer than") {
		t.Fatalf("Run = %v, events %v", err, events)
	}
	if time.Since(started) > 10*time.Second {
		t.Errorf("the answer was stopped after %s", time.Since(started))
	}
}

func TestRunRefusesHarnessesThatCannotRunTheChat(t *testing.T) {
	for _, name := range []string{"agy", "nothing"} {
		var events []Event
		if err := (&Service{}).Run(context.Background(), Options{Dir: t.TempDir(), Harness: name, Messages: []Message{{Role: "user", Content: "hi"}}}, collect(&events)); err == nil {
			t.Errorf("%s ran the chat", name)
		}
	}
}

func TestRunMissingProgram(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	var events []Event
	err := (&Service{}).Run(context.Background(), Options{Dir: t.TempDir(), Harness: "codex", Messages: []Message{{Role: "user", Content: "hi"}}}, collect(&events))
	if err == nil || !strings.Contains(texts(events, "error"), "not installed") {
		t.Fatalf("Run = %v, events %v", err, events)
	}
}
