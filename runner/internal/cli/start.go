package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/codedone-organization/m-factory/runner/agentrunner"
	"github.com/codedone-organization/m-factory/runner/config"
	"github.com/codedone-organization/m-factory/shared/configfile"
	"github.com/codedone-organization/m-factory/shared/forge"
	"github.com/codedone-organization/m-factory/shared/harness"
	"github.com/spf13/cobra"
)

func newStartCommand(options *commandOptions) *cobra.Command {
	return &cobra.Command{
		Use:   "start",
		Short: "Start taking work from the control plane",
		Args:  cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			runnerConfig, executor, err := loadRunner(command.Context(), options)
			if err != nil {
				return err
			}
			daemon, err := agentrunner.NewDaemon(runnerConfig, executor, options.stderr)
			if err != nil {
				return err
			}
			fmt.Fprintf(options.stderr, "m-runner: runner connecting to %s\n", runnerConfig.ControlPlane)
			logRunnerStartup(options.stderr, runnerConfig, daemon)
			return daemon.Run(command.Context())
		},
	}
}

func newCheckCommand(options *commandOptions) *cobra.Command {
	var repository, forgeName, forgeURL, giteaURL string
	check := &cobra.Command{
		Use:   "check",
		Short: "Run one step that reaches a repository, to prove this runner works",
		Long: "Run one step that reaches a repository with this runner's GITEA_TOKEN or GITHUB_TOKEN, and\n" +
			"check that the token can neither push to nor merge into the repository's protected default branch.",
		Args: cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			kind, err := forge.ParseKind(forgeName)
			if err != nil {
				return err
			}
			if forgeURL == "" && kind == forge.Gitea {
				forgeURL = giteaURL
			}
			if forgeURL == "" {
				forgeURL = os.Getenv("M_FACTORY_FORGE_URL")
			}
			if forgeURL == "" && kind == forge.Gitea {
				forgeURL = os.Getenv("M_FACTORY_GITEA_URL")
			}
			if forgeURL == "" {
				forgeURL = kind.DefaultURL()
			}
			if forgeURL == "" {
				return errors.New("set --gitea-url (or M_FACTORY_GITEA_URL) to the Gitea instance the repository lives on, or --forge github for GitHub")
			}
			runnerConfig, executor, err := loadRunner(command.Context(), options)
			if err != nil {
				return err
			}
			return agentrunner.Check(command.Context(), executor, runnerConfig, kind, repository, forgeURL, options.stdout)
		},
	}
	check.Flags().StringVar(&repository, "repo", "", "repository to reach, as owner/name")
	check.Flags().StringVar(&forgeName, "forge", "gitea", "the code host the repository lives on: gitea or github")
	check.Flags().StringVar(&forgeURL, "url", "", "the code host's URL (default $M_FACTORY_FORGE_URL; https://github.com for --forge github)")
	check.Flags().StringVar(&giteaURL, "gitea-url", "", "the Gitea instance, such as https://gitea.example.com (default $M_FACTORY_GITEA_URL)")
	_ = check.MarkFlagRequired("repo")
	return check
}

func loadRunner(ctx context.Context, options *commandOptions) (config.Runner, agentrunner.Executor, error) {
	runnerConfig, err := config.LoadRunner(options.configPath)
	if err != nil {
		return config.Runner{}, nil, err
	}
	if runnerConfig.Kubernetes != nil {
		executor, err := agentrunner.NewKubernetes(runnerConfig)
		return runnerConfig, executor, err
	}
	if runnerConfig.Docker != nil {
		executor, err := agentrunner.NewDocker(ctx, runnerConfig, options.stderr)
		return runnerConfig, executor, err
	}
	executor, err := agentrunner.NewLocal(runnerConfig)
	if err == nil && strings.TrimSpace(os.Getenv(configfile.GiteaTokenEnv)) == "" && strings.TrimSpace(os.Getenv(configfile.GitHubTokenEnv)) == "" {
		fmt.Fprintln(options.stderr, "m-runner: warning: neither "+configfile.GiteaTokenEnv+" nor "+configfile.GitHubTokenEnv+" is set; runs on a repository will fail until the runner has the runner account's token for its code host")
	}
	return runnerConfig, executor, err
}

func logRunnerStartup(stderr io.Writer, runnerConfig config.Runner, daemon *agentrunner.Daemon) {
	harnesses, probed := daemon.InstalledHarnesses()
	harnessSummary := "unprobed (" + runnerConfig.Kind() + ")"
	if probed {
		if len(harnesses) == 0 {
			harnessSummary = "none"
		} else {
			harnessSummary = strings.Join(harnesses, ", ")
		}
	}
	labelSummary := "none"
	if len(runnerConfig.Labels) > 0 {
		labelSummary = strings.Join(runnerConfig.Labels, ", ")
	}
	fmt.Fprintf(stderr, "m-runner: runner harnesses: %s; labels: %s\n", harnessSummary, labelSummary)
	if probed && len(harnesses) == 0 {
		if runnerConfig.Kind() == "local" {
			fmt.Fprintf(stderr, "m-runner: warning: no agent harnesses found on PATH (checked: %s); install a supported agent CLI and ensure it is on PATH\n", strings.Join(harness.Names(), ", "))
		} else {
			fmt.Fprintf(stderr, "m-runner: warning: no agent harnesses found in runner image (checked: %s); agent steps will not be scheduled to this runner\n", strings.Join(harness.Names(), ", "))
		}
	}
}
