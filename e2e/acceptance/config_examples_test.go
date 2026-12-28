//go:build acceptance

package acceptance

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// oldCommandLine matches the command lines FR-006 and FR-008 retired (AC-005).
var oldCommandLine = regexp.MustCompile("m-factory[ \t]+(runner[ \t]+(start|check)|agent-log|agent|push|pr|merge|verdict|gate|sandbox|kubernetes[ \t]+install)\\b")

// validateFactory runs m-factory factory validate --config <config> with a
// clean environment and returns the result.
func validateFactory(t *testing.T, config string) result {
	t.Helper()
	factory, _ := binaries(t)
	home := scratchDir(t)
	return run(t, home, cleanEnv(home), time.Minute, factory, "factory", "validate", "--config", config)
}

// runnerCheckLoadsConfig runs m-runner check against a closed port. The run
// must get past loading runner.yaml (it needs the env variables named there)
// and fail only on the network, so a config format change shows as a load
// error instead.
func runnerCheckLoadsConfig(t *testing.T, config string) {
	t.Helper()
	_, runner := binaries(t)
	home := scratchDir(t)
	env := cleanEnv(home, "ANTHROPIC_API_KEY=fixture", "GITEA_TOKEN=fixture")
	out := run(t, home, env, time.Minute, runner, "check", "--config", config, "--repo", "owner/name", "--url", "http://127.0.0.1:1")
	if out.timedOut {
		t.Fatalf("m-runner check did not finish: %s", out)
	}
	// The failure goes to stdout; stderr has the summary line.
	combined := out.stdout + out.stderr
	if out.code != 2 || !strings.Contains(combined, "connection refused") {
		t.Errorf("m-runner check with %s: want the network failure (exit 2, connection refused), got %s", config, out)
	}
	for _, loadError := range []string{"read config", "parse", "unknown field", "env:", "token_file"} {
		if strings.Contains(combined, loadError) {
			t.Errorf("m-runner check could not load %s (%q): %s", config, loadError, out)
		}
	}
}

// TC-060 (AC-015, NFR-001): controlplane/templates/config.yaml with its factory
// validates, and runner.yaml loads in m-runner check.
func TestAC015_ShippedExamplesLoad(t *testing.T) {
	examples := filepath.Join(repoRoot(t), "controlplane", "templates")
	if out := validateFactory(t, filepath.Join(examples, "config.yaml")); out.code != 0 || !strings.Contains(out.stdout, "Valid factory files") {
		t.Errorf("m-factory factory validate on the shipped example: %s", out)
	}
	runnerCheckLoadsConfig(t, filepath.Join(examples, "runner.yaml"))
}

// TC-061 (AC-015, NFR-001): config.yaml, runner.yaml and the factory of
// main@60e9da6 (copied to testdata unchanged) still load, so the file formats
// did not change.
func TestAC015_BaselineConfigFilesStillLoad(t *testing.T) {
	baseline, err := filepath.Abs(filepath.Join("testdata", "baseline-examples"))
	if err != nil {
		t.Fatal(err)
	}
	if out := validateFactory(t, filepath.Join(baseline, "config.yaml")); out.code != 0 || !strings.Contains(out.stdout, "Valid factory files") {
		t.Errorf("m-factory factory validate on the baseline config.yaml: %s", out)
	}
	runnerCheckLoadsConfig(t, filepath.Join(baseline, "runner.yaml"))
}

// TC-062 (AC-015, FR-004): m-factory init writes a configuration that both
// programs accept.
func TestAC015_InitWritesLoadableConfiguration(t *testing.T) {
	factory, _ := binaries(t)
	home := scratchDir(t)
	target := filepath.Join(home, "factory-dir")
	out := run(t, home, cleanEnv(home), time.Minute, factory, "init", target)
	if out.code != 0 {
		t.Fatalf("m-factory init: %s", out)
	}
	for _, name := range []string{"config.yaml", "runner.yaml"} {
		if _, err := os.Stat(filepath.Join(target, name)); err != nil {
			t.Fatalf("init did not write %s: %v", name, err)
		}
	}
	// What init prints and writes must name the new commands (FR-008, AC-005).
	if !strings.Contains(out.stdout, "m-runner start") {
		t.Errorf("init's next steps do not tell to run m-runner start:\n%s", out.stdout)
	}
	if err := filepath.WalkDir(target, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		body, err := os.ReadFile(path)
		if err == nil && oldCommandLine.Match(body) {
			t.Errorf("init wrote old command lines into %s", path)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if oldCommandLine.MatchString(out.stdout + out.stderr) {
		t.Errorf("init prints old command lines:\n%s", out.stdout+out.stderr)
	}
	if out := validateFactory(t, filepath.Join(target, "config.yaml")); out.code != 0 {
		t.Errorf("factory validate on the initialised directory: %s", out)
	}
	runnerCheckLoadsConfig(t, filepath.Join(target, "runner.yaml"))
}

// TC-063 (AC-017, FR-015): the examples tests moved to e2e/examples and still
// run (the four documentation tests are among them and pass).
func TestAC017_ExamplesTestsRunInE2E(t *testing.T) {
	dir := filepath.Join(repoRoot(t), "e2e")
	out := goTool(t, dir, 15*time.Minute, "test", "-count=1", "-v", "./examples/...")
	if out.code != 0 {
		t.Fatalf("go test ./examples/... in e2e: %s", out)
	}
	for _, name := range []string{"TestExampleConfigsAndFactoryLoad", "TestWorkedExamplePipelinesLoad", "TestPipelineGalleryLoads", "TestAllDocLinksResolve"} {
		if !strings.Contains(out.stdout, "--- PASS: "+name) {
			t.Errorf("%s did not pass or did not run:\n%s", name, out.stdout)
		}
	}
}
