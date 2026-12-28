package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestConfigPipelineAliasesAndConflicts(t *testing.T) {
	write := func(t *testing.T, body string) string {
		t.Helper()
		path := filepath.Join(t.TempDir(), "config.yaml")
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}

	t.Run("server.default_pipeline and gitea_issues.pipeline", func(t *testing.T) {
		path := write(t, `server:
  default_pipeline: fast

gitea:
  url: https://gitea.test
  handle: m-factory-bot
  repositories:
    - owner/repo

gitea_issues:
  allowed_users: [alice]
  pipeline: issues-fast
`)
		cfg, err := LoadConfig(path)
		if err != nil {
			t.Fatalf("LoadConfig() error = %v", err)
		}
		if cfg.Server.DefaultPipeline != "fast" || cfg.Server.DefaultPreset != "fast" || cfg.Server.EffectiveDefaultPipeline() != "fast" {
			t.Fatalf("Server default = pipeline:%q preset:%q effective:%q", cfg.Server.DefaultPipeline, cfg.Server.DefaultPreset, cfg.Server.EffectiveDefaultPipeline())
		}
		if cfg.GiteaIssues.Pipeline != "issues-fast" || cfg.GiteaIssues.Preset != "issues-fast" || cfg.GiteaIssues.EffectivePipeline() != "issues-fast" {
			t.Fatalf("GiteaIssues = pipeline:%q preset:%q effective:%q", cfg.GiteaIssues.Pipeline, cfg.GiteaIssues.Preset, cfg.GiteaIssues.EffectivePipeline())
		}
	})

	t.Run("legacy preset keys resolve through accessors", func(t *testing.T) {
		path := write(t, `server:
  default_preset: legacy-default

gitea:
  url: https://gitea.test
  handle: m-factory-bot
  repositories:
    - owner/repo

gitea_issues:
  allowed_users: [alice]
  preset: legacy-issues
`)
		cfg, err := LoadConfig(path)
		if err != nil {
			t.Fatalf("LoadConfig() error = %v", err)
		}
		if cfg.Server.EffectiveDefaultPipeline() != "legacy-default" || cfg.Server.DefaultPipeline != "legacy-default" {
			t.Fatalf("Server = %+v", cfg.Server)
		}
		if cfg.GiteaIssues.EffectivePipeline() != "legacy-issues" || cfg.GiteaIssues.Pipeline != "legacy-issues" {
			t.Fatalf("GiteaIssues = %+v", cfg.GiteaIssues)
		}
	})

	t.Run("rejects setting both primary and alias keys in the same section", func(t *testing.T) {
		cases := []struct {
			name string
			yaml string
			want string
		}{
			{
				name: "server both default_pipeline and default_preset",
				yaml: "server:\n  default_pipeline: fast\n  default_preset: default\n",
				want: "cannot set both default_pipeline and default_preset",
			},
			{
				name: "gitea_issues both pipeline and preset",
				yaml: "gitea:\n  url: https://gitea.test\n  repositories: [owner/repo]\ngitea_issues:\n  allowed_users: [alice]\n  pipeline: fast\n  preset: default\n",
				want: "gitea_issues: cannot set both pipeline and preset",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				_, err := LoadConfig(write(t, tc.yaml))
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("LoadConfig() err = %v, want substring %q", err, tc.want)
				}
			})
		}
	})

	t.Run("direct struct accessors resolve cleanly", func(t *testing.T) {
		if got := (Server{}).EffectiveDefaultPipeline(); got != "default" {
			t.Fatalf("empty Server.EffectiveDefaultPipeline() = %q, want default", got)
		}
		if got := (Server{DefaultPreset: "a"}).EffectiveDefaultPipeline(); got != "a" {
			t.Fatalf("Server{DefaultPreset:a} = %q", got)
		}
		if got := (Server{DefaultPipeline: "b"}).EffectiveDefaultPipeline(); got != "b" {
			t.Fatalf("Server{DefaultPipeline:b} = %q", got)
		}
		if got := (GiteaIssues{Preset: "gp"}).EffectivePipeline(); got != "gp" {
			t.Fatalf("GiteaIssues{Preset:gp} = %q", got)
		}
		if got := (GiteaIssues{Pipeline: "gpipe"}).EffectivePipeline(); got != "gpipe" {
			t.Fatalf("GiteaIssues{Pipeline:gpipe} = %q", got)
		}
	})
}
