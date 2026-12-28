package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/codedone-organization/m-factory/shared/forge"
	"github.com/codedone-organization/m-factory/shared/protocol"
	"github.com/codedone-organization/m-factory/shared/ship"
	"github.com/spf13/cobra"
)

// stepRepo is the job's repository on its code host, reached with the step's
// own credentials. The runner sets them for every step of a run on a
// repository: M_FACTORY_FORGE, M_FACTORY_FORGE_URL, M_FACTORY_REPOSITORY and
// the host's token.
func stepRepo(command string) (*forge.Repo, error) {
	kind, err := forge.ParseKind(os.Getenv("M_FACTORY_FORGE"))
	if err != nil {
		return nil, fmt.Errorf("m-runner %s: M_FACTORY_FORGE: %w", command, err)
	}
	baseURL, repository := os.Getenv("M_FACTORY_FORGE_URL"), os.Getenv("M_FACTORY_REPOSITORY")
	if baseURL == "" || repository == "" {
		return nil, errors.New("m-runner " + command + " runs inside a step of a job on a repository, where M_FACTORY_FORGE_URL and M_FACTORY_REPOSITORY are set")
	}
	token := os.Getenv(kind.TokenEnv())
	if token == "" {
		return nil, errors.New("m-runner " + command + ": " + kind.TokenEnv() + " is not set in this step")
	}
	host, err := forge.New(kind, baseURL, token, forge.WithAccount(forge.RunnerAccount))
	if err != nil {
		return nil, err
	}
	return forge.NewRepo(host, repository), nil
}

func stepBranch(command string) (string, error) {
	branch := os.Getenv("M_FACTORY_BRANCH")
	if branch == "" {
		return "", errors.New("m-runner " + command + " runs inside a step, where M_FACTORY_BRANCH is set")
	}
	return branch, nil
}

// reportConflict records, for the runner, that the pull request just opened
// conflicts with its base branch, and tells the agent not to resolve it here.
// A failure to tell is only logged: the control plane's merge watch still
// sees the conflict and hands the job back, a minute later.
func reportConflict(command *cobra.Command, options *commandOptions, repo *forge.Repo, pr *forge.PRRef, base string) {
	control := os.Getenv("M_FACTORY_DIR")
	if control == "" {
		return
	}
	conflict, err := ship.RecordConflict(command.Context(), repo, control, pr, base)
	if err != nil {
		fmt.Fprintf(options.stderr, "m-runner pr open: %v\n", err)
		return
	}
	if conflict != nil {
		fmt.Fprintf(options.stderr, "m-runner pr open: %s Do not resolve the conflict, push or change code in this step: finish the step as usual.\n", ship.ConflictSummary(*conflict))
	}
}

// newPRCommand gives steps and agents what they need from the job's pull
// request, in place of a code-host CLI.
func newPRCommand(options *commandOptions) *cobra.Command {
	root := &cobra.Command{Use: "pr", Short: "Open, read or label the job's pull request, inside a step"}

	var title, bodyFile string
	open := &cobra.Command{
		Use:   "open",
		Short: "Open a pull request for $M_FACTORY_BRANCH, or update the one it has",
		Long: "Open a ready-for-review pull request from $M_FACTORY_BRANCH into $M_FACTORY_BASE_BRANCH, or the " +
			"repository's default branch when that is empty. When the branch already has an open pull request, " +
			"its title and body are replaced instead. Prints the pull request's URL. When the pull request " +
			"conflicts with its base branch, it records that in $M_FACTORY_DIR/" + protocol.MergeConflictFile + ": " +
			"the run then ends after this step and M-Factory hands the job back to the agent to resolve the conflict.",
		Args: cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			if strings.TrimSpace(title) == "" {
				return errors.New("m-runner pr open: --title is required")
			}
			body := ""
			if bodyFile != "" {
				content, err := os.ReadFile(bodyFile)
				if err != nil {
					return fmt.Errorf("m-runner pr open: read --body-file: %w", err)
				}
				body = string(content)
			}
			repo, err := stepRepo("pr open")
			if err != nil {
				return err
			}
			branch, err := stepBranch("pr open")
			if err != nil {
				return err
			}
			base := os.Getenv("M_FACTORY_BASE_BRANCH")
			pr, err := repo.OpenPR(command.Context(), forge.NewPR{Head: branch, Base: base, Title: strings.TrimSpace(title), Body: body})
			if err != nil {
				return err
			}
			fmt.Fprintln(options.stdout, pr.URL)
			reportConflict(command, options, repo, pr, base)
			return nil
		},
	}
	open.Flags().StringVar(&title, "title", "", "the pull request's title")
	open.Flags().StringVar(&bodyFile, "body-file", "", "a file holding the pull request's description, in Markdown")
	root.AddCommand(open)

	root.AddCommand(&cobra.Command{
		Use:   "view",
		Short: "Print the pull request on $M_FACTORY_BRANCH as JSON",
		Long:  "Print the number, url, state (OPEN, CLOSED or MERGED), head commit and labels of the pull request on $M_FACTORY_BRANCH, as JSON. It fails when the branch has none.",
		Args:  cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			repo, err := stepRepo("pr view")
			if err != nil {
				return err
			}
			branch, err := stepBranch("pr view")
			if err != nil {
				return err
			}
			pr, err := repo.FindPR(command.Context(), branch)
			if err != nil {
				return err
			}
			if pr == nil {
				return fmt.Errorf("no pull request found for branch %q", branch)
			}
			labels := make([]string, len(pr.Labels))
			for i, label := range pr.Labels {
				labels[i] = label.Name
			}
			encoder := json.NewEncoder(options.stdout)
			return encoder.Encode(map[string]any{"number": pr.Number, "url": pr.URL, "state": pr.State, "head": pr.Head, "labels": labels})
		},
	})

	var color, description string
	label := &cobra.Command{
		Use:   "label NAME",
		Short: "Add a label to the pull request on $M_FACTORY_BRANCH, creating it when the repository has none",
		Args:  cobra.ExactArgs(1),
		RunE: func(command *cobra.Command, args []string) error {
			repo, err := stepRepo("pr label")
			if err != nil {
				return err
			}
			branch, err := stepBranch("pr label")
			if err != nil {
				return err
			}
			pr, err := repo.FindPR(command.Context(), branch)
			if err != nil {
				return err
			}
			if pr == nil {
				return fmt.Errorf("no pull request found for branch %q", branch)
			}
			found, err := repo.EnsureLabel(command.Context(), args[0], color, description)
			if err != nil {
				return err
			}
			return repo.AddLabels(command.Context(), pr.Number, found)
		},
	}
	label.Flags().StringVar(&color, "color", "ededed", "the label's color, as six hex digits, when it is created")
	label.Flags().StringVar(&description, "description", "", "the label's description, when it is created")
	root.AddCommand(label)
	return root
}
