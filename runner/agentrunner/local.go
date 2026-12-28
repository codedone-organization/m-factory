package agentrunner

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/codedone-organization/m-factory/runner/config"
	"github.com/codedone-organization/m-factory/runner/runner"
	"github.com/codedone-organization/m-factory/shared/protocol"
)

// The only variables a step inherits from the runner, besides the runner's env.
var environmentAllowlist = []string{"PATH", "LANG", "TMPDIR", "HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "http_proxy", "https_proxy", "no_proxy", "SSL_CERT_FILE", "SSL_CERT_DIR", "NODE_EXTRA_CA_CERTS"}

// A login run keeps the OS user's identity, so a tool can find its login.
var loginAllowlist = []string{"USER", "LOGNAME"}

// Local runs each step as a process on this machine, in a private directory.
type Local struct {
	config config.Runner
	getenv func(string) string
}

// NewLocal checks that every variable this runner passes to steps is set.
// GITEA_TOKEN or GITHUB_TOKEN, the runner account's token for the run's code
// host, is read for each run that works on a repository.
func NewLocal(runnerConfig config.Runner) (*Local, error) {
	local := &Local{config: runnerConfig, getenv: os.Getenv}
	for _, name := range runnerConfig.Env {
		if local.getenv(name) == "" {
			return nil, fmt.Errorf("env: %s is not set; export %s, remove it from env in runner.yaml, or set env: [] and login: true in runner.yaml to use a local CLI login", name, name)
		}
	}
	return local, nil
}

func (l *Local) environment(names []string) []string {
	environment := []string{}
	for _, name := range names {
		if value := l.getenv(name); value != "" {
			environment = append(environment, name+"="+value)
		}
	}
	return environment
}

func (l *Local) workspaceOptions(request protocol.RunRequest, root string) (runner.WorkspaceOptions, error) {
	token, err := runner.RunToken(request, l.getenv)
	if err != nil {
		return runner.WorkspaceOptions{}, err
	}
	options := runner.WorkspaceOptions{Request: request, Root: root, Token: token, Home: filepath.Join(root, "home")}
	options.Environment = append(l.environment(environmentAllowlist), l.environment(l.config.Env)...)
	if l.config.Login {
		options.Environment = append(options.Environment, l.environment(loginAllowlist)...)
		home, err := os.UserHomeDir()
		if err != nil {
			return options, fmt.Errorf("find user home directory: %w", err)
		}
		options.Home = home
	}
	return options, nil
}

// Execute prepares an empty workspace, runs the steps and removes the
// workspace and private home, including anything a step wrote there.
func (l *Local) Execute(ctx context.Context, request protocol.RunRequest) runner.RunResult {
	failure := func(err error) runner.RunResult {
		state := runner.StateFailed
		if ctx.Err() != nil {
			state = runner.StateCancelled
		}
		return runner.RunResult{State: state, Error: err.Error()}
	}
	if !protocol.ValidRunID(request.RunID) {
		return failure(fmt.Errorf("invalid run ID %q", request.RunID))
	}
	// Recovery must be able to find a run even if the daemon dies while
	// preparing its workspace, before RunSteps opens the event log.
	if err := os.MkdirAll(filepath.Join(l.config.DataDirectory, "runs", request.RunID), 0o700); err != nil {
		return failure(err)
	}
	root := filepath.Join(l.config.DataDirectory, "work", request.RunID)
	if err := os.MkdirAll(root, 0o700); err != nil {
		return failure(err)
	}
	defer os.RemoveAll(root)
	options, err := l.workspaceOptions(request, root)
	if err != nil {
		return failure(err)
	}
	workspace, err := runner.PrepareWorkspace(options)
	if err != nil {
		return failure(err)
	}
	return runner.RunSteps(ctx, request, workspace, l.config.DataDirectory)
}
