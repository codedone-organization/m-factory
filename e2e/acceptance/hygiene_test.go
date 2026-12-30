//go:build acceptance

package acceptance

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// scanned returns the text files of the repository that the documentation and
// naming checks read: tracked plus untracked-not-ignored files, without the
// changelog (it describes the old names on purpose), the journals and this
// package (its test data holds the old names).
func scanned(t *testing.T) map[string]string {
	t.Helper()
	texts := map[string]string{}
	for _, name := range repoFiles(t) {
		switch {
		case name == "CHANGELOG.md", strings.HasPrefix(name, "log/"), strings.HasPrefix(name, "e2e/acceptance/"):
			continue
		}
		body, err := os.ReadFile(filepath.Join(repoRoot(t), filepath.FromSlash(name)))
		if err != nil || len(body) > 8<<20 || !isText(body) {
			continue
		}
		texts[name] = string(body)
	}
	return texts
}

// grep returns "file:line: text" for each line of the scanned files that the
// pattern matches.
func grep(texts map[string]string, pattern *regexp.Regexp) []string {
	var hits []string
	for name, body := range texts {
		for number, line := range strings.Split(body, "\n") {
			if pattern.MatchString(line) {
				text := strings.TrimSpace(line)
				if len(text) > 160 {
					text = text[:160] + "..."
				}
				hits = append(hits, fmt.Sprintf("%s:%d: %s", name, number+1, text))
			}
		}
	}
	sort.Strings(hits)
	return hits
}

func report(t *testing.T, what string, hits []string) {
	t.Helper()
	if len(hits) > 0 {
		shown := hits
		if len(shown) > 60 {
			shown = append(shown[:60:60], fmt.Sprintf("... and %d more", len(hits)-60))
		}
		t.Errorf("%s (%d):\n%s", what, len(hits), strings.Join(shown, "\n"))
	}
}

// canonicalOldNames is the AC-005 expression approved with REQ-SET v4.
var canonicalOldNames = regexp.MustCompile(`m-factory[ \t]+runner[ \t]+(start|check)|m-factory[ \t]+(agent|agent-log|push|pr|merge|verdict|gate|sandbox|kubernetes)\b|cmd/m-factory|internal/controlplane|m-factory/internal/`)

// TC-040 (AC-005, FR-008): no instruction in the repository still tells to run
// the old command lines or names the old paths. The pattern covers prose,
// shell, YAML, Go strings and the built frontend. One exception is accepted
// by the Architect: stop.sh matches the command line of an old runner process
// to stop it during the upgrade. It is not an instruction or an alias, so the
// lines of stop.sh with `m-factory runner start` are set aside (at most two:
// the match and its comment), and anything more in stop.sh is still reported.
func TestAC005_NoOldCommandLines(t *testing.T) {
	texts := scanned(t)
	hits := grep(texts, canonicalOldNames)
	var rest, stop []string
	for _, hit := range hits {
		if strings.HasPrefix(hit, "stop.sh:") && strings.Contains(hit, "m-factory runner start") {
			stop = append(stop, hit)
			continue
		}
		rest = append(rest, hit)
	}
	if len(stop) > 2 {
		t.Errorf("stop.sh has %d lines with the old runner command line, the accepted exception is 2:\n%s", len(stop), strings.Join(stop, "\n"))
	}
	if len(stop) > 0 {
		t.Logf("accepted exception (Architect): %s", strings.Join(stop, " | "))
	}
	report(t, "old command lines or paths (AC-005)", rest)
}

// rootTemplates matches references to the retired root templates/ directory
// (A-10): ./templates, ROOT / "templates" and a templates/ path that does not
// continue another path or a hyphenated word, the old path of the AI-factory
// template included (controlplane/templates/ai-factory is the new one). The word in other meanings (automation-templates/, "merge policy
// templates") is not a violation.
var rootTemplates = regexp.MustCompile(`\./templates\b|ROOT\s*/\s*["']templates["']|(?:^|[^A-Za-z0-9_./-])templates/`)

// TC-047 (AC-005, FR-016, A-10): nothing in the repository, docs/designs,
// scripts, controlplane/templates, .dockerignore files and Dockerfiles included,
// points to the root templates/ any more.
func TestAC005_NoRootTemplatesReferences(t *testing.T) {
	texts := scanned(t)
	report(t, "references to the retired root templates/ (AC-005, A-10)", grep(texts, rootTemplates))
}

// TC-041 (NFR-005): wider stale-name check: any `m-factory runner`, the old
// source paths and links to the root examples/.
func TestNFR005_NoStalePathsOrNames(t *testing.T) {
	texts := scanned(t)
	for what, pattern := range map[string]*regexp.Regexp{
		"m-factory runner":                      regexp.MustCompile(`m-factory[ \t]+runner`),
		"internal/controlplane/web":             regexp.MustCompile(`internal/controlplane/web`),
		"go build ./cmd":                        regexp.MustCompile(`\./cmd/`),
		"root examples/ path":                   regexp.MustCompile(`(?:^|[^A-Za-z0-9_/.-])(?:\.\./|\./)*examples/`),
		"internal/e2e (moved to e2e/)":          regexp.MustCompile(`internal/e2e`),
		"old examples import path":              regexp.MustCompile(`m-factory/examples`),
		"common module (it is called shared)":   regexp.MustCompile(`m-factory/common\b|\bcommon/go\.mod|\./common\b`),
		"e2e/features (moved to bdd/features/)": regexp.MustCompile(`e2e/features`),
		"e2e/bdd_test (replaced by bdd)":        regexp.MustCompile(`e2e/bdd_test`),
		"shared/fakeforge (now testkit)":        regexp.MustCompile(`shared/fakeforge`),
	} {
		var hits []string
		for _, hit := range grep(texts, pattern) {
			// The accepted exception of TC-040.
			if strings.HasPrefix(hit, "stop.sh:") && strings.Contains(hit, "m-factory runner start") {
				continue
			}
			// Design documents record how things were when they were
			// written (A-9).
			if strings.HasPrefix(hit, "docs/designs/") && (strings.Contains(what, "e2e/") || strings.Contains(what, "fakeforge")) {
				continue
			}
			if what == "root examples/ path" {
				// `./examples/...` is a Go package pattern inside the e2e
				// module, and e2e/examples keeps its old test labels so
				// the test names stay as they were (AC-011).
				if strings.Contains(hit, "./examples/...") || strings.HasPrefix(hit, "e2e/examples/") {
					continue
				}
			}
			hits = append(hits, hit)
		}
		report(t, "stale reference: "+what, hits)
	}
}

// TC-042 (AC-016, FR-014): CHANGELOG.md records the breaking change, with a
// table that maps each old command to its new one.
func TestAC016_ChangelogHasCommandMapping(t *testing.T) {
	text := readRepoFile(t, "CHANGELOG.md")
	var rows []string
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "|") {
			rows = append(rows, line)
		}
	}
	if len(rows) == 0 {
		t.Fatal("CHANGELOG.md has no table")
	}
	needs := []struct {
		name, old, new string
	}{
		{"runner start", `m-factory runner start`, `m-runner start`},
		{"runner check", `m-factory runner check`, `m-runner check`},
		{"kubernetes install", `m-factory kubernetes install`, `m-runner kubernetes install`},
		{"sandbox", `m-factory sandbox`, `m-runner sandbox`},
	}
	for _, helper := range []string{"agent", "agent-log", "push", "pr", "merge", "verdict", "gate"} {
		needs = append(needs, struct{ name, old, new string }{helper, `m-factory ` + helper, `m-runner ` + helper})
	}
	for _, need := range needs {
		found := false
		for _, row := range rows {
			// A row may list several helpers in one cell: accept the
			// command word next to the program name or alone as a word.
			word := regexp.MustCompile(`\b` + regexp.QuoteMeta(strings.TrimPrefix(need.old, "m-factory ")) + `\b`)
			if strings.Contains(row, "m-factory") && strings.Contains(row, "m-runner") && word.MatchString(row) {
				found = true
			}
		}
		if !found {
			t.Errorf("no CHANGELOG table row maps %q to %q", need.old, need.new)
		}
	}
	// The move of the AI-factory template (FR-014, AC-016).
	if !strings.Contains(text, "`templates/ai-factory/`") || !strings.Contains(text, "controlplane/templates/ai-factory") {
		t.Error("CHANGELOG.md does not record the move templates/ai-factory -> controlplane/templates/ai-factory")
	}
	for _, phrase := range []string{"m-runner"} {
		if !strings.Contains(text, phrase) {
			t.Errorf("CHANGELOG.md does not mention %q", phrase)
		}
	}
	// The rule for user factories: files under the user's factory/ that call
	// the old command lines must be updated.
	if !regexp.MustCompile(`(?i)factory/`).MatchString(text) {
		t.Error("CHANGELOG.md does not say how to update a user's factory/ files (FR-014)")
	}
}

// TC-043 (FR-012, CON-004): the Dockerfiles install the right binaries and
// build with the pinned Go.
func TestFR012_Dockerfiles(t *testing.T) {
	cases := []struct {
		file                string
		factory, runner     bool
		entrypoint, command string
	}{
		{"Dockerfile", true, false, "", ""},
		{"runner.Dockerfile", false, true, `ENTRYPOINT ["m-runner"]`, `CMD ["start"]`},
		{"deploy/docker/control-plane.Dockerfile", true, false, `ENTRYPOINT ["m-factory"]`, ""},
		{"deploy/docker/runner.Dockerfile", false, true, `ENTRYPOINT ["m-runner"]`, `CMD ["start"]`},
		{"deploy/cloudrun/Dockerfile", true, false, "", ""},
		{"deploy/kubernetes/control-plane.Dockerfile", true, true, "", ""}, // also the Kubernetes runner daemon image (v4)
		{"deploy/kubernetes/runner.Dockerfile", false, true, `ENTRYPOINT ["m-runner"]`, `CMD ["sandbox", "run"]`},
	}
	for _, c := range cases {
		t.Run(c.file, func(t *testing.T) {
			text := readRepoFile(t, c.file)
			hasFactory := installs(text, "m-factory")
			hasRunner := installs(text, "m-runner")
			if hasFactory != c.factory {
				t.Errorf("installs m-factory = %v, want %v", hasFactory, c.factory)
			}
			if hasRunner != c.runner {
				t.Errorf("installs m-runner = %v, want %v", hasRunner, c.runner)
			}
			if c.entrypoint != "" && !strings.Contains(text, c.entrypoint) {
				t.Errorf("missing %s", c.entrypoint)
			}
			if c.command != "" && !strings.Contains(text, c.command) {
				t.Errorf("missing %s", c.command)
			}
			if strings.Contains(text, "./cmd/m-factory") {
				t.Error("still builds ./cmd/m-factory")
			}
			if regexp.MustCompile(`golang:\d`).MatchString(text) && !strings.Contains(text, "golang:"+goVersion) {
				t.Errorf("a golang image other than %s", goVersion)
			}
		})
	}
}

// TC-044 (FR-011): service and helper scripts use the new command lines.
func TestFR011_ScriptsAndServices(t *testing.T) {
	checks := map[string][]string{
		"deploy/systemd/m-factory-runner.service":        {"m-runner start"},
		"deploy/systemd/m-factory-control-plane.service": {"m-factory"},
		"start.sh":                    {"m-runner"},
		"deploy/docker/entrypoint.sh": {"m-factory"},
		"scripts/setup-vm.sh":         {"m-runner"},
	}
	for file, wants := range checks {
		text := readRepoFile(t, file)
		for _, want := range wants {
			if !strings.Contains(text, want) {
				t.Errorf("%s does not mention %q", file, want)
			}
		}
	}
	if strings.Contains(readRepoFile(t, "deploy/systemd/m-factory-runner.service"), "m-factory runner") {
		t.Error("the runner service still starts m-factory runner")
	}
}

// TC-045 (FR-013, AC-014): CI and Dependabot mention every module. This is a
// textual check; the green CI run on the pull request is verified by hand.
// CI must list bdd among the modules
// and run its scenarios in their own step.
func TestFR013_CIAndDependabot(t *testing.T) {
	ci := readRepoFile(t, ".github/workflows/ci.yml")
	for _, want := range []string{"shared", "controlplane", "runner", "e2e", "testkit", "bdd controlplane e2e runner shared testkit", "working-directory: bdd", "m-factory", "m-runner", "staticcheck", "-race", "main.version=ci", "controlplane/web", goVersion} {
		if !strings.Contains(ci, want) {
			t.Errorf("ci.yml does not mention %q", want)
		}
	}
	for _, stale := range []string{"internal/controlplane/web", "./cmd/m-factory"} {
		if strings.Contains(ci, stale) {
			t.Errorf("ci.yml still mentions %q", stale)
		}
	}
	dependabot := readRepoFile(t, ".github/dependabot.yml")
	for _, dir := range []string{"/shared", "/controlplane", "/runner", "/e2e", "/testkit", "/bdd", "/controlplane/web"} {
		single := regexp.MustCompile(`(?m)directory:\s*["']?` + regexp.QuoteMeta(dir) + `["']?\s*$`)
		listed := regexp.MustCompile(`(?m)^\s*-\s*["']?` + regexp.QuoteMeta(dir) + `["']?\s*$`)
		if !single.MatchString(dependabot) && !listed.MatchString(dependabot) {
			t.Errorf("dependabot.yml has no entry for directory %s", dir)
		}
	}
	if regexp.MustCompile(`(?m)package-ecosystem:\s*"?gomod"?\s*\n\s*directory:\s*"?/"?\s*$`).MatchString(dependabot) {
		t.Error("dependabot.yml still watches gomod in the repository root, where no go.mod is left")
	}
}

// TC-046 (FR-012, REQ-SET v4): the Kubernetes runner daemon runs m-runner from
// the control-plane image (whose entrypoint is m-factory, so the manifest must
// override the command) and no longer passes `runner` as an argument. The
// packaging tests of deploy/ (test_deploy.py, test_cloudrun_packaging.py) run
// in just check.
func TestFR012_KubernetesRunnerDaemonUsesMRunner(t *testing.T) {
	text := readRepoFile(t, "deploy/kubernetes/runner-daemon/resources.yaml")
	if !regexp.MustCompile(`command:\s*\[\s*["']?m-runner|command:\s*\n\s*-\s*["']?m-runner`).MatchString(text) {
		t.Error("the runner daemon container does not set command to m-runner")
	}
	if regexp.MustCompile(`args:\s*\[\s*["']?runner\b`).MatchString(text) {
		t.Error("the runner daemon manifest still passes `runner start` as arguments")
	}
	if !regexp.MustCompile(`args:\s*\[\s*["']?start\b`).MatchString(text) {
		t.Error("the runner daemon manifest has no args starting with start")
	}
}

// installs reports whether a Dockerfile puts the named binary into
// /usr/local/bin, either by its full target path or by a COPY whose sources
// include /<name> and whose destination is that directory.
func installs(dockerfile, name string) bool {
	quoted := regexp.QuoteMeta(name)
	full := regexp.MustCompile(`/usr/local/bin/` + quoted + `(\s|$)`)
	copied := regexp.MustCompile(`(?m)^COPY\s.*[ /]` + quoted + `(\s\S+)*\s/usr/local/bin/?\s*$`)
	return full.MatchString(dockerfile) || copied.MatchString(dockerfile)
}
