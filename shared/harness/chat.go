package harness

import (
	"strings"
)

// ChatRequest is one turn of the AI chat. Unlike a pipeline step, a chat agent
// is not given blanket permission: it may write only in Dir, and it may read
// the read-only directories in ReadDirs.
type ChatRequest struct {
	// System is the agent's instructions.
	System string
	// Prompt is the conversation so far and the new message.
	Prompt string
	// Model is the model to ask for. Empty means the harness's default.
	Model string
	// Dir is the agent's working directory, the only place it may write.
	Dir string
	// ReadDirs are directories the agent may read but never change.
	ReadDirs []string
}

// Chatter is a harness that can answer in the AI chat inside the limits of a
// ChatRequest. Agy cannot be limited that way and is not a Chatter. Pi is one,
// but runs with all of its tools and no limit on where it writes.
type Chatter interface {
	Harness
	// ChatCommand is the agent's argv and what to send on its stdin.
	ChatCommand(ChatRequest) (args []string, stdin string)
}

// FindChat returns the harness with a name when it can run the AI chat.
func FindChat(name string) (Chatter, bool) {
	found, ok := harnesses[name]
	if !ok {
		return nil, false
	}
	chatter, ok := found.(Chatter)
	return chatter, ok
}

// ChatCommand runs codex exec in its workspace-write sandbox: the agent can
// write only in Dir and has no network. Codex has no separate system prompt,
// so the instructions come first in the message. The temporary directories
// are not writable, so the read-only clones can live anywhere.
func (Codex) ChatCommand(request ChatRequest) ([]string, string) {
	args := []string{
		"codex", "exec", "--json", "--skip-git-repo-check", "--ephemeral",
		"--sandbox", "workspace-write", "--cd", request.Dir,
		"-c", "sandbox_workspace_write.network_access=false",
		"-c", "sandbox_workspace_write.exclude_slash_tmp=true",
		"-c", "sandbox_workspace_write.exclude_tmpdir_env_var=true",
	}
	if request.Model != "" {
		args = append(args, "--model", request.Model)
	}
	args = append(args, "-")
	return args, request.System + "\n\n" + request.Prompt
}

// readOnlyGit are the git commands a Claude chat may run to read history.
var readOnlyGit = []string{"log", "show", "diff", "status", "blame", "ls-files", "grep", "branch", "rev-parse"}

// ChatCommand runs Claude Code with permissions granted tool by tool, never
// with --dangerously-skip-permissions: edits are accepted in Dir (its working
// directory) and denied in ReadDirs, which it may read, and the only commands
// it can run are read-only git ones.
func (Claude) ChatCommand(request ChatRequest) ([]string, string) {
	allowed := []string{"Read", "Glob", "Grep", "Edit", "Write"}
	for _, command := range readOnlyGit {
		allowed = append(allowed, "Bash(git "+command+":*)")
	}
	var denied []string
	for _, dir := range request.ReadDirs {
		// A rule that starts with // names an absolute path.
		pattern := "(/" + strings.TrimSuffix(dir, "/") + "/**)"
		allowed = append(allowed, "Read"+pattern, "Glob"+pattern, "Grep"+pattern)
		denied = append(denied, "Edit"+pattern, "Write"+pattern)
	}
	args := []string{
		"claude", "--print", "--verbose", "--output-format", "stream-json",
		"--permission-mode", "acceptEdits",
		"--allowedTools", strings.Join(allowed, ","),
		"--append-system-prompt", request.System,
	}
	if len(denied) > 0 {
		args = append(args, "--disallowedTools", strings.Join(denied, ","))
	}
	if request.Model != "" {
		args = append(args, "--model", request.Model)
	}
	return args, request.Prompt
}

// ChatCommand runs Pi with all of its tools, bash included. Pi has no sandbox
// and no per-path permissions, so unlike Codex and Claude Code it is not held to
// Dir: it works there, but nothing stops it writing elsewhere or reading the
// directories in ReadDirs through bash. The control plane runs it only when
// ai.harness says pi or neither Codex nor Claude Code is installed.
func (Pi) ChatCommand(request ChatRequest) ([]string, string) {
	args, _ := Pi{}.Command(Request{System: request.System, Prompt: request.Prompt, Model: request.Model})
	return args, ""
}
