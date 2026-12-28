package cli

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/codedone-organization/m-factory/runner/runner"
	"github.com/codedone-organization/m-factory/shared/program"
	"github.com/spf13/cobra"
)

type commandOptions struct {
	configPath string
	stdin      io.Reader
	stdout     io.Writer
	stderr     io.Writer
	version    string
}

func Execute(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer, version string) int {
	options := &commandOptions{stdin: stdin, stdout: stdout, stderr: stderr, version: version}
	root := newRootCommand(options)
	root.SetArgs(args)
	root.SetIn(stdin)
	root.SetOut(stdout)
	root.SetErr(stderr)
	err := root.ExecuteContext(ctx)
	var outcome *runner.OutcomeError
	if errors.As(err, &outcome) {
		fmt.Fprintf(stderr, "m-runner: %s\n", outcome.Error())
		return outcome.ExitCode
	}
	return program.ExitCode(err, stderr, "m-runner")
}

func newRootCommand(options *commandOptions) *cobra.Command {
	root := &cobra.Command{
		Use:           "m-runner",
		Short:         "Run the steps of M-Factory jobs for a control plane",
		SilenceErrors: true,
		SilenceUsage:  true,
	}
	root.PersistentFlags().StringVar(&options.configPath, "config", "", "configuration file (default runner.yaml in the current directory)")
	root.AddGroup(
		&cobra.Group{ID: "core", Title: "Core Commands:"},
		&cobra.Group{ID: "admin", Title: "Administration Commands:"},
		&cobra.Group{ID: "steps", Title: "Pipeline Step Helpers:"},
	)
	addGrouped := func(groupID string, cmds ...*cobra.Command) {
		for _, cmd := range cmds {
			cmd.GroupID = groupID
			root.AddCommand(cmd)
		}
	}
	addGrouped("core",
		newStartCommand(options),
		newCheckCommand(options),
	)
	addGrouped("admin",
		newKubernetesCommand(options),
		&cobra.Command{
			Use:   "version",
			Short: "Print the M-Factory version",
			Args:  cobra.NoArgs,
			Run: func(_ *cobra.Command, _ []string) {
				fmt.Fprintln(options.stdout, options.version)
			},
		},
	)
	addGrouped("steps",
		newAgentCommand(options),
		newAgentLogCommand(options),
		newPushCommand(options),
		newPRCommand(options),
		newMergeCommand(options),
		newVerdictCommand(options),
		newGateCommand(options),
	)
	root.AddCommand(newSandboxCommand(options))
	return root
}
