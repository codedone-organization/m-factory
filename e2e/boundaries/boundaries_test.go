// Package boundaries checks the dependency rules between M-Factory's Go
// modules: shared depends on none of the others, and the control plane and
// the runner depend only on shared, never on each other or on e2e. testkit,
// the code tests share, depends on none of the others, and only tests use it:
// the product code of shared, the control plane and the runner never does.
// bdd, the BDD scenarios, runs M-Factory as a black box: of the project's
// modules it depends only on testkit, internal packages included, and no
// module depends on it.
package boundaries

import (
	"encoding/json"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

const modulePrefix = "github.com/codedone-organization/m-factory/"

// forbidden names, for each module, the modules it must not depend on, tests
// included. e2e is not a product module: it may depend on all of them except
// bdd. The product modules' tests may use testkit, so testkit is not forbidden
// to them here; TestProductCodeDoesNotDependOnTestModules keeps it out of
// their product code. Nothing may depend on bdd, and bdd only on testkit.
var forbidden = map[string][]string{
	"shared":       {"controlplane", "runner", "e2e", "bdd"},
	"controlplane": {"runner", "e2e", "bdd"},
	"runner":       {"controlplane", "e2e", "bdd"},
	"testkit":      {"shared", "controlplane", "runner", "e2e", "bdd"},
	"bdd":          {"shared", "controlplane", "runner", "e2e"},
	"e2e":          {"bdd"},
}

// productModules are the modules M-Factory ships, and testModules the ones
// only tests may use.
var (
	productModules = []string{"shared", "controlplane", "runner"}
	testModules    = []string{"testkit", "bdd"}
)

var projectPath = regexp.MustCompile(`^` + regexp.QuoteMeta(modulePrefix) + `(shared|controlplane|runner|e2e|bdd|testkit)(/| |$)`)

// violations returns the package or module paths in paths that module must not
// depend on, in order. A path may carry a suffix such as " [pkg.test]".
func violations(module string, paths []string) []string {
	var found []string
	for _, path := range paths {
		match := projectPath.FindStringSubmatch(path)
		if match != nil && slices.Contains(forbidden[module], match[1]) {
			found = append(found, path)
		}
	}
	return found
}

func TestViolationsFindForbiddenDependencies(t *testing.T) {
	for _, test := range []struct {
		module string
		paths  []string
		want   []string
	}{
		{"shared", []string{modulePrefix + "shared/forge", "go.yaml.in/yaml/v3"}, nil},
		{"shared", []string{modulePrefix + "controlplane/server", modulePrefix + "runner", modulePrefix + "e2e/examples"}, []string{modulePrefix + "controlplane/server", modulePrefix + "runner", modulePrefix + "e2e/examples"}},
		{"controlplane", []string{modulePrefix + "controlplane/engine", modulePrefix + "shared/protocol"}, nil},
		{"controlplane", []string{modulePrefix + "runner/config [" + modulePrefix + "controlplane/internal/cli.test]"}, []string{modulePrefix + "runner/config [" + modulePrefix + "controlplane/internal/cli.test]"}},
		{"controlplane", []string{modulePrefix + "e2e"}, []string{modulePrefix + "e2e"}},
		{"runner", []string{modulePrefix + "runner/agentrunner", modulePrefix + "shared/harness"}, nil},
		{"runner", []string{modulePrefix + "controlplane/tickets", modulePrefix + "e2e/enginerun"}, []string{modulePrefix + "controlplane/tickets", modulePrefix + "e2e/enginerun"}},
		// Only whole path segments count: a sibling with a longer name is not the module.
		{"runner", []string{modulePrefix + "controlplanes", modulePrefix + "e2etools"}, nil},
		// testkit depends on no other module of the project, tests included.
		{"testkit", []string{modulePrefix + "testkit/fakeforge", "net/http", "net/http/httptest"}, nil},
		{"testkit", []string{modulePrefix + "shared/forge", modulePrefix + "controlplane/server", modulePrefix + "runner/runner", modulePrefix + "e2e/enginerun"}, []string{modulePrefix + "shared/forge", modulePrefix + "controlplane/server", modulePrefix + "runner/runner", modulePrefix + "e2e/enginerun"}},
		{"testkit", []string{modulePrefix + "shared/protocol [" + modulePrefix + "testkit/fakeforge.test]"}, []string{modulePrefix + "shared/protocol [" + modulePrefix + "testkit/fakeforge.test]"}},
		// The product modules' tests may use testkit.
		{"shared", []string{modulePrefix + "testkit/fakeforge [" + modulePrefix + "shared/forge.test]"}, nil},
		{"controlplane", []string{modulePrefix + "testkit/fakeforge [" + modulePrefix + "controlplane/server.test]"}, nil},
		{"runner", []string{modulePrefix + "testkit/fakeforge [" + modulePrefix + "runner/runner.test]", modulePrefix + "testkit"}, nil},
		{"testkit", []string{modulePrefix + "testkits", modulePrefix + "sharedtools"}, nil},
		// bdd depends only on testkit and libraries such as godog.
		{"bdd", []string{modulePrefix + "bdd", modulePrefix + "testkit/fakeforge", "github.com/cucumber/godog", "go.yaml.in/yaml/v3"}, nil},
		{"bdd", []string{modulePrefix + "shared/protocol", modulePrefix + "controlplane/server", modulePrefix + "runner/config", modulePrefix + "e2e"}, []string{modulePrefix + "shared/protocol", modulePrefix + "controlplane/server", modulePrefix + "runner/config", modulePrefix + "e2e"}},
		// Nor on another module's internal packages, through its tests either.
		{"bdd", []string{modulePrefix + "controlplane/internal/cli [" + modulePrefix + "bdd.test]"}, []string{modulePrefix + "controlplane/internal/cli [" + modulePrefix + "bdd.test]"}},
		// Nothing depends on bdd, tests included.
		{"shared", []string{modulePrefix + "bdd", modulePrefix + "bdd [" + modulePrefix + "shared/forge.test]"}, []string{modulePrefix + "bdd", modulePrefix + "bdd [" + modulePrefix + "shared/forge.test]"}},
		{"controlplane", []string{modulePrefix + "bdd [" + modulePrefix + "controlplane/server.test]"}, []string{modulePrefix + "bdd [" + modulePrefix + "controlplane/server.test]"}},
		{"runner", []string{modulePrefix + "bdd"}, []string{modulePrefix + "bdd"}},
		{"testkit", []string{modulePrefix + "bdd"}, []string{modulePrefix + "bdd"}},
		{"shared", []string{modulePrefix + "bdds", modulePrefix + "bddtools/x"}, nil},
		// e2e may depend on every module but bdd.
		{"e2e", []string{modulePrefix + "shared/protocol", modulePrefix + "controlplane/server", modulePrefix + "runner/config", modulePrefix + "testkit/fakeforge", modulePrefix + "e2e/enginerun"}, nil},
		{"e2e", []string{modulePrefix + "bdd", modulePrefix + "bdd [" + modulePrefix + "e2e/enginerun.test]"}, []string{modulePrefix + "bdd", modulePrefix + "bdd [" + modulePrefix + "e2e/enginerun.test]"}},
	} {
		if got := violations(test.module, test.paths); !slices.Equal(got, test.want) {
			t.Errorf("violations(%s, %v) = %v, want %v", test.module, test.paths, got, test.want)
		}
	}
}

// testViolations returns the package paths in paths that belong to a test
// module, in order. paths is product code: go list without -test.
func testViolations(paths []string) []string {
	var found []string
	for _, path := range paths {
		match := projectPath.FindStringSubmatch(path)
		if match != nil && slices.Contains(testModules, match[1]) {
			found = append(found, path)
		}
	}
	return found
}

func TestTestViolationsFindTestModulesInProductCode(t *testing.T) {
	for _, test := range []struct {
		name  string
		paths []string
		want  []string
	}{
		{"product and standard library", []string{modulePrefix + "shared/forge", modulePrefix + "controlplane/server", "net/http"}, nil},
		{"product package imports testkit", []string{modulePrefix + "controlplane/server", modulePrefix + "testkit/fakeforge"}, []string{modulePrefix + "testkit/fakeforge"}},
		{"testkit module root", []string{modulePrefix + "testkit"}, []string{modulePrefix + "testkit"}},
		// Only whole path segments count: a sibling with a longer name is not the module.
		{"sibling name", []string{modulePrefix + "testkits/fakeforge"}, nil},
		{"product package imports bdd", []string{modulePrefix + "runner/runner", modulePrefix + "bdd"}, []string{modulePrefix + "bdd"}},
		{"sibling names of bdd", []string{modulePrefix + "bdds", modulePrefix + "bddtools"}, nil},
	} {
		if got := testViolations(test.paths); !slices.Equal(got, test.want) {
			t.Errorf("%s: testViolations(%v) = %v, want %v", test.name, test.paths, got, test.want)
		}
	}
}

// workspaceRoot is the nearest directory above the test that holds go.work.
func workspaceRoot(t *testing.T) string {
	t.Helper()
	start, err := filepath.Abs(".")
	if err != nil {
		t.Fatal(err)
	}
	for directory := start; ; directory = filepath.Dir(directory) {
		if _, err := os.Stat(filepath.Join(directory, "go.work")); err == nil {
			return directory
		}
		if filepath.Dir(directory) == directory {
			t.Fatalf("no go.work above %s", start)
		}
	}
}

func goCommand(t *testing.T, directory string, args ...string) []byte {
	t.Helper()
	command := exec.Command("go", args...)
	command.Dir = directory
	output, err := command.Output()
	if err != nil {
		stderr := ""
		if exit, ok := err.(*exec.ExitError); ok {
			stderr = string(exit.Stderr)
		}
		t.Fatalf("go %s in %s: %v\n%s", strings.Join(args, " "), directory, err, stderr)
	}
	return output
}

func TestModulesDependOnlyOnWhatTheyMay(t *testing.T) {
	root := workspaceRoot(t)
	for module := range forbidden {
		t.Run(module, func(t *testing.T) {
			directory := filepath.Join(root, module)
			packages := strings.Split(strings.TrimSpace(string(goCommand(t, directory, "list", "-deps", "-test", "./..."))), "\n")
			if !slices.ContainsFunc(packages, func(path string) bool { return strings.HasPrefix(path, modulePrefix+module) }) {
				t.Fatalf("go list found none of %s's packages in %s", module, directory)
			}
			if found := violations(module, packages); len(found) > 0 {
				t.Errorf("%s depends on %v", module, found)
			}

			var goMod struct {
				Module  struct{ Path string }
				Require []struct{ Path string }
			}
			if err := json.Unmarshal(goCommand(t, directory, "mod", "edit", "-json"), &goMod); err != nil {
				t.Fatalf("parse %s/go.mod: %v", module, err)
			}
			if goMod.Module.Path != modulePrefix+module {
				t.Fatalf("%s/go.mod declares module %s", module, goMod.Module.Path)
			}
			var required []string
			for _, requirement := range goMod.Require {
				required = append(required, requirement.Path)
			}
			if found := violations(module, required); len(found) > 0 {
				t.Errorf("%s/go.mod requires %v", module, found)
			}
		})
	}
}

func TestProductCodeDoesNotDependOnTestModules(t *testing.T) {
	root := workspaceRoot(t)
	for _, module := range productModules {
		t.Run(module, func(t *testing.T) {
			directory := filepath.Join(root, module)
			packages := strings.Split(strings.TrimSpace(string(goCommand(t, directory, "list", "-deps", "./..."))), "\n")
			if !slices.ContainsFunc(packages, func(path string) bool { return strings.HasPrefix(path, modulePrefix+module) }) {
				t.Fatalf("go list found none of %s's packages in %s", module, directory)
			}
			if found := testViolations(packages); len(found) > 0 {
				t.Errorf("%s product code depends on %v", module, found)
			}
		})
	}
}

// TestSharedHasNoInternalPackages checks the modules other modules share code
// from: shared for product code, testkit for tests. Neither may hide it in an
// internal package.
func TestSharedHasNoInternalPackages(t *testing.T) {
	for _, module := range []string{"shared", "testkit"} {
		t.Run(module, func(t *testing.T) {
			directory := filepath.Join(workspaceRoot(t), module)
			err := filepath.WalkDir(directory, func(path string, entry fs.DirEntry, err error) error {
				if err != nil {
					return err
				}
				if entry.IsDir() && entry.Name() == "internal" {
					t.Errorf("%s: %s code must not be internal", path, module)
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}
