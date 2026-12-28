// Package aichat answers the AI page's chat: it runs a coding agent on the
// control plane's machine, with write access to the configuration directory
// and read-only copies of the connected repositories.
//
// Each answer is one agent process. The conversation is not kept here: the
// browser sends it with every message, so a restart loses nothing but the
// answer being written.
package aichat

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/codedone-organization/m-factory/shared/harness"
)

const (
	// MaxMessages and MaxBytes bound the conversation one request may carry.
	MaxMessages = 100
	MaxBytes    = 256 << 10

	stderrTail = 4 << 10
	killGrace  = 5 * time.Second
)

// Message is one turn of the conversation.
type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// Event is something the browser shows while the agent works.
type Event struct {
	// Type is text (a line of the answer), action (a step the agent took, such
	// as reading a file), status (progress of this feature) or error.
	Type string `json:"type"`
	Text string `json:"text"`
}

// Options describe one answer.
type Options struct {
	// Dir is the configuration directory: the agent's working directory, and
	// the only place it may write.
	Dir string
	// Harness is codex or claude.
	Harness string
	Model   string
	Timeout time.Duration
	// Repositories are the repositories to give the agent read-only.
	Repositories []Repository
	Messages     []Message
}

// Service runs answers. It keeps the read-only repository copies between
// them.
type Service struct {
	// ReposDir holds the repository copies, outside the configuration
	// directory so the agent cannot rewrite them.
	ReposDir string
	// Getenv reads the control plane's environment. Nil means os.Getenv.
	Getenv func(string) string

	syncMu     sync.Mutex
	lastSynced map[string]time.Time
}

// Validate checks a conversation: a user message last, alternating roles are
// not required, and the size within the limits.
func Validate(messages []Message) error {
	if len(messages) == 0 {
		return errors.New("messages: write a message")
	}
	if len(messages) > MaxMessages {
		return fmt.Errorf("messages: a conversation holds at most %d messages; start a new chat", MaxMessages)
	}
	size := 0
	for _, message := range messages {
		if message.Role != "user" && message.Role != "assistant" {
			return fmt.Errorf("messages: role %q is not user or assistant", message.Role)
		}
		size += len(message.Content)
	}
	if size > MaxBytes {
		return fmt.Errorf("messages: the conversation is over %d KiB; start a new chat", MaxBytes>>10)
	}
	last := messages[len(messages)-1]
	if last.Role != "user" || strings.TrimSpace(last.Content) == "" {
		return errors.New("messages: the last message must be the user's, and not empty")
	}
	return nil
}

// Available reports whether the harness's program is installed.
func Available(name string, lookPath func(string) (string, error)) error {
	if _, ok := harness.FindChat(name); !ok {
		return fmt.Errorf("harness %q cannot run the AI chat", name)
	}
	if lookPath == nil {
		lookPath = exec.LookPath
	}
	if _, err := lookPath(name); err != nil {
		return fmt.Errorf("%s is not installed on the control plane's machine (not found in PATH)", name)
	}
	return nil
}

// Run answers the last message of the conversation, calling emit with what the
// agent prints. It returns when the agent stops, the timeout passes or ctx
// ends. An agent that fails also gets an error event, so the browser can say
// why; the returned error is for the caller's log.
func (s *Service) Run(ctx context.Context, options Options, emit func(Event)) error {
	chatter, ok := harness.FindChat(options.Harness)
	if !ok {
		return fail(emit, fmt.Errorf("harness %q cannot run the AI chat", options.Harness))
	}
	if err := Validate(options.Messages); err != nil {
		return fail(emit, err)
	}
	if err := Available(options.Harness, exec.LookPath); err != nil {
		return fail(emit, err)
	}

	reposDir, synced := "", []string(nil)
	if len(options.Repositories) > 0 && s.ReposDir != "" {
		reposDir = s.ReposDir
		synced = s.sync(ctx, options.Repositories, emit)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}

	request := harness.ChatRequest{
		System:   systemPrompt(options.Dir, reposDir, synced),
		Prompt:   conversation(options.Messages),
		Model:    options.Model,
		Dir:      options.Dir,
		ReadDirs: readDirs(reposDir, synced),
	}
	args, stdin := chatter.ChatCommand(request)

	if options.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, options.Timeout)
		defer cancel()
	}
	err := s.runProcess(ctx, chatter, args, stdin, options.Dir, emit)
	switch {
	case err == nil:
		return nil
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return fail(emit, fmt.Errorf("the answer took longer than %s and was stopped", options.Timeout))
	case ctx.Err() != nil:
		return ctx.Err()
	}
	return fail(emit, err)
}

func fail(emit func(Event), err error) error {
	emit(Event{Type: "error", Text: err.Error()})
	return err
}

func (s *Service) runProcess(ctx context.Context, chatter harness.Chatter, args []string, stdin, dir string, emit func(Event)) error {
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	cmd.Dir = dir
	cmd.Env = processEnvironment(s.getenv(), dir)
	cmd.Stdin = strings.NewReader(stdin)
	configureProcess(cmd)
	cmd.WaitDelay = killGrace
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	var stderr tail
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start %s: %w", args[0], err)
	}

	lines, formatted := io.Pipe()
	go func() {
		_, err := chatter.Format(stdout, formatted, dir)
		formatted.CloseWithError(err)
	}()
	var answered bool
	scanner := bufio.NewScanner(lines)
	scanner.Buffer(make([]byte, 64<<10), 16<<20)
	for scanner.Scan() {
		event, ok := classify(scanner.Text())
		if !ok {
			continue
		}
		if event.Type == "text" && strings.TrimSpace(event.Text) != "" {
			answered = true
		}
		emit(event)
	}
	// Drain so the formatter can finish when the scanner stopped early.
	_, _ = io.Copy(io.Discard, lines)
	waitErr := cmd.Wait()
	if waitErr != nil {
		if message := strings.TrimSpace(stderr.String()); message != "" {
			return fmt.Errorf("%s stopped: %s", args[0], message)
		}
		return fmt.Errorf("%s stopped: %w", args[0], waitErr)
	}
	if !answered {
		return fmt.Errorf("%s finished without an answer", args[0])
	}
	return nil
}

func (s *Service) getenv() func(string) string {
	if s.Getenv != nil {
		return s.Getenv
	}
	return os.Getenv
}

// tail keeps the last few KiB written to it: the end of an agent's stderr, which
// is where it says why it stopped.
type tail struct {
	mu   sync.Mutex
	data []byte
}

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.data = append(t.data, p...)
	if len(t.data) > stderrTail {
		t.data = t.data[len(t.data)-stderrTail:]
	}
	return len(p), nil
}

func (t *tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.data)
}

// noise are the lines a harness prints about itself rather than the answer.
var noise = []string{"Codex started", "Claude Code started with ", "Finished turn ", "Finished after "}

// classify turns one line of a harness's readable output into an event.
func classify(line string) (Event, bool) {
	switch {
	case strings.HasPrefix(line, harness.ActionPrefix):
		return Event{Type: "action", Text: strings.TrimPrefix(line, harness.ActionPrefix)}, true
	case strings.HasPrefix(line, "Error: "), strings.HasPrefix(line, "Stopped"):
		return Event{Type: "error", Text: line}, true
	case strings.HasPrefix(line, "  failed"):
		// A tool the agent used failed, such as a command it may not run. The
		// agent carries on and says what it did, so there is nothing to show.
		return Event{}, false
	case strings.HasPrefix(line, `{"type":`):
		// An event the harness has no words for: not something to read.
		return Event{}, false
	}
	for _, prefix := range noise {
		if strings.HasPrefix(line, prefix) {
			return Event{}, false
		}
	}
	return Event{Type: "text", Text: line}, true
}

// conversation is the prompt: the conversation so far, then the new message.
func conversation(messages []Message) string {
	var out strings.Builder
	if len(messages) > 1 {
		out.WriteString("# The conversation so far\n\n")
		for _, message := range messages[:len(messages)-1] {
			label := "User"
			if message.Role == "assistant" {
				label = "You"
			}
			fmt.Fprintf(&out, "## %s\n\n%s\n\n", label, strings.TrimSpace(message.Content))
		}
	}
	out.WriteString("# The user's new message\n\n")
	out.WriteString(strings.TrimSpace(messages[len(messages)-1].Content))
	return out.String()
}

func systemPrompt(dir, reposDir string, synced []string) string {
	var out strings.Builder
	out.WriteString("You are the AI assistant built into M-Factory, a system that runs coding agents on jobs in a team's repositories. You are talking with an administrator in the web app.\n\n")
	fmt.Fprintf(&out, "Your working directory is %s. It is this M-Factory's configuration: config.yaml, runner.yaml and factory/ (pipelines, agents and automations). You may read and edit files there. Changes take effect when the administrator presses \"Apply configuration\" in this page, or runs `m-factory reload`; say so after you change something, and keep the files valid.\n\n", dir)
	if len(synced) > 0 {
		fmt.Fprintf(&out, "Read-only copies of the connected repositories' default branches are under %s, one directory per repository:\n", reposDir)
		for _, name := range synced {
			fmt.Fprintf(&out, "- %s/%s\n", strings.TrimSuffix(reposDir, "/"), name)
		}
		out.WriteString("Never change them. When a change in a repository is needed, describe it, or suggest starting a job.\n\n")
	} else {
		out.WriteString("No repository copies are available in this chat.\n\n")
	}
	out.WriteString("You have no network access and cannot start services. The .m-factory/ directory holds tokens and the database: never print, copy or edit what is in it. Answer in the language the user writes in, briefly, and say what you changed.")
	return out.String()
}

func readDirs(reposDir string, synced []string) []string {
	if reposDir == "" || len(synced) == 0 {
		return nil
	}
	return []string{reposDir}
}
