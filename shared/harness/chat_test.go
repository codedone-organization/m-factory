package harness

import (
	"slices"
	"strings"
	"testing"
)

func TestOnlyCodexClaudeAndPiRunTheChat(t *testing.T) {
	for _, name := range []string{"codex", "claude", "pi"} {
		if _, ok := FindChat(name); !ok {
			t.Errorf("%s cannot run the chat", name)
		}
	}
	for _, name := range []string{"agy", "missing"} {
		if _, ok := FindChat(name); ok {
			t.Errorf("%s runs the chat, but cannot be limited to one directory", name)
		}
	}
}

func TestPiChatPassesThePromptOnTheCommandLine(t *testing.T) {
	args, stdin := Pi{}.ChatCommand(ChatRequest{System: "be brief", Prompt: "question", Model: "m", Dir: "/factory"})
	want := []string{"pi", "--print", "--mode", "json", "--no-session", "--append-system-prompt", "be brief", "--model", "m", "--", "question"}
	if !slices.Equal(args, want) || stdin != "" {
		t.Errorf("args = %v, stdin %q, want %v and no stdin", args, stdin, want)
	}
}

func TestCodexChatIsSandboxedToTheDirectory(t *testing.T) {
	args, stdin := Codex{}.ChatCommand(ChatRequest{System: "be brief", Prompt: "question", Model: "m", Dir: "/factory", ReadDirs: []string{"/repos"}})
	joined := strings.Join(args, " ")
	for _, want := range []string{"codex exec --json", "--sandbox workspace-write", "--cd /factory", "network_access=false", "exclude_slash_tmp=true", "exclude_tmpdir_env_var=true", "--model m"} {
		if !strings.Contains(joined, want) {
			t.Errorf("args lack %q: %s", want, joined)
		}
	}
	for _, bad := range []string{"dangerously", "--add-dir", "danger-full-access", "/repos"} {
		if strings.Contains(joined, bad) {
			t.Errorf("args contain %q, which widens the sandbox: %s", bad, joined)
		}
	}
	if args[len(args)-1] != "-" || stdin != "be brief\n\nquestion" {
		t.Errorf("the prompt goes on stdin: last arg %q, stdin %q", args[len(args)-1], stdin)
	}
}

func TestClaudeChatAllowsEditsOnlyInTheDirectory(t *testing.T) {
	args, stdin := Claude{}.ChatCommand(ChatRequest{System: "be brief", Prompt: "question", Dir: "/factory", ReadDirs: []string{"/cache/repos"}})
	joined := strings.Join(args, " ")
	if strings.Contains(joined, "dangerously") || strings.Contains(joined, "bypassPermissions") {
		t.Errorf("a chat must not skip permissions: %s", joined)
	}
	flag := func(name string) string {
		index := slices.Index(args, name)
		if index < 0 || index+1 >= len(args) {
			t.Fatalf("no %s in %s", name, joined)
		}
		return args[index+1]
	}
	if flag("--permission-mode") != "acceptEdits" {
		t.Errorf("permission mode = %q", flag("--permission-mode"))
	}
	allowed, denied := strings.Split(flag("--allowedTools"), ","), strings.Split(flag("--disallowedTools"), ",")
	for _, want := range []string{"Edit", "Write", "Read(//cache/repos/**)", "Bash(git log:*)"} {
		if !slices.Contains(allowed, want) {
			t.Errorf("allowed tools lack %q: %v", want, allowed)
		}
	}
	for _, want := range []string{"Edit(//cache/repos/**)", "Write(//cache/repos/**)"} {
		if !slices.Contains(denied, want) {
			t.Errorf("denied tools lack %q: %v", want, denied)
		}
	}
	for _, tool := range allowed {
		if tool == "Bash" || strings.HasPrefix(tool, "Bash(") && !strings.HasPrefix(tool, "Bash(git ") {
			t.Errorf("a chat may run only read-only git, got %q", tool)
		}
	}
	if flag("--append-system-prompt") != "be brief" || stdin != "question" {
		t.Errorf("system prompt and prompt misplaced: %v, stdin %q", args, stdin)
	}
}
