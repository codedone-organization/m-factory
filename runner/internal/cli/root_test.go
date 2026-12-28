package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// inTempDirectory runs the test from an empty directory, with an empty home.
func inTempDirectory(t *testing.T) string {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	directory := t.TempDir()
	t.Chdir(directory)
	return directory
}

func TestCommandsReadConfigurationFromTheCurrentDirectory(t *testing.T) {
	directory := inTempDirectory(t)
	if err := os.WriteFile(filepath.Join(directory, "runner.yaml"), []byte("control_plane: http://127.0.0.1:7331\ntoken_file: runner.token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	exitCode := Execute(t.Context(), []string{"kubernetes", "install"}, strings.NewReader(""), &bytes.Buffer{}, &stderr, "test")
	if exitCode != 2 || !strings.Contains(stderr.String(), "runner.yaml has no kubernetes: section configured") {
		t.Fatalf("exit code = %d, stderr = %q", exitCode, stderr.String())
	}
}

func TestCommandsExplainAMissingConfiguration(t *testing.T) {
	inTempDirectory(t)
	old := filepath.Join(os.Getenv("HOME"), ".m-factory")
	if err := os.MkdirAll(old, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(old, "runner.toml"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	exitCode := Execute(t.Context(), []string{"start"}, strings.NewReader(""), &bytes.Buffer{}, &stderr, "test")
	if exitCode != 2 || !strings.HasPrefix(stderr.String(), "m-runner: ") || !strings.Contains(stderr.String(), "no runner.yaml in") || !strings.Contains(stderr.String(), "m-factory init") || !strings.Contains(stderr.String(), "Older versions kept it in "+old) {
		t.Fatalf("exit code = %d, stderr = %q", exitCode, stderr.String())
	}
}

func TestVersion(t *testing.T) {
	var stdout bytes.Buffer
	if exitCode := Execute(t.Context(), []string{"version"}, strings.NewReader(""), &stdout, &bytes.Buffer{}, "v1.2.3"); exitCode != 0 {
		t.Fatalf("exit code = %d", exitCode)
	}
	if stdout.String() != "v1.2.3\n" {
		t.Fatalf("stdout = %q", stdout.String())
	}
}

// TestControlPlaneCommandsAreUnknown keeps m-runner to the runner's commands:
// configuring and running the control plane is m-factory's.
func TestControlPlaneCommandsAreUnknown(t *testing.T) {
	for _, name := range []string{"init", "reload", "token", "invite", "user", "factory", "healthcheck", "runner"} {
		var stderr bytes.Buffer
		if exitCode := Execute(t.Context(), []string{name}, strings.NewReader(""), &bytes.Buffer{}, &stderr, "test"); exitCode != 2 || !strings.Contains(stderr.String(), "m-runner: unknown command") {
			t.Fatalf("%s: exit code = %d, stderr = %q", name, exitCode, stderr.String())
		}
	}
}

func TestKubernetesCommandReadsRunnerConfiguration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runner.yaml")
	if err := os.WriteFile(path, []byte("executors:\n  codex:\n    command: [codex]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	exitCode := Execute(t.Context(), []string{"kubernetes", "install", "--config=" + path}, strings.NewReader(""), &bytes.Buffer{}, &stderr, "test")
	if exitCode != 2 || !strings.Contains(stderr.String(), "unknown key executors") {
		t.Fatalf("exit code = %d, stderr = %q", exitCode, stderr.String())
	}
}
