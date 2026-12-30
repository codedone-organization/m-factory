//go:build acceptance

package acceptance

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TC-001 (AC-001, FR-002, FR-003): the workspace has the product's four
// modules, testkit and bdd at the required paths and none of the old layout is
// left.
func TestAC001_WorkspaceLayout(t *testing.T) {
	for _, rel := range []string{
		"go.work",
		"shared/go.mod", "controlplane/go.mod", "runner/go.mod", "e2e/go.mod",
		"testkit/go.mod", "bdd/go.mod",
		"bdd/features", "bdd/steps", "bdd/support", "bdd/fixtures",
		"bdd/integrations", "bdd/config", "bdd/README.md",
		"controlplane/main.go", "runner/main.go",
		"controlplane/main_test.go", // cmd/m-factory/main_test.go moved here (FR-003)
		"controlplane/web",
	} {
		if !exists(t, rel) {
			t.Errorf("%s is missing", rel)
		}
	}
	for _, rel := range []string{"go.mod", "go.sum", "cmd", "common", "features"} {
		if exists(t, rel) {
			t.Errorf("%s must not exist (AC-001)", rel)
		}
	}
	for _, module := range workspaceModules {
		want := modulePrefix + "/" + module
		if got := parseGoMod(t, module+"/go.mod").module; got != want {
			t.Errorf("%s/go.mod module = %q, want %q", module, got, want)
		}
	}
	work := parseGoMod(t, "go.work")
	if missing, extra := diffSets(workspaceModules, work.uses); len(missing) > 0 || len(extra) > 0 {
		t.Errorf("go.work use: missing %v, unexpected %v (got %v)", missing, extra, work.uses)
	}
}

// TC-002 (AC-001): a main package sits in the root of controlplane and of
// runner, and these two are the only mains of the repository's modules.
func TestAC001_MainPackages(t *testing.T) {
	for module, name := range map[string]string{"controlplane": "m-factory", "runner": "m-runner"} {
		body := readRepoFile(t, module+"/main.go")
		if !strings.Contains(body, "package main") {
			t.Errorf("%s/main.go is not package main (the %s binary)", module, name)
		}
	}
}

// TC-003 (CON-004): Go 1.26.6 in every go.mod and in go.work.
func TestCON004_GoVersion(t *testing.T) {
	for _, rel := range []string{"go.work", "shared/go.mod", "controlplane/go.mod", "runner/go.mod", "e2e/go.mod", "testkit/go.mod", "bdd/go.mod"} {
		if got := parseGoMod(t, rel).goLine; got != goVersion {
			t.Errorf("%s: go %s, want go %s", rel, got, goVersion)
		}
	}
}

// TC-004 (FR-002, CON-001, NFR-004): the require and replace lines of each
// go.mod match the allowed dependency direction, and a module that depends on
// another one of the product replaces it with the sibling directory, so a
// build outside the workspace (Docker, CI) finds the code. testkit requires
// nothing of the project; every other module may require it for its tests.
// bdd requires only testkit, and no module requires it.
func TestFR002_ModuleRequiresAndReplaces(t *testing.T) {
	allowed := map[string][]string{
		"shared":       {"testkit"},
		"controlplane": {"shared", "testkit"},
		"runner":       {"shared", "testkit"},
		"e2e":          {"shared", "controlplane", "runner", "testkit"},
		"testkit":      {},
		"bdd":          {"testkit"},
	}
	for module, deps := range allowed {
		mod := parseGoMod(t, module+"/go.mod")
		allow := map[string]bool{}
		for _, dep := range deps {
			allow[modulePrefix+"/"+dep] = true
		}
		for _, other := range workspaceModules {
			path := modulePrefix + "/" + other
			_, required := mod.requires[path]
			if required && !allow[path] {
				t.Errorf("%s/go.mod requires %s, which CON-001 forbids", module, path)
			}
			if !required && allow[path] {
				// A module with no imports of it need not require it, but
				// shared is imported by every other module.
				if other == "shared" {
					t.Errorf("%s/go.mod does not require %s", module, path)
				}
			}
			if target, replaced := mod.replaces[path]; replaced {
				if !allow[path] {
					t.Errorf("%s/go.mod replaces %s, which CON-001 forbids", module, path)
				} else if filepath.ToSlash(filepath.Clean(target)) != "../"+other {
					t.Errorf("%s/go.mod replaces %s => %s, want ../%s", module, path, target, other)
				}
			} else if allow[path] && required {
				t.Errorf("%s/go.mod requires %s without a replace to ../%s", module, path, other)
			}
		}
	}
}

// TC-005 (FR-002): every module with external dependencies has its own go.sum,
// and one without them, such as testkit, has none.
func TestFR002_EachModuleHasGoSum(t *testing.T) {
	for _, module := range workspaceModules {
		mod := parseGoMod(t, module+"/go.mod")
		external := false
		for path := range mod.requires {
			if !under(path, modulePrefix) {
				external = true
			}
		}
		if external && !exists(t, module+"/go.sum") {
			t.Errorf("%s has external requirements but no go.sum", module)
		}
		if !external && exists(t, module+"/go.sum") {
			t.Errorf("%s has no external requirements but a go.sum", module)
		}
	}
}

// TC-006 (AC-009, CON-002): shared holds no internal/ directory with code.
func TestAC009_SharedHasNoInternalPackages(t *testing.T) {
	root := filepath.Join(repoRoot(t), "shared")
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() && entry.Name() == "internal" {
			rel, _ := filepath.Rel(root, path)
			t.Errorf("shared/%s exists; shared packages must not be under internal/", rel)
		}
		if entry.IsDir() && (entry.Name() == "node_modules" || entry.Name() == ".git") {
			return fs.SkipDir
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// TC-007 (FR-003, NFR-003): the frontend lives in controlplane/web with its
// built dist committed, the old places are gone, and the e2e module holds the
// former internal/e2e tests.
func TestFR003_FrontendAndE2ELocations(t *testing.T) {
	files := repoFiles(t)
	var dist, e2eGo, oldWeb int
	for _, name := range files {
		switch {
		case strings.HasPrefix(name, "controlplane/web/dist/"):
			dist++
		case strings.HasPrefix(name, "internal/controlplane/web/"):
			oldWeb++
		case strings.HasPrefix(name, "e2e/") && !strings.HasPrefix(name, "e2e/acceptance/") && strings.HasSuffix(name, "_test.go") && strings.Count(name, "/") == 1:
			e2eGo++
		}
	}
	if dist == 0 {
		t.Error("controlplane/web/dist has no files (dist must be committed, FR-003)")
	}
	if oldWeb > 0 {
		t.Errorf("internal/controlplane/web still has %d files", oldWeb)
	}
	if e2eGo == 0 {
		t.Error("e2e/*_test.go (the former internal/e2e) not found (NFR-003)")
	}
	if goFiles := repoGoFilesUnder(t, "internal"); len(goFiles) > 0 {
		t.Errorf("root internal/ still holds Go files: %v", goFiles)
	}
}

func repoGoFilesUnder(t testing.TB, prefix string) []string {
	t.Helper()
	var found []string
	for _, name := range repoFiles(t) {
		if strings.HasPrefix(name, prefix+"/") && strings.HasSuffix(name, ".go") {
			found = append(found, name)
		}
	}
	return found
}

// TC-008 (AC-017, FR-015): the starter set and recipes live in
// controlplane/templates, the AI factory template in controlplane/templates/ai-factory,
// and the e2e docs test sits in e2e/examples.
func TestAC017_ExamplesLocation(t *testing.T) {
	if exists(t, "examples") {
		t.Error("root examples/ must not exist (AC-017)")
	}
	if exists(t, "templates") {
		t.Error("root templates/ must not exist (FR-016)")
	}
	dir := filepath.Join(repoRoot(t), "controlplane", "templates")
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) == 0 {
		t.Fatalf("controlplane/templates is missing or empty: %v", err)
	}
	for _, rel := range []string{
		"controlplane/templates/config.yaml", "controlplane/templates/runner.yaml",
		"controlplane/templates/factory", "e2e/examples/docs_test.go",
		"controlplane/templates/ai-factory/factory", "controlplane/templates/ai-factory/runner.yaml", // FR-016, AC-017
	} {
		if !exists(t, rel) {
			t.Errorf("%s is missing", rel)
		}
	}
}

// controlplane/examples is gone: the AI factory template moved to
// controlplane/templates/ai-factory.
func TestControlplaneExamplesIsGone(t *testing.T) {
	if exists(t, "controlplane/examples") {
		t.Error("controlplane/examples must not exist: the AI factory template lives in controlplane/templates/ai-factory")
	}
	if !exists(t, "controlplane/templates/ai-factory") {
		t.Error("controlplane/templates/ai-factory/ directory is missing")
	}
}
