package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestRootHelpGroupsCommands(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := Execute(t.Context(), []string{"--help"}, strings.NewReader(""), &stdout, &stderr, "test")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr.String())
	}
	out := stdout.String()
	for _, heading := range []string{"Core Commands:", "Administration Commands:", "Pipeline Step Helpers:"} {
		if !strings.Contains(out, heading) {
			t.Fatalf("root --help missing group heading %q:\n%s", heading, out)
		}
	}
	var listed []string
	for _, command := range newRootCommand(&commandOptions{}).Commands() {
		if !command.Hidden {
			listed = append(listed, command.Name())
		}
	}
	slices.Sort(listed)
	if want := []string{"agent", "agent-log", "check", "gate", "kubernetes", "merge", "pr", "push", "start", "verdict", "version"}; !slices.Equal(listed, want) {
		t.Fatalf("commands = %v, want %v", listed, want)
	}
	if strings.Contains(out, "sandbox") {
		t.Fatalf("root --help lists the hidden sandbox command:\n%s", out)
	}
}

func TestKubernetesInstallErrorsWhenSectionMissing(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "runner.yaml")
	content := "control_plane: http://127.0.0.1:7331\ntoken_file: runner.token\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	code := Execute(t.Context(), []string{"kubernetes", "install", "--config=" + path}, strings.NewReader(""), &stdout, &stderr, "test")
	if code != 2 {
		t.Fatalf("exit code = %d, want 2 (stdout=%q stderr=%q)", code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stderr.String(), "no kubernetes: section configured") {
		t.Fatalf("stderr = %q, want missing kubernetes section guidance", stderr.String())
	}
}

func TestMergeHelpUsesPipelinesTerminology(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := Execute(t.Context(), []string{"merge", "--help"}, strings.NewReader(""), &stdout, &stderr, "test")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr.String())
	}
	out := stdout.String()
	if !strings.Contains(out, "for pipelines with no review step") {
		t.Fatalf("merge --help = %q, want updated pipelines terminology", out)
	}
}
