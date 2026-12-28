// Package agentrunner takes runs from the control plane and executes them.
package agentrunner

import (
	"context"

	"github.com/codedone-organization/m-factory/runner/runner"
	"github.com/codedone-organization/m-factory/shared/protocol"
)

// Executor hides where an agent runs. Cancelling ctx stops the run.
type Executor interface {
	Execute(ctx context.Context, request protocol.RunRequest) runner.RunResult
}
