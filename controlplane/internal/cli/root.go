package cli

import (
	"context"
	"errors"
	"fmt"
	"io"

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
	return program.ExitCode(root.ExecuteContext(ctx), stderr, "m-factory")
}

func newRootCommand(options *commandOptions) *cobra.Command {
	root := &cobra.Command{
		Use:           "m-factory",
		Short:         "Assign work to coding agents and track every run",
		SilenceErrors: true,
		SilenceUsage:  true,
	}
	root.PersistentFlags().StringVar(&options.configPath, "config", "", "configuration file (default config.yaml in the current directory)")
	root.AddGroup(
		&cobra.Group{ID: "core", Title: "Core Commands:"},
		&cobra.Group{ID: "admin", Title: "Administration Commands:"},
	)
	addGrouped := func(groupID string, cmds ...*cobra.Command) {
		for _, cmd := range cmds {
			cmd.GroupID = groupID
			root.AddCommand(cmd)
		}
	}
	addGrouped("core",
		newInitCommand(options),
		newStartCommand(options),
		newReloadCommand(options),
	)
	addGrouped("admin",
		newTokenCommand(options),
		newInviteCommand(options),
		newUserCommand(options),
		newFactoryCommand(options),
		newHealthcheckCommand(options),
		&cobra.Command{
			Use:   "version",
			Short: "Print the M-Factory version",
			Args:  cobra.NoArgs,
			Run: func(_ *cobra.Command, _ []string) {
				fmt.Fprintln(options.stdout, options.version)
			},
		},
	)
	root.AddCommand(newRunnerCommand())
	return root
}

// newRunnerCommand answers the runner commands m-factory used to have: the
// runner is its own program, m-runner, now.
func newRunnerCommand() *cobra.Command {
	return &cobra.Command{
		Use:                "runner",
		Hidden:             true,
		DisableFlagParsing: true,
		Args:               cobra.ArbitraryArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			return errors.New("the runner is its own program now: run m-runner start to take work, or m-runner check to prove a runner works")
		},
	}
}
