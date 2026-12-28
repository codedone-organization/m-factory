package agentrunner

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/codedone-organization/m-factory/runner/config"
	"github.com/codedone-organization/m-factory/runner/runner"
	"github.com/codedone-organization/m-factory/shared/forge"
	"github.com/codedone-organization/m-factory/shared/protocol"
)

// checkStep proves a step can reach the repository with the runner's token.
const checkStep = `git ls-remote "$M_FACTORY_FORGE_URL/$M_FACTORY_REPOSITORY.git" HEAD > /dev/null`

// Check runs one real step on this runner and prints whether it worked. The run
// first checks that the runner's token can neither push to nor merge into the
// repository's default branch, as every run does.
func Check(ctx context.Context, executor Executor, runnerConfig config.Runner, kind forge.Kind, repository, forgeURL string, output io.Writer) error {
	random := make([]byte, 12)
	if _, err := rand.Read(random); err != nil {
		return err
	}
	runID := "run_" + hex.EncodeToString(random)
	result := executor.Execute(ctx, protocol.RunRequest{
		RunID:         runID,
		TicketID:      "check",
		Preset:        "check",
		Repository:    repository,
		Forge:         string(kind),
		ForgeURL:      forgeURL,
		Branch:        "m-factory/check-" + hex.EncodeToString(random[:4]),
		Vars:          map[string]string{"repo": repository},
		Prompt:        "This is a setup check.",
		Steps:         []protocol.Step{{Name: "reach-repository", Run: checkStep}},
		TimeoutMillis: time.Minute.Milliseconds(),
		GitName:       "m-factory-check",
		GitEmail:      "m-factory-check@localhost",
	})
	_ = os.RemoveAll(filepath.Join(runnerConfig.DataDirectory, "runs", runID))
	if result.State != runner.StateSucceeded {
		fmt.Fprintf(output, "failed: %s\n", result.Error)
		return errors.New("runner check failed")
	}
	fmt.Fprintf(output, "ok: a step reached %s, with %d variables from env\n", repository, len(runnerConfig.EffectiveEnv()))
	return nil
}
