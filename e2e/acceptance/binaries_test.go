//go:build acceptance

package acceptance

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

var (
	factoryCommands = []string{"init", "start", "reload", "token", "invite", "user", "factory", "healthcheck", "version"}
	runnerCommands  = []string{"start", "check", "version", "kubernetes", "agent", "agent-log", "push", "pr", "merge", "verdict", "gate"}
	sandboxCommands = []string{"receive", "prepare", "run", "docker", "proxy"}
	// cobra adds these to every root help.
	builtinCommands = []string{"completion", "help"}
)

var sectionHeader = regexp.MustCompile(`^[A-Za-z][A-Za-z ]*:$`)

// helpCommands lists the command names a --help output offers, from every
// "... Commands:" or "... Helpers:" section.
func helpCommands(help string) []string {
	var names []string
	in := false
	for _, line := range strings.Split(help, "\n") {
		trimmed := strings.TrimRight(line, " ")
		if sectionHeader.MatchString(trimmed) {
			in = strings.HasSuffix(trimmed, "Commands:") || strings.HasSuffix(trimmed, "Helpers:")
			continue
		}
		if trimmed == "" {
			in = false
			continue
		}
		if in && strings.HasPrefix(line, "  ") && !strings.HasPrefix(line, "   ") {
			if fields := strings.Fields(line); len(fields) > 0 {
				names = append(names, fields[0])
			}
		}
	}
	return names
}

func scratchDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

// TC-010 (AC-002, FR-001): the two binaries build from ./controlplane and
// ./runner and report the stamped version; the module tree has no other main
// package.
func TestAC002_TwoBinariesWithVersion(t *testing.T) {
	factory, runner := binaries(t)
	home := scratchDir(t)
	for name, path := range map[string]string{"m-factory": factory, "m-runner": runner} {
		out := run(t, home, cleanEnv(home), time.Minute, path, "version")
		if out.code != 0 || strings.TrimSpace(out.stdout) != versionStamp {
			t.Errorf("%s version: want %q, got %s", name, versionStamp, out)
		}
	}
}

func TestAC002_OnlyTwoMainPackages(t *testing.T) {
	root := repoRoot(t)
	var mains []string
	for _, module := range workspaceModules {
		out := goTool(t, filepath.Join(root, module), 5*time.Minute, "list", "-f", `{{if eq .Name "main"}}{{.ImportPath}}{{end}}`, "./...")
		if out.code != 0 {
			t.Fatalf("go list in %s: %s", module, out)
		}
		mains = append(mains, strings.Fields(out.stdout)...)
	}
	want := []string{modulePrefix + "/controlplane", modulePrefix + "/runner"}
	if missing, extra := diffSets(want, mains); len(missing) > 0 || len(extra) > 0 {
		t.Errorf("main packages: missing %v, unexpected %v", missing, extra)
	}
}

// TC-011 (FR-010, AC-002): the Justfile builds both binaries the specified way
// and starts them under the new names.
func TestFR010_JustfileRecipes(t *testing.T) {
	text := readRepoFile(t, "Justfile")
	for _, want := range []string{
		"bin/m-factory", "./controlplane", "bin/m-runner", "./runner", "main.version",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("Justfile does not mention %q", want)
		}
	}
	// The start recipes run the control plane and the runner under their new
	// names, directly or through a variable that holds the binary path.
	for what, pattern := range map[string]*regexp.Regexp{
		"m-factory start": regexp.MustCompile(`(bin/m-factory|\$binary|\$control_plane)"?\s+start`),
		"m-runner start":  regexp.MustCompile(`(bin/m-runner|\$runner)"?\s+start`),
	} {
		if !pattern.MatchString(text) {
			t.Errorf("Justfile has no recipe line that runs %s", what)
		}
	}
	for _, module := range workspaceModules {
		if !strings.Contains(text, module) {
			t.Errorf("Justfile never mentions module %q, so check cannot cover it", module)
		}
	}
	if strings.Contains(text, "cmd/m-factory") {
		t.Error("Justfile still builds ./cmd/m-factory")
	}
}

// TC-012 (AC-003, FR-004): m-factory --help lists exactly the control plane
// commands.
func TestAC003_FactoryHelpListsExactlyFR004(t *testing.T) {
	factory, _ := binaries(t)
	home := scratchDir(t)
	out := run(t, home, cleanEnv(home), time.Minute, factory, "--help")
	if out.code != 0 {
		t.Fatalf("m-factory --help: %s", out)
	}
	got := helpCommands(out.stdout)
	missing, extra := diffSets(append(append([]string{}, factoryCommands...), builtinCommands...), got)
	if len(missing) > 0 || len(extra) > 0 {
		t.Errorf("m-factory --help commands: missing %v, unexpected %v\n%s", missing, extra, out.stdout)
	}
	// Subcommand groups.
	for group, subs := range map[string][]string{
		"factory": {"upgrade", "validate"},
		"token":   {"create", "list", "revoke"},
		"invite":  {"create", "list", "revoke"},
		"user":    {"list", "enable", "disable", "set-role"},
	} {
		out := run(t, home, cleanEnv(home), time.Minute, factory, group, "--help")
		missing, extra := diffSets(subs, helpCommands(out.stdout))
		extra = without(extra, builtinCommands)
		if out.code != 0 || len(missing) > 0 || len(extra) > 0 {
			t.Errorf("m-factory %s --help: missing %v, unexpected %v\n%s", group, missing, extra, out)
		}
	}
}

func without(values, drop []string) []string {
	skip := setOf(drop)
	var kept []string
	for _, v := range values {
		if !skip[v] {
			kept = append(kept, v)
		}
	}
	return kept
}

// TC-013 (AC-003, FR-005): m-runner --help lists the runner commands and hides
// sandbox, which still answers.
func TestAC003_RunnerHelpListsExactlyFR005(t *testing.T) {
	_, runner := binaries(t)
	home := scratchDir(t)
	out := run(t, home, cleanEnv(home), time.Minute, runner, "--help")
	if out.code != 0 {
		t.Fatalf("m-runner --help: %s", out)
	}
	got := helpCommands(out.stdout)
	missing, extra := diffSets(append(append([]string{}, runnerCommands...), builtinCommands...), got)
	if len(missing) > 0 || len(extra) > 0 {
		t.Errorf("m-runner --help commands: missing %v, unexpected %v\n%s", missing, extra, out.stdout)
	}
	if strings.Contains(out.stdout, "sandbox") {
		t.Errorf("sandbox is visible in m-runner --help:\n%s", out.stdout)
	}
	sandbox := run(t, home, cleanEnv(home), time.Minute, runner, "sandbox", "--help")
	missing, extra = diffSets(sandboxCommands, helpCommands(sandbox.stdout))
	extra = without(extra, builtinCommands)
	if sandbox.code != 0 || len(missing) > 0 || len(extra) > 0 {
		t.Errorf("m-runner sandbox --help: missing %v, unexpected %v\n%s", missing, extra, sandbox)
	}
	for group, subs := range map[string][]string{"pr": {"open", "view", "label"}, "kubernetes": {"install"}} {
		out := run(t, home, cleanEnv(home), time.Minute, runner, group, "--help")
		missing, extra := diffSets(subs, helpCommands(out.stdout))
		extra = without(extra, builtinCommands)
		if out.code != 0 || len(missing) > 0 || len(extra) > 0 {
			t.Errorf("m-runner %s --help: missing %v, unexpected %v\n%s", group, missing, extra, out)
		}
	}
}

// TC-014 (AC-003, FR-006): the runner-side commands are unknown to m-factory
// (no aliases), and the control plane commands are unknown to m-runner.
func TestAC003_CommandsAreSplitWithoutAliases(t *testing.T) {
	factory, runner := binaries(t)
	home := scratchDir(t)
	removed := [][]string{
		{"agent"}, {"agent", "claude"}, {"agent-log"}, {"agent-log", "x"}, {"push"}, {"pr"}, {"pr", "open"},
		{"merge"}, {"verdict"}, {"gate"}, {"kubernetes"}, {"kubernetes", "install"},
		{"sandbox"}, {"sandbox", "run"}, {"sandbox", "receive"}, {"sandbox", "prepare"}, {"sandbox", "docker"}, {"sandbox", "proxy"},
	}
	for _, args := range removed {
		for _, extra := range [][]string{nil, {"--help"}} {
			full := append(append([]string{}, args...), extra...)
			out := run(t, home, cleanEnv(home), time.Minute, factory, full...)
			if out.code != 2 || !strings.Contains(out.stderr, `m-factory: unknown command "`+args[0]) {
				t.Errorf("m-factory %s: want exit 2 and unknown command, got %s", strings.Join(full, " "), out)
			}
		}
	}
	foreign := [][]string{{"init"}, {"reload"}, {"token"}, {"invite"}, {"user"}, {"factory"}, {"healthcheck"}, {"runner"}}
	for _, args := range foreign {
		out := run(t, home, cleanEnv(home), time.Minute, runner, args...)
		if out.code != 2 || !strings.Contains(out.stderr, `m-runner: unknown command "`+args[0]) {
			t.Errorf("m-runner %s: want exit 2 and unknown command, got %s", strings.Join(args, " "), out)
		}
	}
}

// TC-015 (AC-004, FR-007): m-factory runner ... exits non-zero with a hint to
// m-runner start / m-runner check and starts nothing.
func TestAC004_RunnerStubRefusesAndPointsToMRunner(t *testing.T) {
	factory, _ := binaries(t)
	home := scratchDir(t)
	cases := [][]string{
		{"runner"},
		{"runner", "start"},
		{"runner", "check"},
		{"runner", "start", "--config", "/nonexistent/runner.yaml"},
		{"runner", "check", "--repo", "owner/name", "--forge", "gitea"},
		{"runner", "check", "--bogus"},
		{"runner", "bogus"},
		{"runner", "--help"},
	}
	for _, args := range cases {
		started := time.Now()
		out := run(t, home, cleanEnv(home), 30*time.Second, factory, args...)
		name := strings.Join(args, " ")
		switch {
		case out.timedOut:
			t.Errorf("m-factory %s did not return: the runner must not start\n%s", name, out)
		case out.code != 2:
			t.Errorf("m-factory %s: exit %d, want 2\n%s", name, out.code, out)
		case !strings.Contains(out.stderr, "m-runner start") || !strings.Contains(out.stderr, "m-runner check"):
			t.Errorf("m-factory %s: stderr lacks the m-runner start / m-runner check hint\n%s", name, out)
		}
		if time.Since(started) > 20*time.Second {
			t.Errorf("m-factory %s took %s", name, time.Since(started))
		}
	}
	// The stub leaves no state next to the working directory.
	entries, err := os.ReadDir(home)
	if err != nil || len(entries) != 0 {
		t.Errorf("m-factory runner ... left files in the working directory: %v (err %v)", entries, err)
	}
}

// TC-016 (AC-002, AC-003): the hidden stub is not advertised.
func TestAC003_RunnerStubIsHidden(t *testing.T) {
	factory, _ := binaries(t)
	home := scratchDir(t)
	out := run(t, home, cleanEnv(home), time.Minute, factory, "--help")
	for _, name := range helpCommands(out.stdout) {
		if name == "runner" {
			t.Errorf("m-factory --help lists the runner stub:\n%s", out.stdout)
		}
	}
}

// TC-017 (FR-001, CON-001): neither binary carries the other's code. The
// build info of each lists the packages it was built from.
func TestFR001_BinariesDoNotEmbedEachOthersModule(t *testing.T) {
	factory, runner := binaries(t)
	home := scratchDir(t)
	for name, check := range map[string]struct{ path, forbidden string }{
		"m-factory": {factory, modulePrefix + "/runner"},
		"m-runner":  {runner, modulePrefix + "/controlplane"},
	} {
		out := goTool(t, home, time.Minute, "version", "-m", check.path)
		if out.code != 0 {
			t.Fatalf("go version -m %s: %s", name, out)
		}
		// With replace directives the dependency lines name the other
		// module; a clean binary lists only shared and external modules.
		if strings.Contains(out.stdout, "dep\t"+check.forbidden) {
			t.Errorf("%s links %s:\n%s", name, check.forbidden, out.stdout)
		}
	}
}
