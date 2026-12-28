package e2e

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	runnerconfig "github.com/codedone-organization/m-factory/runner/config"
)

// mFactoryInit runs the built m-factory init in directory with args, with an
// empty home, and fails the test when it does not succeed.
func mFactoryInit(t *testing.T, directory string, args ...string) {
	t.Helper()
	command := exec.Command(filepath.Join(mFactoryBin, "m-factory"), append([]string{"init"}, args...)...)
	command.Dir = directory
	command.Env = append(os.Environ(), "HOME="+t.TempDir())
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("m-factory init %v: %v\n%s", args, err, output)
	}
}

// TestInitWritesARunnerConfigurationThatLoads checks that the runner.yaml
// m-factory init writes is one m-runner reads: in the current directory, in
// a named one, and after init restores a lost runner token.
func TestInitWritesARunnerConfigurationThatLoads(t *testing.T) {
	current := t.TempDir()
	mFactoryInit(t, current)
	parent := t.TempDir()
	mFactoryInit(t, parent, "my-m-factory")
	named := filepath.Join(parent, "my-m-factory")
	if err := os.Remove(filepath.Join(current, ".m-factory", "runner.token")); err != nil {
		t.Fatal(err)
	}
	mFactoryInit(t, current)
	for _, directory := range []string{current, named} {
		if _, err := runnerconfig.LoadRunner(filepath.Join(directory, "runner.yaml")); err != nil {
			t.Fatal(err)
		}
	}
}

// TestInitFlagsPrePopulateRunnerConfiguration checks that init --login
// writes a runner.yaml that m-runner reads as a local CLI login with no env.
func TestInitFlagsPrePopulateRunnerConfiguration(t *testing.T) {
	directory := t.TempDir()
	mFactoryInit(t, directory, "--repo", "owner/name", "--handle", "bot", "--login")
	runnerCfg, err := runnerconfig.LoadRunner(filepath.Join(directory, "runner.yaml"))
	if err != nil {
		t.Fatalf("load runner.yaml: %v", err)
	}
	if !runnerCfg.Login || len(runnerCfg.Env) != 0 {
		t.Fatalf("runner login = %v, env = %v, want login=true and empty env", runnerCfg.Login, runnerCfg.Env)
	}
}
