package cli

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"github.com/codedone-organization/m-factory/controlplane/config"
)

func TestInitWarnsWhenFlagsIgnoredOnExistingConfig(t *testing.T) {
	dir := t.TempDir()

	// Initial run creates starter files without flags.
	var firstOut, firstErr bytes.Buffer
	if code := Execute(t.Context(), []string{"init", dir}, strings.NewReader(""), &firstOut, &firstErr, "test"); code != 0 {
		t.Fatalf("first init exit %d: %s", code, firstErr.String())
	}

	// Second run passes --repo, --handle, and --login against existing files.
	var secondOut, secondErr bytes.Buffer
	if code := Execute(t.Context(), []string{"init", "--repo", "acme/app", "--handle", "bot", "--login", dir}, strings.NewReader(""), &secondOut, &secondErr, "test"); code != 0 {
		t.Fatalf("second init exit %d: %s", code, secondErr.String())
	}
	out := secondOut.String()
	if !strings.Contains(out, "note: config.yaml already existed, so --gitea-url/--handle/--repo flags were not applied") {
		t.Fatalf("expected note for kept config.yaml, got:\n%s", out)
	}
	if !strings.Contains(out, "note: runner.yaml already existed, so --login was not applied") {
		t.Fatalf("expected note for kept runner.yaml, got:\n%s", out)
	}
	if !strings.Contains(out, "Set gitea.handle and repositories in config.yaml") {
		t.Fatalf("expected Next steps to still mention config.yaml when it was kept, got:\n%s", out)
	}
}

func TestInitOmitsCDWhenTargetIsWorkingDirectory(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)

	var out, errOut bytes.Buffer
	if code := Execute(t.Context(), []string{"init", "./"}, strings.NewReader(""), &out, &errOut, "test"); code != 0 {
		t.Fatalf("init exit %d: %s", code, errOut.String())
	}
	if strings.Contains(out.String(), "cd ./") {
		t.Fatalf("init should not print redundant cd step for cwd, got:\n%s", out.String())
	}
}

func TestInitGiteaURL(t *testing.T) {
	directory := t.TempDir()
	var out, stderr bytes.Buffer
	if code := Execute(t.Context(), []string{"init", "--gitea-url", "https://gitea.example.com/", directory}, strings.NewReader(""), &out, &stderr, "test"); code != 0 {
		t.Fatalf("init exit %d: %s", code, stderr.String())
	}
	cfg, err := config.LoadConfig(filepath.Join(directory, "config.yaml"))
	if err != nil || cfg.Gitea.URL != "https://gitea.example.com" {
		t.Fatalf("gitea.url = %q, err = %v", cfg.Gitea.URL, err)
	}
	stderr.Reset()
	if code := Execute(t.Context(), []string{"init", "--gitea-url", "gitea.example.com", t.TempDir()}, strings.NewReader(""), &out, &stderr, "test"); code == 0 || !strings.Contains(stderr.String(), "--gitea-url") {
		t.Fatalf("init with a bad URL exit %d: %s", code, stderr.String())
	}
}
