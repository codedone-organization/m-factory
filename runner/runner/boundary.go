package runner

import (
	"context"
	"fmt"

	"github.com/codedone-organization/m-factory/shared/forge"
	"github.com/codedone-organization/m-factory/shared/protocol"
)

// checkBoundary stops a run whose runner account could get around M-Factory:
// one that may push to, or merge into, the branch the job targets, or a branch
// that is not protected (on GitHub also a repository admin). Branch
// protection is what keeps an agent from merging without the merge gate, so
// the run fails closed when it cannot tell. It reads the code host, token and
// repository from the step environment, so it checks the account the steps
// really use, wherever they run.
//
// A host in single_account mode has no such boundary by choice: its one
// account both opens and merges pull requests, so the check is skipped.
func checkBoundary(ctx context.Context, request protocol.RunRequest, environment []string) error {
	if request.Repository == "" || request.SingleAccount {
		return nil
	}
	kind, err := forge.ParseKind(lastEnvValue(environment, "M_FACTORY_FORGE"))
	if err != nil {
		return fmt.Errorf("check branch protection: %w", err)
	}
	client, err := forge.New(kind, lastEnvValue(environment, "M_FACTORY_FORGE_URL"), lastEnvValue(environment, kind.TokenEnv()), forge.WithAccount(forge.RunnerAccount))
	if err != nil {
		return fmt.Errorf("check branch protection: %w", err)
	}
	user, err := client.CurrentUser(ctx)
	if err != nil {
		return fmt.Errorf("check branch protection on %s: %w", request.Repository, err)
	}
	access, err := client.BranchAccess(ctx, request.Repository, request.BaseBranch)
	if forge.IsNotFound(err) && request.BaseBranch != "" {
		return fmt.Errorf("target base branch %q does not exist on %s; create and protect it in %s, or start the job on an existing branch", request.BaseBranch, request.Repository, kind.Name())
	}
	if err != nil {
		return fmt.Errorf("check branch protection on %s: %w", request.Repository, err)
	}
	if problem := forge.RunnerProblem(access, user.Login); problem != "" {
		return fmt.Errorf("%s: %s. The run stops here, because an agent with this runner's %s could change %s without the merge gate", request.Repository, problem, kind.TokenEnv(), access.Branch)
	}
	return nil
}

// boundaryCheck is checkBoundary, replaceable in tests.
var boundaryCheck = checkBoundary
