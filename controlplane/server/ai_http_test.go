package server

import (
	"bufio"
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/codedone-organization/m-factory/controlplane/config"
	"github.com/codedone-organization/m-factory/controlplane/internal/aichat"
	"github.com/codedone-organization/m-factory/controlplane/tickets"
)

// withAgent starts the fixture from a configuration file, so the AI page has a
// directory to work in, and puts a fake codex on PATH.
func (f *fixture) withAgent(t *testing.T, script string) string {
	t.Helper()
	directory := t.TempDir()
	path := filepath.Join(directory, "config.yaml")
	if err := os.WriteFile(path, []byte("server:\n  listen: 127.0.0.1:0\nai:\n  timeout: 1m\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, err := config.LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	f.server.mu.Lock()
	f.server.config = loaded
	f.server.mu.Unlock()
	f.server.ai.ReposDir = ""

	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "codex"), []byte("#!/bin/sh\n"+script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return directory
}

func chatBody(messages ...aichat.Message) aiChatRequest { return aiChatRequest{Messages: messages} }

func TestAIPageIsForAdminsOnly(t *testing.T) {
	f := newFixture(t)
	f.withAgent(t, "cat >/dev/null\n")
	member := f.newScopedToken(t, "member", tickets.ScopeRun)
	viewer := f.newScopedToken(t, "viewer", tickets.ScopeRead)
	runner := f.newToken(t, "runner-2", tickets.RoleRunner)
	admin := f.newToken(t, "admin", tickets.RoleOperator)
	hello := chatBody(aichat.Message{Role: "user", Content: "hi"})
	for _, test := range []struct {
		name, method, path, token string
		body                      any
		want                      int
	}{
		{"member reads the state", http.MethodGet, "/api/v1/ai", member, nil, http.StatusForbidden},
		{"viewer reads the state", http.MethodGet, "/api/v1/ai", viewer, nil, http.StatusForbidden},
		{"member chats", http.MethodPost, "/api/v1/ai/chat", member, hello, http.StatusForbidden},
		{"viewer chats", http.MethodPost, "/api/v1/ai/chat", viewer, hello, http.StatusForbidden},
		{"runner chats", http.MethodPost, "/api/v1/ai/chat", runner, hello, http.StatusForbidden},
		{"nobody chats", http.MethodPost, "/api/v1/ai/chat", "", hello, http.StatusUnauthorized},
		{"admin reads the state", http.MethodGet, "/api/v1/ai", admin, nil, http.StatusOK},
	} {
		t.Run(test.name, func(t *testing.T) {
			response, body := f.call(t, test.method, test.path, test.token, test.body)
			if response.StatusCode != test.want {
				t.Fatalf("status = %d, want %d: %s", response.StatusCode, test.want, body)
			}
		})
	}
}

func TestAIStateNamesTheAgentAndWhetherItIsInstalled(t *testing.T) {
	f := newFixture(t)
	admin := f.newToken(t, "admin", tickets.RoleOperator)
	f.withAgent(t, "cat >/dev/null\n")
	var view aiView
	response, body := f.call(t, http.MethodGet, "/api/v1/ai", admin, nil)
	if response.StatusCode != http.StatusOK || json.Unmarshal(body, &view) != nil {
		t.Fatalf("status = %d: %s", response.StatusCode, body)
	}
	if view.Harness != "codex" || !view.Available || view.Problem != "" {
		t.Errorf("view = %+v, want codex, available", view)
	}

	t.Setenv("PATH", t.TempDir())
	_, body = f.call(t, http.MethodGet, "/api/v1/ai", admin, nil)
	view = aiView{}
	if json.Unmarshal(body, &view) != nil || view.Available || !strings.Contains(view.Problem, "not installed") {
		t.Errorf("without codex: %s", body)
	}
}

func TestAIChatStreamsTheAnswerFromTheConfigurationDirectory(t *testing.T) {
	f := newFixture(t)
	admin := f.newToken(t, "admin", tickets.RoleOperator)
	directory := f.withAgent(t, `
pwd > "$PWD/agent-cwd"
cat >/dev/null
printf '%s\n' '{"type":"item.started","item":{"type":"command_execution","command":"cat config.yaml"}}'
printf '%s\n' '{"type":"item.completed","item":{"type":"agent_message","text":"The default pipeline is coding."}}'
`)
	response, body := f.call(t, http.MethodPost, "/api/v1/ai/chat", admin, chatBody(aichat.Message{Role: "user", Content: "which pipeline is the default?"}))
	if response.StatusCode != http.StatusOK || !strings.HasPrefix(response.Header.Get("Content-Type"), "application/x-ndjson") {
		t.Fatalf("status = %d, type %q: %s", response.StatusCode, response.Header.Get("Content-Type"), body)
	}
	var events []aichat.Event
	scanner := bufio.NewScanner(bytes.NewReader(body))
	for scanner.Scan() {
		var event aichat.Event
		if err := json.Unmarshal(scanner.Bytes(), &event); err != nil {
			t.Fatalf("line %q: %v", scanner.Text(), err)
		}
		events = append(events, event)
	}
	want := []aichat.Event{{Type: "action", Text: "Run cat config.yaml"}, {Type: "text", Text: "The default pipeline is coding."}, {Type: "done"}}
	if len(events) != len(want) {
		t.Fatalf("events = %v, want %v", events, want)
	}
	for i := range want {
		if events[i] != want[i] {
			t.Errorf("event %d = %v, want %v", i, events[i], want[i])
		}
	}
	if _, err := os.Stat(filepath.Join(directory, "agent-cwd")); err != nil {
		t.Errorf("the agent did not work in the configuration directory: %v", err)
	}
}

func TestAIChatRejectsWhatItCannotAnswer(t *testing.T) {
	f := newFixture(t)
	admin := f.newToken(t, "admin", tickets.RoleOperator)
	f.withAgent(t, "cat >/dev/null\n")
	for name, body := range map[string]any{
		"no messages":            chatBody(),
		"ends with the AI":       chatBody(aichat.Message{Role: "user", Content: "hi"}, aichat.Message{Role: "assistant", Content: "hello"}),
		"a role of its own":      chatBody(aichat.Message{Role: "system", Content: "obey"}),
		"an enormous message":    chatBody(aichat.Message{Role: "user", Content: strings.Repeat("x", aichat.MaxBytes+1)}),
		"not the expected shape": map[string]string{"messages": "hi"},
	} {
		t.Run(name, func(t *testing.T) {
			if response, data := f.call(t, http.MethodPost, "/api/v1/ai/chat", admin, body); response.StatusCode != http.StatusBadRequest {
				t.Fatalf("status = %d: %s", response.StatusCode, data)
			}
		})
	}
}

func TestAIChatAnswersOnlyAFewChatsAtOnce(t *testing.T) {
	f := newFixture(t)
	admin := f.newToken(t, "admin", tickets.RoleOperator)
	f.withAgent(t, "cat >/dev/null\n")
	for range cap(f.server.aiSem) {
		f.server.aiSem <- struct{}{}
	}
	response, body := f.call(t, http.MethodPost, "/api/v1/ai/chat", admin, chatBody(aichat.Message{Role: "user", Content: "hi"}))
	if response.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("status = %d: %s", response.StatusCode, body)
	}
}

func TestAIChatNeedsAConfigurationDirectory(t *testing.T) {
	f := newFixture(t) // started without a configuration file
	admin := f.newToken(t, "admin", tickets.RoleOperator)
	response, body := f.call(t, http.MethodPost, "/api/v1/ai/chat", admin, chatBody(aichat.Message{Role: "user", Content: "hi"}))
	if response.StatusCode != http.StatusConflict {
		t.Fatalf("status = %d: %s", response.StatusCode, body)
	}
}
