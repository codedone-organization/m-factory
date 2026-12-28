package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/codedone-organization/m-factory/runner/runner"
	"github.com/codedone-organization/m-factory/shared/harness"
	"github.com/codedone-organization/m-factory/shared/protocol"
	"github.com/spf13/cobra"
)

// newAgentCommand runs one of the factory's agents inside a step. A preset
// step with agent: <name> runs it.
func newAgentCommand(options *commandOptions) *cobra.Command {
	return &cobra.Command{
		Use:   "agent <name>",
		Short: "Run one of the factory's agents inside a step",
		Long: "Run the agent in $M_FACTORY_DIR/agents/<name>.md on the job's prompt. Its system prompt is where it is working, " +
			"and, when M_FACTORY_LANGUAGE is ru or en, the language to write in; then prompts/rules.md if there is one, then the agent file's prompt. M_FACTORY_HARNESS and M_FACTORY_MODEL, when set, " +
			"override the harness and model from the agent file. Progress prints as readable lines, " +
			"and the tokens and cost the agent reports are recorded. When the agent fails on a provider's usage or rate limit, " +
			"it waits (as long as the provider asks, or 1, 2, 5, 10, then every 15 minutes) and runs the agent again, until the " +
			"step's deadline; M_FACTORY_AGENT_LIMIT_RETRY=0 turns this off. It exits with the agent's exit code.",
		Args: cobra.ExactArgs(1),
		RunE: func(command *cobra.Command, args []string) error {
			control := os.Getenv("M_FACTORY_DIR")
			if control == "" {
				return errors.New("m-runner agent runs inside a step, where M_FACTORY_DIR is set")
			}
			system, task, agent, err := agentTurn(control, args[0])
			if err != nil {
				return err
			}
			argv, stdin := agent.Command(system, task)
			usagePath := filepath.Join(control, harness.UsageFile)
			harness.RecordAgent(usagePath, protocol.Agent{Name: agent.Name, Harness: agent.Harness, Model: agent.Model})
			// Claude can stop background work after ten minutes and still exit
			// successfully. Leave the deadline to the runner unless overridden.
			var env []string
			const wait = "CLAUDE_CODE_PRINT_BG_WAIT_CEILING_MS"
			if _, set := os.LookupEnv(wait); agent.Harness == "claude" && !set {
				env = append(env, wait+"=0")
			}
			run := func(stdout, stderr io.Writer) (int, error) {
				return harness.Run(command.Context(), agent.Format(), argv, strings.NewReader(stdin), stdout, stderr, usagePath, env...)
			}
			var code int
			if os.Getenv("M_FACTORY_AGENT_LIMIT_RETRY") == "0" {
				code, err = run(options.stdout, options.stderr)
			} else {
				// A provider limit is not the agent's failure: wait for it to
				// lift and run the agent again, until the step's deadline.
				code, err = runWithLimitRetry(command.Context(), agent.Name, options.stdout, options.stderr, run, sleepContext)
			}
			if err != nil {
				return fmt.Errorf("agent %s: %w", agent.Name, err)
			}
			if code != 0 {
				return &runner.OutcomeError{State: runner.State(fmt.Sprintf("agent %s exited with status %d", agent.Name, code)), ExitCode: code}
			}
			return nil
		},
	}
}

// languageNames are the languages a factory can write in (language: in
// factory.yaml, M_FACTORY_LANGUAGE in a step), by code.
var languageNames = map[string]string{"ru": "Russian", "en": "English"}

// languageLine tells the agent which language the factory writes in, or is
// empty when the control plane names none, so the agent file decides.
func languageLine(code string) string {
	name, ok := languageNames[strings.TrimSpace(code)]
	if !ok {
		return ""
	}
	return fmt.Sprintf("The factory's language is %s: write every text meant for people (requirements, questions, plans, "+
		"BDD scenarios, reports, review notes, pull request titles and descriptions, documentation) in %s. "+
		"Keep JSON keys, enum values, identifiers, file names, commit trailers and code as they are.", name, name)
}

// agentTurn reads the agent file and builds its system prompt and task.
func agentTurn(control, name string) (system, task string, agent harness.Agent, err error) {
	body, err := os.ReadFile(filepath.Join(control, "agents", name+".md"))
	if err != nil {
		return "", "", harness.Agent{}, fmt.Errorf("agent %s is not in the factory's agents/: %w", name, err)
	}
	agent, err = harness.ParseAgent(name, string(body))
	if err != nil {
		return "", "", harness.Agent{}, fmt.Errorf("agents/%s.md: %w", name, err)
	}
	agent, err = agent.Override(strings.TrimSpace(os.Getenv("M_FACTORY_HARNESS")), strings.TrimSpace(os.Getenv("M_FACTORY_MODEL")))
	if err != nil {
		return "", "", harness.Agent{}, fmt.Errorf("M_FACTORY_HARNESS: %w", err)
	}
	header := fmt.Sprintf("You are working in a clone of %s on branch %s.",
		os.Getenv("M_FACTORY_REPO"), os.Getenv("M_FACTORY_BRANCH"))
	if baseBranch := os.Getenv("M_FACTORY_BASE_BRANCH"); baseBranch != "" {
		baseRef := os.Getenv("M_FACTORY_BASE_REF")
		if baseRef == "" {
			baseRef = protocol.BaseRef(baseBranch)
		}
		header += fmt.Sprintf("\nThe target base branch is %s (base ref: %s).", baseBranch, baseRef)
	}
	header += fmt.Sprintf("\nThe control directory is %s. Files named below without a path are there.", control)
	if line := languageLine(os.Getenv("M_FACTORY_LANGUAGE")); line != "" {
		header += "\n" + line
	}
	parts := []string{header}
	if rules, err := os.ReadFile(filepath.Join(control, "prompts", "rules.md")); err == nil && strings.TrimSpace(string(rules)) != "" {
		parts = append(parts, strings.TrimSpace(string(rules)))
	}
	parts = append(parts, agent.Prompt)
	prompt, err := os.ReadFile(filepath.Join(control, "prompt.md"))
	if err != nil {
		return "", "", harness.Agent{}, fmt.Errorf("read the job's prompt: %w", err)
	}
	return strings.Join(parts, "\n\n"), string(prompt), agent, nil
}
